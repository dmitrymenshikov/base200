package api

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"github.com/dmitrymenshikov/base200/internal/sites"
	"github.com/dmitrymenshikov/base200/internal/store"
)

type presetRequest struct {
	Key         string `json:"key"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Category    string `json:"category"`
	Version     string `json:"version"`
	Template    string `json:"template"`
	OriginKey   string `json:"origin_key"`
}

type presetPatch struct {
	Name        *string `json:"name"`
	Description *string `json:"description"`
	Category    *string `json:"category"`
	Version     *string `json:"version"`
	Template    *string `json:"template"`
}

func (s *Server) listPresets(w http.ResponseWriter, r *http.Request) {
	var (
		list []store.Preset
		err  error
	)
	if isAdmin(r) {
		list, err = s.store.ListPresets(r.Context())
	} else if p := principalFrom(r); p != nil {
		// Clients may only use shared presets. Private nginx templates are
		// never exposed: arbitrary template text means arbitrary directives.
		list, err = s.store.ListPresetsForUser(r.Context(), 0)
	} else {
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if list == nil {
		list = []store.Preset{}
	}
	writeJSON(w, http.StatusOK, list)
}

// visiblePreset enforces preset scoping. Shared presets are readable by
// everyone; private presets are visible to administrators only. A missing
// private preset answers 404, not 403, so its existence is not confirmed.
func (s *Server) visiblePreset(w http.ResponseWriter, r *http.Request, id int64) (*store.Preset, bool) {
	p, err := s.store.GetPresetByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "preset")
		return nil, false
	}
	if isAdmin(r) || p.OwnerID == 0 {
		return p, true
	}
	writeError(w, http.StatusNotFound, "not_found", "preset not found")
	return nil, false
}

func (s *Server) getPreset(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid preset id")
		return
	}
	p, ok := s.visiblePreset(w, r, id)
	if !ok {
		return
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) createPreset(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var req presetRequest
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&req); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	req.Key = strings.TrimSpace(req.Key)
	req.Name = strings.TrimSpace(req.Name)
	if err := sites.ValidatePresetKey(req.Key); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if req.Name == "" || req.Template == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "name and template are required")
		return
	}
	if _, err := s.store.GetPresetByKey(r.Context(), req.Key); err == nil {
		writeError(w, http.StatusConflict, "preset_exists",
			"preset key "+req.Key+" already exists; choose another key")
		return
	}
	// Administrators create shared presets (owner_id = 0) for every client.
	p, err := s.store.CreatePreset(r.Context(), req.Key, req.Name, req.Description,
		req.Category, req.Version, req.Template, req.OriginKey, false, 0)
	if err != nil {
		s.writeStoreError(w, err, "preset")
		return
	}
	s.audit(r, "preset.create", "preset:"+p.Key, map[string]any{"id": p.ID})
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) updatePreset(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid preset id")
		return
	}
	p, ok := s.visiblePreset(w, r, id)
	if !ok {
		return
	}
	var patch presetPatch
	if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 1<<20)).Decode(&patch); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid JSON body")
		return
	}
	if patch.Name != nil {
		p.Name = strings.TrimSpace(*patch.Name)
	}
	if patch.Description != nil {
		p.Description = *patch.Description
	}
	if patch.Category != nil {
		p.Category = *patch.Category
	}
	if patch.Version != nil {
		p.Version = *patch.Version
	}
	if patch.Template != nil {
		p.Template = *patch.Template
	}
	if p.Name == "" || p.Template == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "name and template must not be empty")
		return
	}
	// A manual edit is accepted as the new local etalon.
	if err := s.store.UpdatePreset(r.Context(), p.ID, p.Name, p.Description, p.Category,
		p.Version, p.Template, false); err != nil {
		s.writeStoreError(w, err, "preset")
		return
	}
	s.audit(r, "preset.update", "preset:"+p.Key, map[string]any{"id": p.ID})
	p, _ = s.store.GetPresetByID(r.Context(), id)
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) deletePreset(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid preset id")
		return
	}
	p, ok := s.visiblePreset(w, r, id)
	if !ok {
		return
	}
	// A system etalon is part of the product: deleting it would silently
	// change what every new site is built from. Restoring is the only path.
	if p.IsSystem {
		writeError(w, http.StatusConflict, "system_preset",
			"system preset cannot be deleted; edit it or clone it instead")
		return
	}
	// A preset used by a site is a live dependency: deleting it would break
	// the next config rebuild. Reassign those sites first.
	used, err := s.store.CountSitesUsingPreset(r.Context(), p.Key)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if used > 0 {
		writeError(w, http.StatusConflict, "preset_in_use",
			"preset is used by "+strconv.Itoa(used)+" site(s); switch them to another preset first")
		return
	}
	if err := s.store.DeletePreset(r.Context(), id); err != nil {
		s.writeStoreError(w, err, "preset")
		return
	}
	s.audit(r, "preset.delete", "preset:"+p.Key, map[string]any{"id": id})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) duplicatePreset(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid preset id")
		return
	}
	p, ok := s.visiblePreset(w, r, id)
	if !ok {
		return
	}
	base := p.Key + "-copy"
	key := base
	for n := 2; ; n++ {
		if _, err := s.store.GetPresetByKey(r.Context(), key); err == store.ErrNotFound {
			break
		}
		key = base + "-" + strconv.Itoa(n)
	}
	dup, err := s.store.CreatePreset(r.Context(), key, p.Name+" (копия)", p.Description,
		p.Category, p.Version, p.Template, p.Key, false, 0)
	if err != nil {
		s.writeStoreError(w, err, "preset")
		return
	}
	s.audit(r, "preset.duplicate", "preset:"+dup.Key, map[string]any{
		"id": dup.ID, "origin": p.Key,
	})
	writeJSON(w, http.StatusCreated, dup)
}

func (s *Server) restorePresets(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	changed, err := sites.RestoreDefaults(r.Context(), s.store)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "preset.restore_defaults", "presets:system", map[string]any{"changed": changed})
	writeJSON(w, http.StatusOK, map[string]any{"restored": changed})
}
