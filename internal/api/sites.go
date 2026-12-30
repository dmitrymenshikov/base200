package api

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/dmitrymenshikov/base200/internal/phpversions"
	"github.com/dmitrymenshikov/base200/internal/sites"
	"github.com/dmitrymenshikov/base200/internal/store"
)

type createSiteRequest struct {
	Name          string            `json:"name"`
	Domain        string            `json:"domain"`
	Aliases       []string          `json:"aliases"`
	PresetKey     string            `json:"preset_key"`
	PHPVersion    string            `json:"php_version"`
	CustomIndex   string            `json:"custom_index"`
	IndexContent  string            `json:"index_content"`
	Directives    string            `json:"directives"`
	PHPSettings   map[string]string `json:"php_settings"`
	OwnerIDs      []int64           `json:"owner_ids"`
	CanonicalHost string            `json:"canonical_host"`
	IsActive      *bool             `json:"is_active"`
	HTTPSRedirect *bool             `json:"https_redirect"`
	HTTP2         *bool             `json:"http2"`
	EOLConfirmed  bool              `json:"eol_confirmed"`
}

type updateSiteRequest struct {
	Domain             *string            `json:"domain"`
	Aliases            *[]string          `json:"aliases"`
	PresetKey          *string            `json:"preset_key"`
	PHPVersion         *string            `json:"php_version"`
	IsActive           *bool              `json:"is_active"`
	CustomIndex        *string            `json:"custom_index"`
	IndexContent       *string            `json:"index_content"`
	Directives         *string            `json:"directives"`
	PHPSettings        *map[string]string `json:"php_settings"`
	OwnerIDs           *[]int64           `json:"owner_ids"`
	CanonicalHost      *string            `json:"canonical_host"`
	HTTPSEnabled       *bool              `json:"https_enabled"`
	HTTPSRedirect      *bool              `json:"https_redirect"`
	HTTP2              *bool              `json:"http2"`
	UsageRetentionDays *int               `json:"usage_retention_days"`
	EOLConfirmed       bool               `json:"eol_confirmed"`
}

func (s *Server) listSites(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListSites(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if !isAdmin(r) {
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
		allowed := map[int64]bool{}
		for _, id := range owned {
			allowed[id] = true
		}
		filtered := make([]store.Site, 0, len(list))
		for _, site := range list {
			if allowed[site.ID] {
				filtered = append(filtered, site)
			}
		}
		list = filtered
	}
	if list == nil {
		list = []store.Site{}
	}
	for i := range list {
		s.warnEOL(r, &list[i])
	}
	views, err := s.siteViews(r.Context(), list)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, views)
}

func (s *Server) getSite(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	site, err := s.store.GetSiteByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "site")
		return
	}
	if !s.canReadSite(r, id) {
		writeError(w, http.StatusNotFound, "not_found", "site not found")
		return
	}
	s.warnEOL(r, site)
	writeJSON(w, http.StatusOK, s.SiteView(r.Context(), site))
}

func (s *Server) createSite(w http.ResponseWriter, r *http.Request) {
	var req createSiteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	// Administrators provision hosting for clients. A client may create a site
	// only when the account explicitly allows it, always for themselves and
	// within the site quota.
	if !isAdmin(r) {
		p := principalFrom(r)
		if p == nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		user, err := s.store.GetUserByID(r.Context(), p.UserID)
		if err != nil {
			s.writeStoreError(w, err, "user")
			return
		}
		if !user.CanCreateSites {
			writeError(w, http.StatusForbidden, "forbidden",
				"создание сайтов не разрешено для этой учётной записи — попросите администратора включить право")
			return
		}
		if err := s.checkQuota(r.Context(), p.UserID, quotaSites); err != nil {
			s.writeQuotaError(w, err)
			return
		}
		req.OwnerIDs = []int64{p.UserID}
	}
	// Raw nginx directives are an administrator-only escape hatch. A client
	// with can_create_sites must choose a shared preset and cannot inject
	// arbitrary server/location blocks into the generated vhost.
	if !isAdmin(r) && strings.TrimSpace(req.Directives) != "" {
		writeError(w, http.StatusForbidden, "forbidden", "directives can only be set by an administrator")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	normalizedDomain, err := sites.NormalizeDomain(req.Domain)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	req.Domain = normalizedDomain
	if req.Aliases, err = sites.NormalizeAliases(req.Aliases); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.CanonicalHost, err = sites.NormalizeCanonicalHost(req.CanonicalHost); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	req.PresetKey = strings.TrimSpace(req.PresetKey)
	if err := sites.ValidateName(req.Name); err != nil {
		// The UI derives the directory name from the domain. Recover only from
		// an empty or stale auto-generated value ("site-"), never from a
		// deliberately typed invalid name.
		staleAuto := req.Name == "" || strings.Trim(req.Name, "-") == "site"
		if derived := sites.NameFromDomain(req.Domain); staleAuto && derived != "" && sites.ValidateName(derived) == nil {
			req.Name = derived
		} else {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
	}
	if err := sites.ValidateDomain(req.Domain); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := sites.ValidateAliases(req.Aliases); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := sites.ValidateCanonicalHost(req.CanonicalHost, req.Domain, req.Aliases); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := sites.ValidatePresetKey(req.PresetKey); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := sites.ValidateIndexFile(req.CustomIndex); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if preset, err := s.store.GetPresetByKey(r.Context(), req.PresetKey); err != nil {
		if err == store.ErrNotFound {
			writeError(w, http.StatusBadRequest, "bad_request", "unknown preset "+req.PresetKey)
			return
		}
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	} else if preset.OwnerID != 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "preset "+req.PresetKey+" is not shared")
		return
	}
	if req.PHPVersion == "" {
		req.PHPVersion = s.Config().PHPDefault
		if v, err := s.store.DefaultPHPVersion(r.Context()); err == nil && v != "" {
			req.PHPVersion = v
		}
	}
	if err := s.validateSitePHP(r, req.PHPVersion, req.EOLConfirmed); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := sites.ValidatePHPSettings(req.PHPSettings); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.CustomIndex == "" {
		req.CustomIndex = "index.php"
	}
	if req.IndexContent == "" {
		req.IndexContent = sites.DefaultIndexPHP
	}
	// A site always belongs to exactly one user: its directory lives in that
	// user's home and both owner and group on disk are that account. If the
	// client did not choose one, use the first active administrator.
	if len(req.OwnerIDs) == 0 {
		ownerID, ownerErr := s.fallbackOwnerID(r.Context())
		if ownerErr != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "Владелец не найден. Создайте пользователя панели.")
			return
		}
		req.OwnerIDs = []int64{ownerID}
	}
	if len(req.OwnerIDs) > 1 {
		writeError(w, http.StatusBadRequest, "bad_request", "у сайта может быть только один владелец")
		return
	}
	// The site directory lives in the owner's home so that its SFTP account
	// can see and edit the files. Validate owners before creating the row.
	// The quota belongs to the owner, not to the caller: an administrator
	// cannot exceed a client's limit by creating a site on their behalf.
	if err := s.checkQuota(r.Context(), req.OwnerIDs[0], quotaSites); err != nil {
		s.writeQuotaError(w, err)
		return
	}
	var systemUser string
	if len(req.OwnerIDs) > 0 {
		for _, userID := range req.OwnerIDs {
			if err := s.validateSiteOwner(r.Context(), userID); err != nil {
				writeError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
		}
		if su, err := s.store.GetSystemUser(r.Context(), req.OwnerIDs[0]); err == nil {
			systemUser = su.Username
		}
	}
	site, err := s.store.CreateSite(r.Context(), req.Name, req.Domain, req.Aliases,
		sites.SiteRoot(req.Name, systemUser), req.PresetKey, req.PHPVersion, req.CustomIndex, req.Directives, req.PHPSettings)
	if err != nil {
		s.writeStoreError(w, err, "site")
		return
	}
	site.CanonicalHost = strings.ToLower(strings.TrimSpace(req.CanonicalHost))
	// New sites are active by default; an explicit false is honoured so
	// provisioning can also create a site that is kept switched off.
	site.IsActive = true
	if req.IsActive != nil {
		site.IsActive = *req.IsActive
	}
	if req.HTTPSRedirect != nil {
		site.HTTPSRedirect = *req.HTTPSRedirect
	}
	if req.HTTP2 != nil {
		site.HTTP2 = *req.HTTP2
	}
	if err := s.store.UpdateSite(r.Context(), site); err != nil {
		s.writeStoreError(w, err, "site")
		return
	}
	if len(req.OwnerIDs) > 0 {
		if err := s.store.SetSiteOwners(r.Context(), site.ID, req.OwnerIDs); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	if err := s.provisionSite(r, site, req.IndexContent); err != nil {
		_ = s.store.DeleteSite(r.Context(), site.ID)
		s.cleanupFailedSite(site)
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	s.audit(r, "site.create", "site:"+site.Name, map[string]any{
		"id": site.ID, "domain": site.Domain, "preset": site.PresetKey,
	})
	site, _ = s.store.GetSiteByID(r.Context(), site.ID)
	s.warnEOL(r, site)
	writeJSON(w, http.StatusCreated, s.SiteView(r.Context(), site))
}

// fallbackOwnerID picks the account that owns a site when the caller did not
// choose one: the first active administrator, then any active panel user.
func (s *Server) fallbackOwnerID(ctx context.Context) (int64, error) {
	users, err := s.store.ListUsers(ctx)
	if err != nil {
		return 0, err
	}
	// Sites belong to clients. An administrator only runs the panel and must
	// never become a site owner, so the fallback skips admin accounts.
	for _, user := range users {
		if user.IsActive && user.Role != "admin" {
			return user.ID, nil
		}
	}

	return 0, fmt.Errorf("no active client user available as site owner")
}

// validateSiteOwner rejects administrators as site owners: hosting data always
// belongs to a client account, otherwise files would land in the admin's home.
func (s *Server) validateSiteOwner(ctx context.Context, userID int64) error {
	user, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		return fmt.Errorf("unknown owner %d", userID)
	}
	if user.Role == "admin" {
		return fmt.Errorf("administrator %q cannot own a site: choose a client", user.Username)
	}

	return nil
}

// validateSitePHP rejects unknown or uninstalled versions and requires an
// explicit confirmation before using an EOL version.
func (s *Server) validateSitePHP(r *http.Request, version string, confirmed bool) error {
	v, err := s.store.GetPHPVersion(r.Context(), version)
	if err == store.ErrNotFound {
		return fmt.Errorf("unknown PHP version %q", version)
	}
	if err != nil {
		return err
	}
	if phpversions.IsEOL(v.Status) && !confirmed {
		return fmt.Errorf("PHP %s is end-of-life since %s; pass eol_confirmed=true to use it anyway",
			version, v.EOLDate)
	}
	if !v.Installed {
		return fmt.Errorf("PHP %s is not installed; run: base200 php install %s", version, version)
	}
	return nil
}

func (s *Server) warnEOL(r *http.Request, site *store.Site) {
	v, err := s.store.GetPHPVersion(r.Context(), site.PHPVersion)
	if err == nil && phpversions.IsEOL(v.Status) {
		site.Warnings = append(site.Warnings,
			fmt.Sprintf("PHP %s is end-of-life since %s", v.Version, v.EOLDate))
	}
}

// provisionSite creates directories, the index file and the nginx config.
func (s *Server) provisionSite(r *http.Request, site *store.Site, indexContent string) error {
	root := site.Root
	// nginx runs as www-data and must be able to traverse the web root. The
	// files stay owned by the site's UNIX account (SFTP/FPM), but directories
	// need the execute bit for others or every site returns 403/404.
	if err := s.helper.Mkdir(root+"/public", 0o755); err != nil {
		return fmt.Errorf("create site directory: %w", err)
	}
	indexPath := root + "/public/" + site.CustomIndex
	if dir := filepath.Dir(indexPath); dir != root+"/public" {
		if err := s.helper.Mkdir(dir, 0o755); err != nil {
			return fmt.Errorf("create index directory: %w", err)
		}
	}
	if err := s.helper.WriteConfig(indexPath, indexContent, 0o644); err != nil {
		return fmt.Errorf("write index file: %w", err)
	}
	owner, _ := s.siteOwnerAccount(r.Context(), site.ID)
	if err := s.helper.Chown(root, owner, true); err != nil {
		return fmt.Errorf("set site ownership: %w", err)
	}
	// The site owner and an owner's extra SFTP logins share the private
	// primary group of the owner. Other hosting accounts are never in it, so
	// the site root is not traversable between tenants (0770/0660, no other
	// bits). nginx (www-data) is added to each owner's group by the helper.
	if err := s.helper.Chmod(root, 0o770, 0o660); err != nil {
		return fmt.Errorf("set site modes: %w", err)
	}
	return s.applySite(r.Context(), site)
}

// reloadPHPFPM schedules the reload as a daemon job. Calling systemctl reload
// inline would terminate the FPM worker currently serving the Web UI request.
func (s *Server) reloadPHPFPM(ctx context.Context, version string) error {
	if s.jobs == nil {
		return s.helper.PHPFPMReload(version)
	}
	payload, err := json.Marshal(map[string]string{"version": version})
	if err != nil {
		return err
	}
	_, err = s.jobs.Enqueue(ctx, "php.fpm.reload", string(payload), "sites")
	return err
}

func (s *Server) cleanupFailedSite(site *store.Site) {
	_ = s.helper.RemovePath(sites.ConfigPath(site.ID), false)
	_ = s.helper.RemovePath(sites.PoolPath(site), false)
	_ = s.helper.RemovePath(sites.SiteLogrotatePath(site.Name), false)
	_ = s.helper.RemovePath(sites.SiteLogDir(site.Name), true)
	_ = s.helper.RemovePath(site.Root, true)
}

// applySite renders, validates and activates a site config. On failure the
// previous config is restored from the in-memory snapshot and disk backup.
func (s *Server) applySite(ctx context.Context, site *store.Site) error {
	p, err := s.store.GetPresetByKey(ctx, site.PresetKey)
	if err != nil {
		if err == store.ErrNotFound {
			return fmt.Errorf("unknown preset %q", site.PresetKey)
		}
		return err
	}
	if p.OwnerID != 0 {
		return fmt.Errorf("preset %q is private; assign a shared administrator preset to the site", site.PresetKey)
	}
	if !site.IsActive {
		// A disabled site has no live nginx config. Removing it with the same
		// test/rollback cycle prevents a broken neighbour from going down.
		path := sites.ConfigPath(site.ID)
		existed, old, err := s.helper.ReadFile(path)
		if err != nil {
			return fmt.Errorf("read previous config: %w", err)
		}
		if !existed {
			return s.store.SetSiteConfig(ctx, site.ID, path, "")
		}
		if err := s.helper.RemovePath(path, false); err != nil {
			return err
		}
		valid, output, err := s.helper.NginxTest()
		if err != nil || !valid {
			_ = s.helper.WriteConfig(path, string(old), 0o644)
			return fmt.Errorf("nginx test failed: %s", strings.TrimSpace(output))
		}
		if err := s.helper.NginxReload(); err != nil {
			_ = s.helper.WriteConfig(path, string(old), 0o644)
			return fmt.Errorf("nginx reload: %w", err)
		}
		return s.store.SetSiteConfig(ctx, site.ID, path, "")
	}
	https, certPath, keyPath := false, "", ""
	if cert, err := s.store.GetSiteCertificate(ctx, site.ID); err == nil && site.HTTPSEnabled {
		https, certPath, keyPath = true, cert.CertPath, cert.KeyPath
	}
	features := map[string]map[string]string{}
	if list, err := s.store.ListSiteFeatures(ctx, site.ID); err == nil {
		for _, f := range list {
			settings := f.Settings
			if settings == nil {
				settings = map[string]string{}
			}
			if f.Enabled {
				settings["enabled"] = "1"
			} else {
				settings["enabled"] = "0"
			}
			features[f.Feature] = settings
		}
	}
	var redirects []store.Redirect
	if list, err := s.store.ListRedirects(ctx, site.ID); err == nil {
		redirects = list
	}
	config, err := sites.Render(p.Template, site, sites.SiteFPMSocket(site), https, certPath, keyPath, features, redirects...)
	if err != nil {
		return err
	}
	path := sites.ConfigPath(site.ID)
	existed, old, err := s.helper.ReadFile(path)
	if err != nil {
		return fmt.Errorf("read previous config: %w", err)
	}
	rollback := func() {
		if existed {
			_ = s.helper.WriteConfig(path, string(old), 0o644)
		} else {
			_ = s.helper.RemovePath(path, false)
		}
	}
	if existed {
		dir := fmt.Sprintf("/var/lib/base200/snapshots/%d", time.Now().UnixNano())
		if err := s.helper.Mkdir(dir, 0o750); err != nil {
			return fmt.Errorf("create config snapshot dir: %w", err)
		}
		if err := s.helper.WriteConfig(dir+"/base200-"+strconv.FormatInt(site.ID, 10)+".conf", string(old), 0o640); err != nil {
			return fmt.Errorf("back up config: %w", err)
		}
	}

	// Per-site nginx logs live in their own directory so the panel's rotation
	// policy is the only one touching them; nginx -t fails when a log
	// directory is missing, so create it before the config test.
	if err := s.ensureSiteLogs(site); err != nil {
		return err
	}

	// Every site gets an isolated php-fpm pool with its own settings.
	poolPath := sites.PoolPath(site)
	if err := s.helper.Mkdir(filepath.Dir(poolPath), 0o755); err != nil {
		return fmt.Errorf("create php pool dir: %w", err)
	}
	poolUser, poolGroup := s.siteOwnerAccount(ctx, site.ID)
	poolConfig := sites.RenderPoolWithEnv(site, s.databaseEnvForSite(ctx, site.ID), poolUser, poolGroup)
	// Pool files contain decrypted DB_* credentials: only the root FPM master
	// may read them. The real helper creates them root:root 0600.
	if writer, ok := s.helper.(interface{ WritePrivateConfig(string, string) error }); ok {
		if err := writer.WritePrivateConfig(poolPath, poolConfig); err != nil {
			return fmt.Errorf("write php pool: %w", err)
		}
	} else if err := s.helper.WriteConfig(poolPath, poolConfig, 0o600); err != nil {
		return fmt.Errorf("write php pool: %w", err)
	}
	versionInstalled := false
	if v, err := s.store.GetPHPVersion(ctx, site.PHPVersion); err == nil && v.Installed {
		versionInstalled = true
	}
	if versionInstalled {
		fpmValid, fpmOutput, err := s.helper.PHPFPMTest(site.PHPVersion)
		if err != nil || !fpmValid {
			_ = s.helper.RemovePath(poolPath, false)
			rollback()
			return fmt.Errorf("php-fpm %s test failed: %s", site.PHPVersion, strings.TrimSpace(fpmOutput))
		}
	}

	if err := s.helper.WriteConfig(path, config, 0o644); err != nil {
		_ = s.helper.RemovePath(poolPath, false)
		return fmt.Errorf("write nginx config: %w", err)
	}
	valid, output, err := s.helper.NginxTest()
	if err != nil || !valid {
		_ = s.helper.RemovePath(poolPath, false)
		rollback()
		return fmt.Errorf("nginx test failed: %s", strings.TrimSpace(output))
	}
	if err := s.helper.NginxReload(); err != nil {
		_ = s.helper.RemovePath(poolPath, false)
		rollback()
		return fmt.Errorf("nginx reload: %w", err)
	}
	if versionInstalled {
		if err := s.reloadPHPFPM(ctx, site.PHPVersion); err != nil {
			_ = s.helper.RemovePath(poolPath, false)
			rollback()
			return fmt.Errorf("php-fpm reload: %w", err)
		}
	}
	return s.store.SetSiteConfig(ctx, site.ID, path, config)
}

// ensureSiteLogs creates the per-site log directory and writes its logrotate
// fragment. Rotation itself is performed by base200-logrotate-sites.timer
// (see install.sh), which checks the per-site size ceiling every minute.
func (s *Server) ensureSiteLogs(site *store.Site) error {
	if err := s.helper.Mkdir(sites.SiteLogDir(site.Name), 0o750); err != nil {
		return fmt.Errorf("create site log dir: %w", err)
	}
	fragment, err := sites.RenderLogrotate(site)
	if err != nil {
		return err
	}
	if err := s.helper.WriteConfig(sites.SiteLogrotatePath(site.Name), fragment, 0o644); err != nil {
		return fmt.Errorf("write site logrotate: %w", err)
	}

	return nil
}

// updateSiteLogSettings stores the per-site rotation policy. Admin-only: the
// setting protects the server's disk, it is not a site feature.
func (s *Server) updateSiteLogSettings(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	site, err := s.store.GetSiteByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "site")
		return
	}
	var req struct {
		Rotate string `json:"rotate"`
		Keep   int    `json:"keep"`
		MaxMB  int    `json:"max_mb"`
	}
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	if err := sites.ValidateLogPolicy(req.Rotate, req.Keep, req.MaxMB); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := s.store.UpdateSiteLogSettings(r.Context(), id, req.Rotate, req.Keep, req.MaxMB); err != nil {
		s.writeStoreError(w, err, "site")
		return
	}
	site.LogRotate, site.LogKeep, site.LogMaxMB = req.Rotate, req.Keep, req.MaxMB
	if err := s.ensureSiteLogs(site); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	s.audit(r, "site.logs.settings", "site:"+site.Name, map[string]any{
		"rotate": req.Rotate, "keep": req.Keep, "max_mb": req.MaxMB,
	})
	writeJSON(w, http.StatusOK, map[string]any{
		"log_rotate": req.Rotate, "log_keep": req.Keep, "log_max_mb": req.MaxMB,
	})
}

func (s *Server) updateSite(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	site, err := s.store.GetSiteByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "site")
		return
	}
	oldVersion := site.PHPVersion
	oldSite := *site
	oldOwners, _ := s.store.SiteOwnerIDs(r.Context(), id)
	oldOwnerID := int64(0)
	if len(oldOwners) > 0 {
		oldOwnerID = oldOwners[0]
	}
	var req updateSiteRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	if req.Domain != nil {
		domain, err := sites.NormalizeDomain(*req.Domain)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		if err := sites.ValidateDomain(domain); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		site.Domain = domain
	}
	if req.Aliases != nil {
		aliases, err := sites.NormalizeAliases(*req.Aliases)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		site.Aliases = aliases
	}
	if req.CanonicalHost != nil {
		canonical, err := sites.NormalizeCanonicalHost(*req.CanonicalHost)
		if err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		if err := sites.ValidateCanonicalHost(canonical, site.Domain, site.Aliases); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		site.CanonicalHost = canonical
	}
	if req.HTTPSEnabled != nil {
		site.HTTPSEnabled = *req.HTTPSEnabled
	}
	if req.HTTPSRedirect != nil {
		site.HTTPSRedirect = *req.HTTPSRedirect
	}
	if req.HTTP2 != nil {
		site.HTTP2 = *req.HTTP2
	}
	if req.PresetKey != nil {
		key := strings.TrimSpace(*req.PresetKey)
		if err := sites.ValidatePresetKey(key); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		if preset, err := s.store.GetPresetByKey(r.Context(), key); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", "unknown preset "+key)
			return
		} else if preset.OwnerID != 0 {
			writeError(w, http.StatusBadRequest, "bad_request", "preset "+key+" is not shared")
			return
		}
		site.PresetKey = key
	}
	if req.PHPVersion != nil {
		version := strings.TrimSpace(*req.PHPVersion)
		if err := s.validateSitePHP(r, version, req.EOLConfirmed); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		site.PHPVersion = version
	}
	if req.PHPSettings != nil {
		if err := sites.ValidatePHPSettings(*req.PHPSettings); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		site.PHPSettings = *req.PHPSettings
	}
	if req.IsActive != nil {
		site.IsActive = *req.IsActive
	}
	if req.UsageRetentionDays != nil {
		days := *req.UsageRetentionDays
		if days != 0 && (days < 1 || days > 365) {
			writeError(w, http.StatusBadRequest, "bad_request", "usage_retention_days must be 0 (default) or 1..365")
			return
		}
		site.UsageRetentionDays = days
	}
	if req.CustomIndex != nil {
		if err := sites.ValidateIndexFile(*req.CustomIndex); err != nil {
			writeError(w, http.StatusBadRequest, "bad_request", err.Error())
			return
		}
		site.CustomIndex = *req.CustomIndex
	}
	if req.Directives != nil {
		site.Directives = *req.Directives
	}
	ownerChanged := false
	newOwnerID := oldOwnerID
	var newRoot, oldSystemUser, newSystemUser string
	movedSite := false
	if req.OwnerIDs != nil {
		// Files live in the owner's home and are chowned to that account, so
		// a site cannot have several (or zero) owners.
		if len(*req.OwnerIDs) != 1 {
			writeError(w, http.StatusBadRequest, "bad_request", "у сайта должен быть ровно один владелец")
			return
		}
		for _, userID := range *req.OwnerIDs {
			if err := s.validateSiteOwner(r.Context(), userID); err != nil {
				writeError(w, http.StatusBadRequest, "bad_request", err.Error())
				return
			}
		}
		newOwnerID = (*req.OwnerIDs)[0]
		ownerChanged = newOwnerID != oldOwnerID || len(oldOwners) != 1
		if ownerChanged {
			if err := s.checkQuota(r.Context(), newOwnerID, quotaSites); err != nil {
				s.writeQuotaError(w, err)
				return
			}
			newSU, err := s.store.GetSystemUser(r.Context(), newOwnerID)
			if err != nil || newSU.Username == "" {
				writeError(w, http.StatusBadRequest, "bad_request", "у нового владельца нет системного аккаунта")
				return
			}
			newSystemUser = newSU.Username
			newRoot = sites.SiteRoot(site.Name, newSystemUser)
			if oldOwnerID > 0 {
				if oldSU, err := s.store.GetSystemUser(r.Context(), oldOwnerID); err == nil {
					oldSystemUser = oldSU.Username
				}
			}
			if newRoot != site.Root {
				if s.helper == nil {
					writeError(w, http.StatusServiceUnavailable, "helper_unavailable", "root helper is unavailable")
					return
				}
				if err := s.helper.MoveSite(site.Root, newRoot, newSystemUser); err != nil {
					writeError(w, http.StatusBadGateway, "helper_error", "перенос файлов сайта: "+err.Error())
					return
				}
				movedSite = true
			}
			site.Root = newRoot
		}
	}
	rollbackMove := func() {
		if !movedSite || s.helper == nil {
			return
		}
		target := oldSystemUser
		if target == "" {
			target = "www-data"
		}
		if err := s.helper.MoveSite(newRoot, oldSite.Root, target); err != nil {
			s.log.Warn("rollback site move", "site", site.Name, "from", newRoot, "to", oldSite.Root, "error", err)
			return
		}
		movedSite = false
	}
	if req.IndexContent != nil {
		indexPath := site.Root + "/public/" + site.CustomIndex
		if err := s.helper.WriteConfig(indexPath, *req.IndexContent, 0o644); err != nil {
			rollbackMove()
			writeError(w, http.StatusBadGateway, "helper_error", err.Error())
			return
		}
	}
	rollbackDB := func() {
		_ = s.store.UpdateSite(r.Context(), &oldSite)
		if req.OwnerIDs != nil {
			_ = s.store.SetSiteOwners(r.Context(), id, oldOwners)
		}
		rollbackMove()
	}
	// Persist before applying: a successful response must never describe a
	// configuration the database does not know about. Roll back if rendering
	// or validation of the new config fails.
	if err := s.store.UpdateSite(r.Context(), site); err != nil {
		rollbackMove()
		s.writeStoreError(w, err, "site")
		return
	}
	if req.OwnerIDs != nil {
		if err := s.store.SetSiteOwners(r.Context(), id, *req.OwnerIDs); err != nil {
			rollbackDB()
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	if err := s.applySite(r.Context(), site); err != nil {
		rollbackDB()
		writeError(w, http.StatusBadGateway, "apply_failed", err.Error())
		return
	}
	if ownerChanged {
		// Site-bound databases and scheduled jobs follow the site to its new
		// owner; backup policies owned by the old owner move as well.
		_ = s.store.SetSiteDatabasesOwner(r.Context(), id, newOwnerID)
		_ = s.store.SetSiteCronOwner(r.Context(), id, newOwnerID)
		s.transferSiteBackupPolicies(r.Context(), id, oldOwnerID, newOwnerID)
		if err := s.regenerateCron(r); err != nil {
			s.log.Warn("regenerate cron after site transfer", "site", site.Name, "error", err)
		}
	}
	if oldVersion != site.PHPVersion {
		// The old FPM master still has the removed pool loaded until reloaded.
		_ = s.helper.RemovePath(
			fmt.Sprintf("/etc/php/%s/fpm/pool.d/base200-%s.conf", oldVersion, site.Name), false)
		if err := s.reloadPHPFPM(r.Context(), oldVersion); err != nil {
			s.log.Warn("reload previous php-fpm version", "version", oldVersion, "error", err)
		}
	}
	audit := map[string]any{
		"id": site.ID, "domain": site.Domain, "preset": site.PresetKey,
		"php": site.PHPVersion,
	}
	if ownerChanged {
		audit["owner_ids"] = []int64{newOwnerID}
		audit["previous_owner_ids"] = oldOwners
	}
	s.audit(r, "site.update", "site:"+site.Name, audit)
	site, _ = s.store.GetSiteByID(r.Context(), id)
	s.warnEOL(r, site)
	writeJSON(w, http.StatusOK, s.SiteView(r.Context(), site))
}

// transferSiteBackupPolicies hands backup policies that reference the site
// from the previous owner to the new one, so the old account loses access to
// the site's archives.
func (s *Server) transferSiteBackupPolicies(ctx context.Context, siteID, oldOwner, newOwner int64) {
	if oldOwner == 0 || oldOwner == newOwner {
		return
	}
	policies, err := s.store.ListBackupPolicies(ctx, 0)
	if err != nil {
		return
	}
	for _, p := range policies {
		if p.OwnerID != oldOwner {
			continue
		}
		contains := false
		for _, id := range p.SiteIDs {
			if id == siteID {
				contains = true
				break
			}
		}
		if !contains {
			continue
		}
		_, _ = s.store.UpdateBackupPolicy(ctx, p.ID, newOwner, p.Name,
			p.SiteIDs, p.DBIDs, p.Schedule, p.Retention, p.CompressionLevel, p.Enabled)
	}
}

func (s *Server) applySiteHandler(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	if !s.canReadSite(r, id) {
		writeError(w, http.StatusNotFound, "not_found", "site not found")
		return
	}
	site, err := s.store.GetSiteByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "site")
		return
	}
	if err := s.applySite(r.Context(), site); err != nil {
		writeError(w, http.StatusBadGateway, "apply_failed", err.Error())
		return
	}
	s.audit(r, "site.apply", "site:"+site.Name, map[string]any{"id": site.ID})
	writeJSON(w, http.StatusOK, map[string]any{"applied": true, "config_path": sites.ConfigPath(id)})
}

func (s *Server) deleteSite(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	site, err := s.store.GetSiteByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "site")
		return
	}
	// Everything the site owns has to go with it: files, databases, logs,
	// backups, certificates and scheduled jobs. Capture bindings before the
	// row cascade removes the join table.
	boundDBs, _ := s.store.SiteDatabaseIDs(r.Context(), id)
	certs, _ := s.store.ListSiteCertificates(r.Context(), id)

	// Workers are systemd units linked to the site; stop and remove them
	// before the directory and database row disappear.
	if s.helper != nil {
		if workers, err := s.store.ListSiteWorkers(r.Context(), id); err == nil {
			for _, worker := range workers {
				if err := s.helper.WorkerDelete(worker.Unit); err != nil {
					writeError(w, http.StatusBadGateway, "helper_error", err.Error())
					return
				}
			}
		}
	}
	path := sites.ConfigPath(id)
	existed, old, err := s.helper.ReadFile(path)
	if err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	if existed {
		if err := s.helper.RemovePath(path, false); err != nil {
			writeError(w, http.StatusBadGateway, "helper_error", err.Error())
			return
		}
		valid, output, err := s.helper.NginxTest()
		if err != nil || !valid {
			_ = s.helper.WriteConfig(path, string(old), 0o644)
			writeError(w, http.StatusBadGateway, "apply_failed", "nginx test failed after removal: "+strings.TrimSpace(output))
			return
		}
		if err := s.helper.NginxReload(); err != nil {
			_ = s.helper.WriteConfig(path, string(old), 0o644)
			writeError(w, http.StatusBadGateway, "helper_error", err.Error())
			return
		}
	}
	if err := s.helper.RemovePath(site.Root, true); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	poolPath := sites.PoolPath(site)
	if err := s.helper.RemovePath(poolPath, false); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	if v, err := s.store.GetPHPVersion(r.Context(), site.PHPVersion); err == nil && v.Installed {
		if err := s.reloadPHPFPM(r.Context(), site.PHPVersion); err != nil {
			writeError(w, http.StatusBadGateway, "helper_error", err.Error())
			return
		}
	}
	// Basic Auth htpasswd belongs to the site as well.
	_ = s.helper.RemovePath(s.basicAuthPath(site), false)

	// Databases bound to the site are part of its data: drop them in the
	// engine, then remove their rows (users and bindings cascade).
	for _, dbID := range boundDBs {
		db, err := s.store.GetDatabaseByID(r.Context(), dbID)
		if err != nil {
			continue
		}
		if db.Engine == "postgresql" || db.Engine == "mysql" {
			if users, err := s.store.ListDBUsers(r.Context(), dbID); err == nil {
				for _, u := range users {
					if _, err := s.helper.Database("drop_user", db.Engine, "", u.Username, "", db.Name); err != nil {
						writeError(w, http.StatusBadGateway, "helper_error", err.Error())
						return
					}
				}
			}
			if _, err := s.helper.Database("drop_db", db.Engine, db.Name, "", "", ""); err != nil {
				writeError(w, http.StatusBadGateway, "helper_error", err.Error())
				return
			}
		}
		if err := s.store.DeleteDatabase(r.Context(), dbID); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	s.purgeSiteBackups(r.Context(), id, boundDBs)

	// Revoke/delete the site's Let's Encrypt certificates and their files.
	for _, cert := range certs {
		if s.helper != nil && cert.CertPath != "" {
			if _, err := s.helper.Certbot("delete", "", false, cert.CertPath); err != nil {
				s.log.Warn("delete site certificate", "site", site.Name, "cert", cert.ID, "error", err)
			}
		}
	}
	// Remove cron jobs bound to the site and regenerate the managed crontabs.
	for _, job := range s.listAllCron(r) {
		if job.SiteID == id {
			_ = s.store.DeleteCronJob(r.Context(), job.ID)
		}
	}
	if err := s.regenerateCron(r); err != nil {
		s.log.Warn("regenerate cron after site delete", "site", site.Name, "error", err)
	}

	if err := s.store.DeleteSite(r.Context(), id); err != nil {
		s.writeStoreError(w, err, "site")
		return
	}
	// Logs belong to the site: drop them together with their rotation
	// fragment, otherwise an orphaned directory would never be rotated.
	_ = s.helper.RemovePath(sites.SiteLogrotatePath(site.Name), false)
	_ = s.helper.RemovePath(sites.SiteLogDir(site.Name), true)
	s.audit(r, "site.delete", "site:"+site.Name, map[string]any{"id": id})
	w.WriteHeader(http.StatusNoContent)
}

// purgeSiteBackups removes every archive whose policy references the deleted
// site or one of its databases. Archive files go through the helper; policies
// that still reference other sites/databases keep working with the rest.
func (s *Server) purgeSiteBackups(ctx context.Context, siteID int64, dbIDs []int64) {
	policies, err := s.store.ListBackupPolicies(ctx, 0)
	if err != nil {
		return
	}
	removedDBs := make(map[int64]bool, len(dbIDs))
	for _, id := range dbIDs {
		removedDBs[id] = true
	}
	for _, p := range policies {
		touchesSite := false
		for _, id := range p.SiteIDs {
			if id == siteID {
				touchesSite = true
				break
			}
		}
		touchesDB := false
		for _, id := range p.DBIDs {
			if removedDBs[id] {
				touchesDB = true
				break
			}
		}
		if !touchesSite && !touchesDB {
			continue
		}
		backups, err := s.store.ListPolicyBackups(ctx, p.ID)
		if err == nil {
			for _, b := range backups {
				// Per-target archives of other sites/databases in the same
				// policy stay intact. Legacy combined archives have no target
				// metadata and are removed with the deleted target.
				if b.TargetType == "site" && b.TargetID != siteID {
					continue
				}
				if b.TargetType == "database" && !removedDBs[b.TargetID] {
					continue
				}
				if b.Path != "" && s.helper != nil {
					if err := s.helper.BackupDelete(b.Path); err != nil {
						s.log.Warn("delete backup archive of removed site", "backup", b.ID, "error", err)
					}
				}
				_ = s.store.DeleteBackup(ctx, b.ID)
			}
		}
		remainingSites := make([]int64, 0, len(p.SiteIDs))
		for _, id := range p.SiteIDs {
			if id != siteID {
				remainingSites = append(remainingSites, id)
			}
		}
		remainingDBs := make([]int64, 0, len(p.DBIDs))
		for _, id := range p.DBIDs {
			if !removedDBs[id] {
				remainingDBs = append(remainingDBs, id)
			}
		}
		if len(remainingSites) == 0 && len(remainingDBs) == 0 {
			_ = s.store.DeleteBackupPolicy(ctx, p.ID)
			continue
		}
		_, _ = s.store.UpdateBackupPolicy(ctx, p.ID, p.OwnerID, p.Name,
			remainingSites, remainingDBs, p.Schedule, p.Retention, p.CompressionLevel, p.Enabled)
	}
}

func (s *Server) listAllCron(r *http.Request) []store.CronJob {
	jobs, err := s.store.ListCronJobs(r.Context(), 0)
	if err != nil {
		return nil
	}
	return jobs
}

func (s *Server) writeStoreError(w http.ResponseWriter, err error, resource string) {
	if err == store.ErrNotFound {
		writeError(w, http.StatusNotFound, "not_found", resource+" not found")
		return
	}
	if strings.Contains(err.Error(), "UNIQUE") {
		writeError(w, http.StatusConflict, "conflict", resource+" already exists")
		return
	}
	writeError(w, http.StatusInternalServerError, "internal", err.Error())
}
