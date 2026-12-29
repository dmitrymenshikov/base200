package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/dmitrymenshikov/base200/internal/config"
	"github.com/dmitrymenshikov/base200/internal/sites"
)

func (s *Server) listCertificates(w http.ResponseWriter, r *http.Request) {
	allowed := map[int64]bool(nil)
	if !isAdmin(r) {
		// Clients see the certificates of their own sites only.
		p := principalFrom(r)
		if p == nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		owned, err := s.store.UserSiteIDs(r.Context(), p.UserID)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		allowed = make(map[int64]bool, len(owned))
		for _, id := range owned {
			allowed[id] = true
		}
	}
	list, err := s.store.ListCertificates(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	out := make([]map[string]any, 0, len(list))
	for _, c := range list {
		if allowed != nil && !allowed[c.SiteID] {
			continue
		}
		item := map[string]any{
			"id": c.ID, "site_id": c.SiteID, "domains": c.Domains,
			"cert_path": c.CertPath, "key_path": c.KeyPath,
			"expires_at": c.ExpiresAt, "issuer": c.Issuer,
			"status": c.Status, "renewed_at": c.RenewedAt,
		}
		days := -1
		if t, err := time.Parse(time.RFC3339, c.ExpiresAt); err == nil {
			days = int(time.Until(t).Hours() / 24)
			item["days_left"] = days
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, out)
}

type sslIssueRequest struct {
	SiteID  int64    `json:"site_id"`
	Domains []string `json:"domains"`
	DryRun  bool     `json:"dry_run"`
}

func (s *Server) issueCertificate(w http.ResponseWriter, r *http.Request) {
	var req sslIssueRequest
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	if req.SiteID < 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "site_id must be >= 0")
		return
	}
	// Clients may issue a certificate for a site they own; issuing for every
	// site at once (site_id 0) stays an administrative action.
	if !isAdmin(r) {
		if req.SiteID == 0 {
			writeError(w, http.StatusForbidden, "forbidden", "admin only")
			return
		}
		if !s.canReadSite(r, req.SiteID) {
			writeError(w, http.StatusNotFound, "not_found", "site not found")
			return
		}
	}
	if req.SiteID > 0 {
		site, err := s.store.GetSiteByID(r.Context(), req.SiteID)
		if err != nil {
			s.writeStoreError(w, err, "site")
			return
		}
		if len(req.Domains) == 0 {
			req.Domains = append([]string{site.Domain}, site.Aliases...)
		}
		// The challenge location must be live before certbot asks for it:
		// re-render the vhost now, otherwise the request is answered by the
		// config written by an older version of the panel.
		if err := s.applySite(r.Context(), site); err != nil {
			writeError(w, http.StatusBadGateway, "apply_failed", err.Error())
			return
		}
	} else {
		// The panel domain is known to its vhost, not to the caller:
		// `base200 ssl issue --site 0` should not require repeating it.
		if len(req.Domains) == 0 {
			if _, domain, err := s.panelListener(); err == nil {
				req.Domains = []string{domain}
			}
		}
		// The panel answers on its own port, so nothing serves the challenge
		// on :80 until this block is written.
		if err := s.ensurePanelACMEVhost(); err != nil {
			writeError(w, http.StatusBadGateway, "helper_error", err.Error())
			return
		}
	}
	if len(req.Domains) == 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "at least one domain is required")
		return
	}
	for i, d := range req.Domains {
		normalized, err := sites.NormalizeDomain(d)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		req.Domains[i] = normalized
	}
	output, err := s.helper.Certbot("issue", strings.Join(req.Domains, ","), req.DryRun, "")
	if err != nil {
		writeError(w, http.StatusBadGateway, "certbot_error", err.Error())
		return
	}
	if req.DryRun {
		writeJSON(w, http.StatusOK, map[string]any{"dry_run": true, "output": output})
		return
	}
	// certbot outlives the panel's HTTP request timeout. If the client hangs
	// up, net/http cancels r.Context; the issued certificate must still be
	// recorded and activated instead of remaining an orphan on disk.
	ctx := context.WithoutCancel(r.Context())
	primary := req.Domains[0]
	certPath := "/etc/letsencrypt/live/" + primary + "/fullchain.pem"
	keyPath := "/etc/letsencrypt/live/" + primary + "/privkey.pem"
	info, _, err := s.helper.CertInfo(certPath)
	if err != nil {
		writeError(w, http.StatusBadGateway, "cert_info_error", err.Error())
		return
	}
	cert, err := s.store.CreateCertificate(ctx, req.SiteID, req.Domains,
		certPath, keyPath, parseNotAfter(info), parseIssuer(info))
	if err != nil {
		s.writeStoreError(w, err, "certificate")
		return
	}
	if req.SiteID == 0 {
		if err := s.installPanelCertificate(certPath, keyPath); err != nil {
			writeError(w, http.StatusBadGateway, "helper_error", err.Error())
			return
		}
	} else {
		site, _ := s.store.GetSiteByID(ctx, req.SiteID)
		if site != nil {
			// Issuing a certificate also turns HTTPS on for this site.
			site.HTTPSEnabled = true
			if err := s.store.UpdateSite(ctx, site); err != nil {
				s.writeStoreError(w, err, "site")
				return
			}
			if err := s.applySite(ctx, site); err != nil {
				writeError(w, http.StatusBadGateway, "apply_failed", err.Error())
				return
			}
		}
	}
	s.audit(r, "ssl.issue", fmt.Sprintf("cert:%d", cert.ID),
		map[string]any{"domains": req.Domains, "site_id": req.SiteID})
	writeJSON(w, http.StatusCreated, cert)
}

// installPanelCertificate copies LetsEncrypt files into the daemon-readable
// TLS directory and points api.tls_* at them.
func (s *Server) installPanelCertificate(certPath, keyPath string) error {
	_, certData, err := s.helper.CertInfo(certPath)
	if err != nil {
		return err
	}
	keyData, err := s.helper.ReadCertFile(keyPath)
	if err != nil {
		return err
	}
	// The daemon owns /var/lib/base200/tls (it generates the self-signed
	// certificate there when the remote API starts), so the copies are written
	// in-process: the helper would leave them root-owned and unreadable for
	// base200d, and it cannot create the directory at all.
	tlsDir := "/var/lib/base200/tls"
	if err := os.MkdirAll(tlsDir, 0o700); err != nil {
		return err
	}
	if err := os.WriteFile(tlsDir+"/server.crt", certData, 0o600); err != nil {
		return err
	}
	if err := os.WriteFile(tlsDir+"/server.key", keyData, 0o600); err != nil {
		return err
	}
	cfg := s.Config()
	cfg.APITLSCert = "/var/lib/base200/tls/server.crt"
	cfg.APITLSKey = "/var/lib/base200/tls/server.key"
	data, err := config.Marshal(cfg)
	if err != nil {
		return err
	}
	if err := s.helper.WriteConfig(s.configPath, string(data), 0o640); err != nil {
		return err
	}
	// The panel itself moves to HTTPS as well. EnsurePanelTLS prefers this
	// certificate: its block points at the certbot paths, not at the copies
	// above, because renewal rewrites the live directory in place and nginx
	// reads certificates in its root master process.
	return s.EnsurePanel()
}

// writeVhost installs an nginx file the panel owns: write, test, roll back and
// reload. The test/rollback pair keeps one broken block from taking the panel
// or a neighbouring site down.
func (s *Server) writeVhost(path, vhost string) error {
	existed, current, err := s.helper.ReadFile(path)
	if err != nil {
		return err
	}
	if existed && string(current) == vhost {
		return nil
	}
	if err := s.helper.WriteConfig(path, vhost, 0o644); err != nil {
		return err
	}
	valid, output, err := s.helper.NginxTest()
	if err == nil && valid {
		return s.helper.NginxReload()
	}
	if existed {
		_ = s.helper.WriteConfig(path, string(current), 0o644)
	} else {
		_ = s.helper.RemovePath(path, false)
	}
	if err != nil {
		return err
	}

	return fmt.Errorf("nginx test failed: %s", strings.TrimSpace(output))
}

// removeVhost drops an nginx file the panel owns and reloads nginx. A missing
// file is not an error: the block is optional by design.
func (s *Server) removeVhost(path string) error {
	existed, _, err := s.helper.ReadFile(path)
	if err != nil || !existed {
		return err
	}
	if err := s.helper.RemovePath(path, false); err != nil {
		return err
	}
	if valid, output, err := s.helper.NginxTest(); err != nil || !valid {
		return fmt.Errorf("nginx test failed: %s", strings.TrimSpace(output))
	}

	return s.helper.NginxReload()
}

// panelListener reports the port and hostname of the panel vhost written by
// install.sh. Reading them back keeps one source of truth: the installer falls
// back to panel.<hostname> when panel.domain is empty.
func (s *Server) panelListener() (string, string, error) {
	_, content, err := s.helper.ReadFile(sites.PanelConfigPath)
	if err != nil {
		return "", "", fmt.Errorf("read panel vhost: %w", err)
	}
	port, domain := sites.PanelListener(string(content))
	if port == "" || domain == "" {
		return "", "", fmt.Errorf("panel vhost %s has no listen port or server_name", sites.PanelConfigPath)
	}

	return port, domain, nil
}

// ensurePanelACMEVhost publishes the HTTP-01 challenge location for the panel
// domain: the panel answers on its own port, so without this block certbot has
// nothing to talk to on :80.
func (s *Server) ensurePanelACMEVhost() error {
	port, domain, err := s.panelListener()
	if err != nil {
		return err
	}
	if port == "80" {
		// The panel already owns :80; its own vhost serves the challenge.
		return s.removeVhost(sites.PanelACMEConfigPath)
	}

	return s.writeVhost(sites.PanelACMEConfigPath, sites.PanelACMEVhost(domain, port))
}

func (s *Server) renewCertificates(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var req struct {
		DryRun bool `json:"dry_run"`
	}
	_ = json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req)
	output, err := s.helper.Certbot("renew", "", req.DryRun, "")
	if err != nil {
		writeError(w, http.StatusBadGateway, "certbot_error", err.Error())
		return
	}
	s.audit(r, "ssl.renew", "certificates", map[string]any{"dry_run": req.DryRun})
	writeJSON(w, http.StatusOK, map[string]any{"output": output, "dry_run": req.DryRun})
}

func (s *Server) revokeCertificate(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var req struct {
		ID int64 `json:"id"`
	}
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	cert, err := s.store.GetCertificate(r.Context(), req.ID)
	if err != nil {
		s.writeStoreError(w, err, "certificate")
		return
	}
	if _, err := s.helper.Certbot("revoke", "", false, cert.CertPath); err != nil {
		writeError(w, http.StatusBadGateway, "certbot_error", err.Error())
		return
	}
	ctx := context.WithoutCancel(r.Context())
	if err := s.store.RevokeCertificate(ctx, cert.ID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if cert.SiteID == panelCertificateSiteID {
		// The revoked certificate is gone from disk, so the panel falls back to
		// its self-signed listener instead of a broken 443 block.
		if err := s.EnsurePanel(); err != nil {
			writeError(w, http.StatusBadGateway, "helper_error", err.Error())
			return
		}
	}
	s.audit(r, "ssl.revoke", fmt.Sprintf("cert:%d", cert.ID), nil)
	writeJSON(w, http.StatusOK, map[string]any{"revoked": cert.ID})
}

// renewedHook is called by the certbot deploy hook after successful renewal.
func (s *Server) renewedHook(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	list, err := s.store.ListCertificates(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	updated := 0
	for _, c := range list {
		info, _, err := s.helper.CertInfo(c.CertPath)
		if err != nil {
			continue
		}
		if err := s.store.TouchCertificateRenewal(r.Context(), c.ID, parseNotAfter(info)); err != nil {
			continue
		}
		updated++
	}
	if err := s.helper.NginxReload(); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	s.audit(r, "ssl.renewed", "certificates", map[string]any{"updated": updated})
	writeJSON(w, http.StatusOK, map[string]any{"updated": updated})
}

func parseNotAfter(output string) string {
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "notAfter=") {
			v := strings.TrimPrefix(line, "notAfter=")
			if t, err := time.Parse("Jan 02 15:04:05 2006 MST", v); err == nil {
				return t.UTC().Format(time.RFC3339)
			}
		}
	}
	return ""
}

func parseIssuer(output string) string {
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "issuer=") {
			return strings.TrimPrefix(line, "issuer=")
		}
	}
	return ""
}
