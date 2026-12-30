package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/dmitrymenshikov/base200/internal/helper"
	"github.com/dmitrymenshikov/base200/internal/store"
)

func (s *Server) listBackupPolicies(w http.ResponseWriter, r *http.Request) {
	userID := int64(0)
	if !isAdmin(r) {
		p := principalFrom(r)
		if p == nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		userID = p.UserID
	}
	list, err := s.store.ListBackupPolicies(r.Context(), userID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if list == nil {
		list = []store.BackupPolicy{}
	}
	writeJSON(w, http.StatusOK, list)
}

// validateBackupPolicyTargets enforces the non-empty target rule and keeps
// client-owned policies within the owner's sites and databases. A policy
// owned by an administrator may span sites and databases of any user.
func (s *Server) validateBackupPolicyTargets(r *http.Request, owner *store.User, siteIDs, dbIDs []int64) error {
	if len(siteIDs) == 0 && len(dbIDs) == 0 {
		return fmt.Errorf("at least one site or database is required")
	}
	unrestricted := owner.Role == "admin"
	var ownedSites map[int64]bool
	if !unrestricted {
		ids, err := s.store.UserSiteIDs(r.Context(), owner.ID)
		if err != nil {
			return err
		}
		ownedSites = make(map[int64]bool, len(ids))
		for _, id := range ids {
			ownedSites[id] = true
		}
	}
	for _, id := range siteIDs {
		if _, err := s.store.GetSiteByID(r.Context(), id); err != nil {
			return fmt.Errorf("unknown site id %d", id)
		}
		if !unrestricted && !ownedSites[id] {
			return fmt.Errorf("site %d does not belong to the policy owner", id)
		}
	}
	for _, id := range dbIDs {
		db, err := s.store.GetDatabaseByID(r.Context(), id)
		if err != nil {
			return fmt.Errorf("unknown database id %d", id)
		}
		if !unrestricted && db.OwnerID != owner.ID {
			return fmt.Errorf("database %d does not belong to the policy owner", id)
		}
	}
	return nil
}

func (s *Server) createBackupPolicy(w http.ResponseWriter, r *http.Request) {
	var req struct {
		OwnerID          int64   `json:"owner_id"`
		Name             string  `json:"name"`
		SiteIDs          []int64 `json:"site_ids"`
		DBIDs            []int64 `json:"db_ids"`
		Schedule         string  `json:"schedule"`
		Retention        int     `json:"retention"`
		CompressionLevel int     `json:"compression_level"`
		Enabled          *bool   `json:"enabled"`
	}
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	if !isAdmin(r) {
		p := principalFrom(r)
		if p == nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		// Clients always create policies for themselves; owner_id is never
		// taken from the request body.
		req.OwnerID = p.UserID
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" || !validCronSchedule(req.Schedule) {
		writeError(w, http.StatusBadRequest, "bad_request", "name and a 5-field schedule are required")
		return
	}
	if req.Retention < 1 || req.Retention > 365 {
		req.Retention = 7
	}
	if req.CompressionLevel < 1 || req.CompressionLevel > 9 {
		req.CompressionLevel = 3
	}
	if req.OwnerID <= 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "owner_id is required")
		return
	}
	owner, err := s.store.GetUserByID(r.Context(), req.OwnerID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "unknown owner id "+strconv.FormatInt(req.OwnerID, 10))
		return
	}
	if err := s.validateBackupPolicyTargets(r, owner, req.SiteIDs, req.DBIDs); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	enabled := true
	if req.Enabled != nil {
		enabled = *req.Enabled
	}
	p, err := s.store.CreateBackupPolicy(r.Context(), req.OwnerID, req.Name,
		req.SiteIDs, req.DBIDs, req.Schedule, req.Retention, req.CompressionLevel, enabled)
	if err != nil {
		s.writeStoreError(w, err, "backup policy")
		return
	}
	s.audit(r, "backup.policy.create", "backup:"+p.Name, map[string]any{"id": p.ID})
	writeJSON(w, http.StatusCreated, p)
}

func (s *Server) deleteBackupPolicy(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid policy id")
		return
	}
	p, err := s.store.GetBackupPolicy(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "backup policy")
		return
	}
	if !isAdmin(r) {
		principal := principalFrom(r)
		if principal == nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		if p.OwnerID != principal.UserID {
			writeError(w, http.StatusNotFound, "not_found", "backup policy not found")
			return
		}
	}
	if err := s.store.DeleteBackupPolicy(r.Context(), id); err != nil {
		s.writeStoreError(w, err, "backup policy")
		return
	}
	s.audit(r, "backup.policy.delete", fmt.Sprintf("backup:%d", id), nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) getBackupPolicy(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid policy id")
		return
	}
	p, err := s.store.GetBackupPolicy(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "backup policy")
		return
	}
	if !isAdmin(r) {
		principal := principalFrom(r)
		if principal == nil || p.OwnerID != principal.UserID {
			writeError(w, http.StatusForbidden, "forbidden", "cannot read another user's policy")
			return
		}
	}
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) updateBackupPolicy(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid policy id")
		return
	}
	current, err := s.store.GetBackupPolicy(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "backup policy")
		return
	}
	if !isAdmin(r) {
		principal := principalFrom(r)
		if principal == nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		if current.OwnerID != principal.UserID {
			writeError(w, http.StatusNotFound, "not_found", "backup policy not found")
			return
		}
	}
	var req struct {
		OwnerID          *int64   `json:"owner_id"`
		Name             *string  `json:"name"`
		SiteIDs          *[]int64 `json:"site_ids"`
		DBIDs            *[]int64 `json:"db_ids"`
		Schedule         *string  `json:"schedule"`
		Retention        *int     `json:"retention"`
		CompressionLevel *int     `json:"compression_level"`
		Enabled          *bool    `json:"enabled"`
	}
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	if !isAdmin(r) {
		// Clients cannot transfer a policy to another owner.
		req.OwnerID = nil
	}
	if req.OwnerID != nil {
		current.OwnerID = *req.OwnerID
	}
	if req.Name != nil {
		current.Name = strings.TrimSpace(*req.Name)
	}
	if req.SiteIDs != nil {
		current.SiteIDs = *req.SiteIDs
	}
	if req.DBIDs != nil {
		current.DBIDs = *req.DBIDs
	}
	if req.Schedule != nil {
		current.Schedule = *req.Schedule
	}
	if req.Retention != nil {
		current.Retention = *req.Retention
	}
	if req.CompressionLevel != nil {
		current.CompressionLevel = *req.CompressionLevel
	}
	if req.Enabled != nil {
		current.Enabled = *req.Enabled
	}
	if current.Name == "" || !validCronSchedule(current.Schedule) {
		writeError(w, http.StatusBadRequest, "bad_request", "name and a 5-field schedule are required")
		return
	}
	if current.Retention < 1 || current.Retention > 365 {
		current.Retention = 7
	}
	if current.CompressionLevel < 1 || current.CompressionLevel > 9 {
		current.CompressionLevel = 3
	}
	if current.OwnerID <= 0 {
		writeError(w, http.StatusBadRequest, "bad_request", "owner_id is required")
		return
	}
	owner, err := s.store.GetUserByID(r.Context(), current.OwnerID)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "unknown owner id "+strconv.FormatInt(current.OwnerID, 10))
		return
	}
	if err := s.validateBackupPolicyTargets(r, owner, current.SiteIDs, current.DBIDs); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	p, err := s.store.UpdateBackupPolicy(r.Context(), id, current.OwnerID, current.Name,
		current.SiteIDs, current.DBIDs, current.Schedule, current.Retention, current.CompressionLevel, current.Enabled)
	if err != nil {
		s.writeStoreError(w, err, "backup policy")
		return
	}
	s.audit(r, "backup.policy.update", fmt.Sprintf("backup:%d", id), map[string]any{"name": p.Name})
	writeJSON(w, http.StatusOK, p)
}

func (s *Server) listBackups(w http.ResponseWriter, r *http.Request) {
	policyID := int64(0)
	if raw := r.URL.Query().Get("policy_id"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid policy_id")
			return
		}
		policyID = v
	}
	var (
		list []store.Backup
		err  error
	)
	if isAdmin(r) {
		list, err = s.store.ListBackups(r.Context(), policyID)
	} else {
		// Clients only see archives produced by their own policies.
		p := principalFrom(r)
		if p == nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		list, err = s.store.ListBackupsForOwner(r.Context(), p.UserID, policyID)
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if list == nil {
		list = []store.Backup{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) downloadBackup(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid backup id")
		return
	}
	// Clients may download only archives produced by their own policies;
	// panel snapshots and other users' archives answer 404, not 403, so an id
	// probe does not even confirm the archive exists.
	if !isAdmin(r) {
		p := principalFrom(r)
		if p == nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		owner, err := s.store.BackupOwner(r.Context(), id)
		if err != nil || owner != p.UserID || owner == 0 {
			writeError(w, http.StatusNotFound, "not_found", "backup not found")
			return
		}
	}
	backup, err := s.store.GetBackup(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "backup")
		return
	}
	if backup.Status != "done" || backup.Path == "" {
		writeError(w, http.StatusConflict, "backup_not_ready", "archive is not available")
		return
	}
	if err := helper.ValidateBackupPath(backup.Path); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	name := filepath.Base(backup.Path)
	if name == "." || name == string(filepath.Separator) {
		name = "backup.tar.gz"
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", name))
	w.Header().Set("Cache-Control", "no-store")
	s.audit(r, "backup.download", fmt.Sprintf("backup:%d", id), map[string]any{"name": backup.Name})
	http.ServeFile(w, r, backup.Path)
}

// deleteBackup removes the archive file through the root helper and then drops
// its record. A failed backup may have no file yet — in that case only the
// record is removed.
func (s *Server) deleteBackup(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid backup id")
		return
	}
	backup, err := s.store.GetBackup(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "backup")
		return
	}
	if backup.Path != "" {
		if s.helper == nil {
			writeError(w, http.StatusServiceUnavailable, "helper_unavailable", "root helper is unavailable")
			return
		}
		if err := helper.ValidateBackupPath(backup.Path); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		if err := s.helper.BackupDelete(backup.Path); err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
	}
	if err := s.store.DeleteBackup(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "backup.delete", fmt.Sprintf("backup:%d", id), map[string]any{"name": backup.Name})
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) runBackup(w http.ResponseWriter, r *http.Request) {
	var req struct {
		PolicyID int64 `json:"policy_id"`
	}
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	policy, err := s.store.GetBackupPolicy(r.Context(), req.PolicyID)
	if err != nil {
		s.writeStoreError(w, err, "backup policy")
		return
	}
	if !isAdmin(r) {
		principal := principalFrom(r)
		if principal == nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		if policy.OwnerID != principal.UserID {
			writeError(w, http.StatusNotFound, "not_found", "backup policy not found")
			return
		}
	}
	payload, _ := json.Marshal(map[string]int64{"policy_id": req.PolicyID})
	job, err := s.store.CreateJob(r.Context(), "backup.run", string(payload), actor(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "backup.run", fmt.Sprintf("backup:%d", req.PolicyID), map[string]any{"job_id": job.ID})
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) restoreBackup(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	var req struct {
		BackupID int64 `json:"backup_id"`
	}
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	backup, err := s.store.GetBackup(r.Context(), req.BackupID)
	if err != nil {
		s.writeStoreError(w, err, "backup")
		return
	}
	if backup.Status != "done" {
		writeError(w, http.StatusBadRequest, "bad_request", "backup is not finished successfully")
		return
	}
	if backup.Kind == "panel" {
		// Restoring the live core database from inside base200d would replace
		// files the running daemon has open. Panel restore is an offline
		// operation performed from the host with base200d stopped.
		writeError(w, http.StatusBadRequest, "bad_request", "panel restore requires a stopped daemon")
		return
	}
	payload, _ := json.Marshal(map[string]any{"backup_id": req.BackupID, "kind": backup.Kind})
	job, err := s.store.CreateJob(r.Context(), "backup.restore", string(payload), actor(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "backup.restore", fmt.Sprintf("backup:%d", req.BackupID), map[string]any{"job_id": job.ID})
	writeJSON(w, http.StatusAccepted, job)
}

func (s *Server) panelBackup(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	payload := "{}"
	job, err := s.store.CreateJob(r.Context(), "panel.backup", payload, actor(r))
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "panel.backup", "panel", map[string]any{"job_id": job.ID})
	writeJSON(w, http.StatusAccepted, job)
}
