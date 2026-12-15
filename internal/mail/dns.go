package mail

import (
	"context"
	"fmt"
	"net"
	"strings"
	"sync"
	"time"
)

// DNSRecordCheck is one recommended DNS record with the current lookup state.
type DNSRecordCheck struct {
	Key         string `json:"key"`
	Type        string `json:"type"`
	Name        string `json:"name"`
	Value       string `json:"value"`
	Status      string `json:"status"` // ok, missing, info
	Recommended string `json:"recommended,omitempty"`
	Note        string `json:"note,omitempty"`
}

// DNSReport is the mail DNS checklist for one domain.
type DNSReport struct {
	Domain   string           `json:"domain"`
	ServerIP string           `json:"server_ip,omitempty"`
	Mode     string           `json:"mode"`
	Records  []DNSRecordCheck `json:"records"`
}

// CheckDNS looks up SPF/DMARC/MX/DKIM and PTR records and returns concrete
// recommendations tailored to the configured relay mode. Lookups run in
// parallel under a short deadline so a slow resolver never stalls the panel.
func CheckDNS(ctx context.Context, domain, selector, mode, smtpHost string) DNSReport {
	domain = strings.ToLower(strings.TrimSpace(domain))
	selector = strings.ToLower(strings.TrimSpace(selector))
	report := DNSReport{Domain: domain, Mode: mode, Records: []DNSRecordCheck{}}
	serverIP := localOutboundIP()
	report.ServerIP = serverIP

	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	resolver := &net.Resolver{}

	var (
		wg                                       sync.WaitGroup
		spfTXT, dmarcTXT, dkimTXT                []string
		spfErr, dmarcErr, dkimErr                error
		mxs                                      []*net.MX
		mxErr                                    error
		ptrNames                                 []string
		ptrErr                                   error
	)
	wg.Add(5)
	go func() {
		defer wg.Done()
		spfTXT, spfErr = resolver.LookupTXT(ctx, domain)
	}()
	go func() {
		defer wg.Done()
		dmarcTXT, dmarcErr = resolver.LookupTXT(ctx, "_dmarc."+domain)
	}()
	go func() {
		defer wg.Done()
		if selector != "" {
			dkimTXT, dkimErr = resolver.LookupTXT(ctx, selector+"._domainkey."+domain)
		}
	}()
	go func() {
		defer wg.Done()
		mxs, mxErr = resolver.LookupMX(ctx, domain)
	}()
	go func() {
		defer wg.Done()
		if serverIP != "" {
			ptrNames, ptrErr = resolver.LookupAddr(ctx, serverIP)
		}
	}()
	wg.Wait()

	// SPF
	spfValue := ""
	if spfErr == nil {
		for _, txt := range spfTXT {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(txt)), "v=spf1") {
				spfValue = strings.TrimSpace(txt)
				break
			}
		}
	}
	spfRec := fmt.Sprintf("v=spf1 ip4:%s ~all", serverIP)
	if mode == "smarthost" && smtpHost != "" {
		if net.ParseIP(smtpHost) != nil {
			spfRec = fmt.Sprintf("v=spf1 ip4:%s ~all", smtpHost)
		} else {
			spfRec = fmt.Sprintf("v=spf1 a:%s ~all", smtpHost)
		}
	} else if serverIP == "" {
		spfRec = "v=spf1 ip4:<IP сервера> ~all"
	}
	spfCheck := DNSRecordCheck{
		Key: "spf", Type: "TXT", Name: "@", Value: spfValue, Status: "missing",
		Recommended: spfRec,
		Note:        "Если отправляете через внешний SMTP-провайдер, добавьте его include (например, v=spf1 include:spf.provider ~all) — возьмите запись из кабинета провайдера.",
	}
	if spfValue != "" {
		spfCheck.Status = "ok"
	}
	report.Records = append(report.Records, spfCheck)

	// DMARC
	dmarcValue := ""
	if dmarcErr == nil {
		for _, txt := range dmarcTXT {
			if strings.HasPrefix(strings.ToLower(strings.TrimSpace(txt)), "v=dmarc1") {
				dmarcValue = strings.TrimSpace(txt)
				break
			}
		}
	}
	dmarcCheck := DNSRecordCheck{
		Key: "dmarc", Type: "TXT", Name: "_dmarc", Value: dmarcValue, Status: "missing",
		Recommended: fmt.Sprintf("v=DMARC1; p=none; rua=mailto:postmaster@%s", domain),
		Note:        "Начните с p=none — письма продолжат доходить, но вы будете получать отчёты. После проверки можно перейти на p=quarantine.",
	}
	if dmarcValue != "" {
		dmarcCheck.Status = "ok"
	}
	report.Records = append(report.Records, dmarcCheck)

	// DKIM
	dkimName := "<selector>._domainkey"
	dkimValue := ""
	dkimStatus := "info"
	dkimNote := "Укажите селектор DKIM из кабинета почтового провайдера (например, s1 или default), чтобы проверить запись."
	if selector != "" {
		dkimName = selector + "._domainkey." + domain
		dkimStatus = "missing"
		if dkimErr == nil && len(dkimTXT) > 0 {
			dkimValue = strings.Join(dkimTXT, "")
			dkimStatus = "ok"
		}
		dkimNote = "Значение TXT-записи возьмите в кабинете почтового провайдера: он выдаёт готовый selector и ключ."
	}
	report.Records = append(report.Records, DNSRecordCheck{
		Key: "dkim", Type: "TXT", Name: dkimName, Value: dkimValue, Status: dkimStatus,
		Recommended: "<публичный ключ от почтового провайдера>",
		Note:        dkimNote,
	})

	// MX — only for receiving mail, not needed for sending.
	mxValues := []string{}
	if mxErr == nil {
		for _, mx := range mxs {
			mxValues = append(mxValues, fmt.Sprintf("%d %s", mx.Pref, strings.TrimSuffix(mx.Host, ".")))
		}
	}
	mxStatus := "info"
	mxNote := "Для отправки почты MX не обязателен — он нужен только для приёма писем на домен."
	if len(mxValues) > 0 {
		mxStatus = "ok"
		mxNote = "Домен уже принимает почту."
	}
	report.Records = append(report.Records, DNSRecordCheck{
		Key: "mx", Type: "MX", Name: "@", Value: strings.Join(mxValues, ", "), Status: mxStatus, Note: mxNote,
	})

	// PTR — matters for direct sending, ignored by smarthost providers.
	ptr := ""
	if ptrErr == nil {
		ptr = strings.Join(ptrNames, ", ")
	}
	ptrStatus := "info"
	ptrNote := "При отправке через внешний SMTP PTR сервера не важен. При прямой отправке попросите провайдера выставить PTR на домен сайта."
	if mode == "direct" && ptr != "" {
		ptrStatus = "ok"
	}
	report.Records = append(report.Records, DNSRecordCheck{
		Key: "ptr", Type: "PTR", Name: serverIP, Value: ptr, Status: ptrStatus, Note: ptrNote,
	})

	return report
}

// localOutboundIP asks the kernel which source address would be used to reach
// the internet. Behind NAT it can be a private address, which is still useful
// as a hint for the operator.
func localOutboundIP() string {
	conn, err := net.DialTimeout("udp", "1.1.1.1:80", 800*time.Millisecond)
	if err != nil {
		return ""
	}
	defer conn.Close()
	if addr, ok := conn.LocalAddr().(*net.UDPAddr); ok {
		return addr.IP.String()
	}
	return ""
}
