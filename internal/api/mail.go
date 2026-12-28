package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/user"
	"strconv"
	"strings"

	"github.com/dmitrymenshikov/base200/internal/mail"
	"github.com/dmitrymenshikov/base200/internal/store"
)

const (
	mailConnectionAlertPerMinute = 30
	mailConnectionAlertCurrent   = 8
	mailSenderAlertPerMinute     = 30
)

func (s *Server) currentMailMonitor() *mail.Monitor {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.mailMon
}

func (s *Server) mailIdentity() string {
	candidate := strings.TrimSpace(s.Config().PanelDomain)
	if candidate == "" {
		if host, err := os.Hostname(); err == nil {
			candidate = strings.TrimSpace(host)
		}
	}
	if candidate == "" {
		return "base200.local"
	}
	cfg := mail.PostfixConfig{Mailname: candidate}
	if err := mail.NormalizePostfixConfig(&cfg); err != nil {
		return "base200.local"
	}
	return candidate
}

func (s *Server) mailOverview(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if s.helper == nil {
		writeError(w, http.StatusServiceUnavailable, "helper_unavailable", "root helper is not configured")
		return
	}
	settings, err := s.store.GetMailSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	installed, active, hasPassword, statusErr := s.helper.MailStatus()
	if statusErr != nil {
		writeError(w, http.StatusBadGateway, "helper_error", statusErr.Error())
		return
	}
	queueText, queueCount, queueErr := "", 0, ""
	if installed {
		var qErr error
		queueText, queueCount, qErr = s.helper.MailQueue()
		if qErr != nil {
			queueErr = qErr.Error()
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"installed":    installed,
		"active":       active,
		"has_password": hasPassword,
		"mailname":     s.mailIdentity(),
		"settings":     settings,
		"queue": map[string]any{
			"text":  queueText,
			"count": queueCount,
			"error": queueErr,
		},
	})
}

func (s *Server) mailInstall(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if s.helper == nil {
		writeError(w, http.StatusServiceUnavailable, "helper_unavailable", "root helper is not configured")
		return
	}
	if s.jobs == nil {
		writeError(w, http.StatusServiceUnavailable, "jobs_unavailable", "job runner is not configured")
		return
	}
	installed, _, _, err := s.helper.MailStatus()
	if err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	if installed {
		writeError(w, http.StatusConflict, "already_installed", "Postfix is already installed")
		return
	}
	payload, _ := json.Marshal(map[string]string{"mailname": s.mailIdentity()})
	job, err := s.jobs.Enqueue(r.Context(), "mail.install", string(payload), actor(r))
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	s.audit(r, "mail.install", "mail", map[string]any{"job_id": job.ID})
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) mailConfig(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	if s.helper == nil {
		writeError(w, http.StatusServiceUnavailable, "helper_unavailable", "root helper is not configured")
		return
	}
	var req struct {
		Mode     string `json:"mode"`
		Host     string `json:"host"`
		Port     int    `json:"port"`
		Username string `json:"username"`
		Password string `json:"password"`
		TLS      string `json:"tls"`
	}
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	cfg := mail.PostfixConfig{
		Mode: req.Mode, Host: req.Host, Port: req.Port,
		Username: req.Username, Password: req.Password, TLS: req.TLS,
		Mailname: s.mailIdentity(),
	}
	if err := mail.NormalizePostfixConfig(&cfg); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	installed, _, _, err := s.helper.MailStatus()
	if err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	if !installed {
		writeError(w, http.StatusConflict, "not_installed", "Postfix is not installed")
		return
	}
	if err := s.helper.MailApply(map[string]string{
		"mode": cfg.Mode, "host": cfg.Host, "port": strconv.Itoa(cfg.Port),
		"username": cfg.Username, "password": cfg.Password, "tls": cfg.TLS,
		"mailname": cfg.Mailname,
	}); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	settings := &store.MailSettings{
		Mode: cfg.Mode, Host: cfg.Host, Port: cfg.Port,
		Username: cfg.Username, TLS: cfg.TLS,
	}
	if err := s.store.SaveMailSettings(r.Context(), settings); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "mail.config.update", "mail", map[string]any{
		"mode": cfg.Mode, "host": cfg.Host, "port": cfg.Port,
		"username": cfg.Username, "tls": cfg.TLS,
	})
	_, _, hasPassword, _ := s.helper.MailStatus()
	writeJSON(w, http.StatusOK, map[string]any{"settings": settings, "has_password": hasPassword})
}

func (s *Server) mailLogs(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	linesLimit := 200
	if raw := r.URL.Query().Get("lines"); raw != "" {
		if v, err := strconv.Atoi(raw); err == nil && v >= 1 && v <= 500 {
			linesLimit = v
		}
	}
	if s.helper == nil {
		writeError(w, http.StatusServiceUnavailable, "helper_unavailable", "root helper is not configured")
		return
	}
	exists, data, _, err := s.helper.ReadFileTail("/var/log/mail.log")
	if err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	text := ""
	if exists {
		parts := strings.Split(strings.TrimRight(string(data), "\n"), "\n")
		if len(parts) > linesLimit {
			parts = parts[len(parts)-linesLimit:]
		}
		text = strings.Join(parts, "\n")
	}
	writeJSON(w, http.StatusOK, map[string]any{"exists": exists, "lines": text})
}

type mailActivityResponse struct {
	Monitor     bool                     `json:"monitor"`
	Thresholds  map[string]int           `json:"thresholds"`
	Connections []mailConnectionRow      `json:"connections"`
	Senders     []mailSenderRow          `json:"senders"`
	Alerts      []map[string]interface{} `json:"alerts"`
}

type mailConnectionRow struct {
	UID       int      `json:"uid"`
	User      string   `json:"user"`
	Sites     []string `json:"sites"`
	Current   int      `json:"current"`
	PerMinute int      `json:"per_minute"`
	LastSeen  string   `json:"last_seen"`
	Alert     bool     `json:"alert"`
}

type mailSenderRow struct {
	Domain    string `json:"domain"`
	SiteID    int64  `json:"site_id"`
	Site      string `json:"site"`
	PerMinute int    `json:"per_minute"`
	LastSeen  string `json:"last_seen"`
	Alert     bool   `json:"alert"`
}

func (s *Server) mailActivity(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	resp := mailActivityResponse{
		Thresholds: map[string]int{
			"connections_per_minute": mailConnectionAlertPerMinute,
			"current_connections":    mailConnectionAlertCurrent,
			"messages_per_minute":    mailSenderAlertPerMinute,
		},
		Connections: []mailConnectionRow{},
		Senders:     []mailSenderRow{},
		Alerts:      []map[string]interface{}{},
	}
	mon := s.currentMailMonitor()
	if mon == nil {
		writeJSON(w, http.StatusOK, resp)
		return
	}
	resp.Monitor = true
	snap := mon.Snapshot()

	sites, _ := s.store.ListSites(r.Context())
	siteByDomain := map[string]store.Site{}
	sitesByOwner := map[int64][]string{}
	ownerBySite := map[int64]int64{}
	for _, site := range sites {
		siteByDomain[strings.ToLower(site.Domain)] = site
		for _, alias := range site.Aliases {
			siteByDomain[strings.ToLower(alias)] = site
		}
		if ids, err := s.store.SiteOwnerIDs(r.Context(), site.ID); err == nil && len(ids) > 0 {
			ownerBySite[site.ID] = ids[0]
			sitesByOwner[ids[0]] = append(sitesByOwner[ids[0]], site.Domain)
		}
	}
	sysUsers, _ := s.store.ListSystemUsers(r.Context())
	uidOwner := map[int]int64{}
	uidName := map[int]string{}
	for _, su := range sysUsers {
		u, err := user.Lookup(su.Username)
		if err != nil {
			continue
		}
		uid, err := strconv.Atoi(u.Uid)
		if err != nil {
			continue
		}
		uidOwner[uid] = su.UserID
		uidName[uid] = su.Username
	}

	for _, c := range snap.Connections {
		label := uidName[c.UID]
		if label == "" {
			if u, err := user.LookupId(strconv.Itoa(c.UID)); err == nil {
				label = u.Username
			}
		}
		if label == "" {
			label = fmt.Sprintf("UID %d", c.UID)
		}
		owner := uidOwner[c.UID]
		domains := sitesByOwner[owner]
		if domains == nil {
			domains = []string{}
		}
		alert := c.PerMinute >= mailConnectionAlertPerMinute || c.Current >= mailConnectionAlertCurrent
		row := mailConnectionRow{
			UID: c.UID, User: label, Sites: domains, Current: c.Current,
			PerMinute: c.PerMinute, LastSeen: c.LastSeen.Format("2006-01-02T15:04:05Z07:00"), Alert: alert,
		}
		resp.Connections = append(resp.Connections, row)
		if alert {
			resp.Alerts = append(resp.Alerts, map[string]interface{}{
				"id":    fmt.Sprintf("mail:uid:%d", c.UID),
				"title": "Подозрительная почтовая активность",
				"meta":  fmt.Sprintf("%s: %d SMTP-соединений/мин, сейчас %d", label, c.PerMinute, c.Current),
			})
		}
	}

	for _, snd := range snap.Senders {
		site, ok := siteByDomain[snd.Domain]
		siteID := int64(0)
		siteName := ""
		if ok {
			siteID = site.ID
			siteName = site.Domain
		}
		alert := snd.PerMinute >= mailSenderAlertPerMinute
		resp.Senders = append(resp.Senders, mailSenderRow{
			Domain: snd.Domain, SiteID: siteID, Site: siteName, PerMinute: snd.PerMinute,
			LastSeen: snd.LastSeen.Format("2006-01-02T15:04:05Z07:00"), Alert: alert,
		})
		if alert {
			title := "Массовая отправка почты"
			meta := fmt.Sprintf("домен %s: %d писем/мин через Postfix", snd.Domain, snd.PerMinute)
			if siteName != "" {
				meta = fmt.Sprintf("сайт %s: %d писем/мин через Postfix", siteName, snd.PerMinute)
			}
			resp.Alerts = append(resp.Alerts, map[string]interface{}{
				"id": "mail:domain:" + snd.Domain, "title": title, "meta": meta,
			})
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) mailDNS(w http.ResponseWriter, r *http.Request) {
	if !isAdmin(r) {
		p := principalFrom(r)
		if p == nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
	}
	domain := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("domain")))
	if domain == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "domain is required")
		return
	}
	if !isAdmin(r) {
		// Clients may only check their own sites' domains.
		p := principalFrom(r)
		owned, _ := s.store.UserSiteIDs(r.Context(), p.UserID)
		allowed := map[int64]bool{}
		for _, id := range owned {
			allowed[id] = true
		}
		found := false
		if sites, err := s.store.ListSites(r.Context()); err == nil {
			for _, site := range sites {
				if !allowed[site.ID] {
					continue
				}
				if strings.EqualFold(site.Domain, domain) {
					found = true
					break
				}
				for _, alias := range site.Aliases {
					if strings.EqualFold(alias, domain) {
						found = true
						break
					}
				}
			}
		}
		if !found {
			writeError(w, http.StatusForbidden, "forbidden", "домен не принадлежит вашим сайтам")
			return
		}
	}
	settings, err := s.store.GetMailSettings(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	report := mail.CheckDNS(r.Context(), domain, r.URL.Query().Get("selector"), settings.Mode, settings.Host)
	writeJSON(w, http.StatusOK, report)
}
