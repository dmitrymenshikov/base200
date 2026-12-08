package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"

	"github.com/dmitrymenshikov/base200/internal/phpversions"
	"github.com/dmitrymenshikov/base200/internal/store"
)

func (s *Server) listPHPVersions(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListPHPVersions(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if list == nil {
		list = []store.PHPVersion{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) getPHPVersion(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	v, err := s.store.GetPHPVersion(r.Context(), r.PathValue("version"))
	if err != nil {
		s.writeStoreError(w, err, "php version")
		return
	}
	writeJSON(w, http.StatusOK, v)
}

type phpVersionPatch struct {
	Enabled   *bool   `json:"enabled"`
	IsDefault *bool   `json:"is_default"`
	Status    *string `json:"status"`
	EOLDate   *string `json:"eol_date"`
}

func (s *Server) updatePHPVersion(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	version := r.PathValue("version")
	v, err := s.store.GetPHPVersion(r.Context(), version)
	if err != nil {
		s.writeStoreError(w, err, "php version")
		return
	}
	var patch phpVersionPatch
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&patch); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	if patch.IsDefault != nil {
		if !*patch.IsDefault {
			writeError(w, http.StatusBadRequest, "bad_request", "cannot unset default without setting another version")
			return
		}
		if err := s.store.SetPHPDefault(r.Context(), version); err != nil {
			if err == store.ErrNotInstalled {
				writeError(w, http.StatusBadRequest, "not_installed", "PHP "+version+" is not installed")
			} else {
				writeError(w, http.StatusInternalServerError, "internal", err.Error())
			}
			return
		}
	}
	if patch.Enabled != nil {
		if err := s.store.SetPHPEnabled(r.Context(), version, *patch.Enabled); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	if patch.Status != nil || patch.EOLDate != nil {
		status, eol := v.Status, v.EOLDate
		if patch.Status != nil {
			status = *patch.Status
		}
		if patch.EOLDate != nil {
			eol = *patch.EOLDate
		}
		if status != "active" && status != "security-only" && status != "eol" {
			writeError(w, http.StatusBadRequest, "bad_request", "status must be active, security-only or eol")
			return
		}
		if err := s.store.SetPHPMetadata(r.Context(), version, status, eol,
			v.SecurityDate, "manual"); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	s.audit(r, "php.version.update", "php:"+version, patch)
	v, _ = s.store.GetPHPVersion(r.Context(), version)
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) installPHPVersion(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	version := r.PathValue("version")
	v, err := s.store.GetPHPVersion(r.Context(), version)
	if err != nil {
		s.writeStoreError(w, err, "php version")
		return
	}
	if v.Installed {
		writeError(w, http.StatusConflict, "already_installed", "PHP "+version+" is already installed")
		return
	}
	if _, ok := phpversions.Get(version); !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "PHP "+version+" is not in the registry")
		return
	}
	payload, _ := json.Marshal(map[string]string{"version": version})
	job, err := s.store.CreateJob(r.Context(), "php.install", string(payload), actor(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "php.version.install", "php:"+version, map[string]any{"job_id": job.ID})
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) updatePHPVersionPackages(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	version := r.PathValue("version")
	v, err := s.store.GetPHPVersion(r.Context(), version)
	if err != nil {
		s.writeStoreError(w, err, "php version")
		return
	}
	if !v.Installed {
		writeError(w, http.StatusBadRequest, "not_installed", "PHP "+version+" is not installed")
		return
	}
	if _, ok := phpversions.Get(version); !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "PHP "+version+" is not in the registry")
		return
	}
	payload, _ := json.Marshal(map[string]string{"version": version})
	job, err := s.store.CreateJob(r.Context(), "php.update", string(payload), actor(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "php.version.update_packages", "php:"+version, map[string]any{"job_id": job.ID})
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) refreshPHPVersions(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	n, err := phpversions.Refresh(r.Context(), s.store)
	if err != nil {
		writeError(w, http.StatusBadGateway, "refresh_failed", err.Error())
		return
	}
	s.audit(r, "php.version.refresh", "php:registry", map[string]any{"updated": n})
	writeJSON(w, http.StatusOK, map[string]any{"updated": n, "source": "endoflife.date"})
}

func (s *Server) listPHPModules(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	list, err := s.store.ListPHPModules(r.Context(), r.PathValue("version"))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if list == nil {
		list = []store.PHPModule{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) installPHPModule(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	version := r.PathValue("version")
	var req struct {
		Name string `json:"name"`
	}
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if err := validatePHPModuleName(req.Name); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if v, err := s.store.GetPHPVersion(r.Context(), version); err != nil || !v.Installed {
		writeError(w, http.StatusBadRequest, "not_installed", "PHP "+version+" is not installed")
		return
	}
	payload, _ := json.Marshal(map[string]string{"version": version, "module": req.Name})
	job, err := s.store.CreateJob(r.Context(), "php.module.install", string(payload), actor(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "php.module.install", "php:"+version+"/"+req.Name, map[string]any{"job_id": job.ID})
	writeJSON(w, http.StatusAccepted, job)
}

type phpModulePatch struct {
	Enabled *bool `json:"enabled"`
}

func (s *Server) updatePHPModule(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	version, name := r.PathValue("version"), r.PathValue("name")
	if err := validatePHPModuleName(name); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	var patch phpModulePatch
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&patch); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	if patch.Enabled == nil {
		writeError(w, http.StatusBadRequest, "bad_request", "enabled is required")
		return
	}
	action := "disable"
	if *patch.Enabled {
		action = "enable"
	}
	if err := s.helper.PHPModule(version, name, action); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	// phpenmod/phpdismod only changes config symlinks; running FPM workers keep
	// the old extension set until the service reloads.
	if err := s.helper.PHPFPMReload(version); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", "reload php-fpm: "+err.Error())
		return
	}
	if err := s.store.SetPHPModuleEnabled(r.Context(), version, name, *patch.Enabled); err != nil {
		s.writeStoreError(w, err, "module")
		return
	}
	s.audit(r, "php.module."+action, "php:"+version+"/"+name, nil)
	m, _ := s.store.GetPHPModule(r.Context(), version, name)
	writeJSON(w, http.StatusOK, m)
}

func (s *Server) removePHPModule(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	version, name := r.PathValue("version"), r.PathValue("name")
	if err := validatePHPModuleName(name); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	payload, _ := json.Marshal(map[string]string{"version": version, "module": name})
	job, err := s.store.CreateJob(r.Context(), "php.module.remove", string(payload), actor(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "php.module.remove", "php:"+version+"/"+name, map[string]any{"job_id": job.ID})
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) refreshPHPModules(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	version := r.PathValue("version")
	v, err := s.store.GetPHPVersion(r.Context(), version)
	if err != nil || !v.Installed {
		writeError(w, http.StatusBadRequest, "not_installed", "PHP "+version+" is not installed")
		return
	}
	enabled, available, err := s.helper.PHPModuleScan(version)
	if err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	enabledSet := make(map[string]bool, len(enabled))
	for _, name := range enabled {
		enabledSet[name] = true
	}
	availableSet := make(map[string]bool, len(available))
	for _, name := range available {
		availableSet[name] = true
	}
	// Existing rows stay if the module is real or offered in the registry;
	// rows for always-on PHP built-ins are dropped so they are not shown as
	// removable packages in the panel.
	existing, err := s.store.ListPHPModules(r.Context(), version)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	known := make(map[string]bool, len(phpversions.KnownModules))
	for _, name := range phpversions.KnownModules {
		known[name] = true
	}
	for _, m := range existing {
		switch {
		case availableSet[m.Name]:
			if err := s.store.UpsertPHPModule(r.Context(), version, m.Name, true, enabledSet[m.Name]); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", err.Error())
				return
			}
		case known[m.Name]:
			if err := s.store.UpsertPHPModule(r.Context(), version, m.Name, false, false); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", err.Error())
				return
			}
		default:
			if err := s.store.DeletePHPModule(r.Context(), version, m.Name); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", err.Error())
				return
			}
		}
	}
	for name := range availableSet {
		if err := s.store.UpsertPHPModule(r.Context(), version, name, true, enabledSet[name]); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	s.audit(r, "php.module.scan", "php:"+version, map[string]any{
		"enabled": len(enabledSet), "available": len(availableSet),
	})
	list, _ := s.store.ListPHPModules(r.Context(), version)
	if list == nil {
		list = []store.PHPModule{}
	}
	writeJSON(w, http.StatusOK, list)
}

func validatePHPModuleName(name string) error {
	if name == "" || strings.ContainsAny(name, "/\\.,") || len(name) > 40 {
		return fmt.Errorf("invalid module name %q", name)
	}
	return nil
}
