package api

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/dmitrymenshikov/base200/internal/helper"
	"github.com/dmitrymenshikov/base200/internal/store"
)

const maxSiteWorkers = 10

var reWorkerName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,23}$`)

func (s *Server) workerWithStatus(r *http.Request, w *store.SiteWorker) {
	w.Active = false
	w.Status = "unknown"
	if s.helper == nil {
		return
	}
	status, err := s.helper.SystemctlStatus(w.Unit)
	if err != nil {
		return
	}
	w.Status = status
	w.Active = status == "active"
}

func (s *Server) listSiteWorkers(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	if _, err := s.store.GetSiteByID(r.Context(), id); err != nil {
		s.writeStoreError(w, err, "site")
		return
	}
	if !s.canReadSite(r, id) {
		writeError(w, http.StatusNotFound, "not_found", "site not found")
		return
	}
	list, err := s.store.ListSiteWorkers(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if list == nil {
		list = []store.SiteWorker{}
	}
	for i := range list {
		s.workerWithStatus(r, &list[i])
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) createSiteWorker(w http.ResponseWriter, r *http.Request) {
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
	if !s.canReadSite(r, id) {
		writeError(w, http.StatusNotFound, "not_found", "site not found")
		return
	}
	if s.helper == nil {
		writeError(w, http.StatusServiceUnavailable, "helper_unavailable", "root helper is not configured")
		return
	}
	var req struct {
		Name    string `json:"name"`
		Command string `json:"command"`
	}
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	name := strings.ToLower(strings.TrimSpace(req.Name))
	command := strings.TrimSpace(req.Command)
	if !reWorkerName.MatchString(name) {
		writeError(w, http.StatusBadRequest, "bad_request", "worker name must be 1..24 lowercase latin letters, digits or hyphens")
		return
	}
	if command == "" || len(command) > 2000 || strings.ContainsAny(command, "\x00\r\n") {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid worker command")
		return
	}
	existing, err := s.store.ListSiteWorkers(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if len(existing) >= maxSiteWorkers {
		writeError(w, http.StatusBadRequest, "bad_request", fmt.Sprintf("у сайта может быть не более %d воркеров", maxSiteWorkers))
		return
	}
	for _, worker := range existing {
		if worker.Name == name {
			writeError(w, http.StatusConflict, "conflict", "воркер с таким именем уже есть")
			return
		}
	}
	username := s.siteWorkerUser(r.Context(), id)
	if username == "" {
		writeError(w, http.StatusBadRequest, "bad_request", "у сайта нет UNIX-пользователя владельца — воркер нельзя запустить")
		return
	}
	unit := fmt.Sprintf("base200-worker-%d-%s.service", site.ID, name)
	description := site.Domain + " / " + name
	if err := s.helper.WorkerApply(helper.WorkerSpec{
		Unit: unit, Username: username, Workdir: site.Root,
		Command: command, Description: description,
	}); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	worker, err := s.store.CreateSiteWorker(r.Context(), id, name, command, unit)
	if err != nil {
		_ = s.helper.WorkerDelete(unit)
		s.writeStoreError(w, err, "worker")
		return
	}
	s.workerWithStatus(r, worker)
	s.audit(r, "site.worker.create", fmt.Sprintf("site:%s/worker:%s", site.Name, name), map[string]any{"unit": unit})
	writeJSON(w, http.StatusCreated, worker)
}

func (s *Server) siteWorkerUser(ctx context.Context, siteID int64) string {
	owner, _ := s.siteOwnerAccount(ctx, siteID)
	if owner == "" || owner == "www-data" {
		return ""
	}
	return owner
}

func (s *Server) siteWorkerAction(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	siteID, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	workerID, err := strconv.ParseInt(r.PathValue("worker"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid worker id")
		return
	}
	if !s.canReadSite(r, siteID) {
		writeError(w, http.StatusNotFound, "not_found", "site not found")
		return
	}
	worker, err := s.store.GetSiteWorker(r.Context(), siteID, workerID)
	if err != nil {
		s.writeStoreError(w, err, "worker")
		return
	}
	var req struct {
		Action string `json:"action"`
	}
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	action := strings.ToLower(strings.TrimSpace(req.Action))
	if action != "start" && action != "stop" && action != "restart" {
		writeError(w, http.StatusBadRequest, "bad_request", "action must be start, stop or restart")
		return
	}
	if s.helper == nil {
		writeError(w, http.StatusServiceUnavailable, "helper_unavailable", "root helper is not configured")
		return
	}
	if _, err := s.helper.ServiceUnit(worker.Unit, action); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	s.workerWithStatus(r, worker)
	s.audit(r, "site.worker."+action, fmt.Sprintf("worker:%d", worker.ID), map[string]any{"unit": worker.Unit})
	writeJSON(w, http.StatusOK, worker)
}

func (s *Server) deleteSiteWorker(w http.ResponseWriter, r *http.Request) {
	if !s.requireAdmin(w, r) {
		return
	}
	siteID, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid site id")
		return
	}
	workerID, err := strconv.ParseInt(r.PathValue("worker"), 10, 64)
	if err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid worker id")
		return
	}
	if !s.canReadSite(r, siteID) {
		writeError(w, http.StatusNotFound, "not_found", "site not found")
		return
	}
	worker, err := s.store.GetSiteWorker(r.Context(), siteID, workerID)
	if err != nil {
		s.writeStoreError(w, err, "worker")
		return
	}
	if s.helper == nil {
		writeError(w, http.StatusServiceUnavailable, "helper_unavailable", "root helper is not configured")
		return
	}
	if err := s.helper.WorkerDelete(worker.Unit); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	if err := s.store.DeleteSiteWorker(r.Context(), siteID, workerID); err != nil {
		s.writeStoreError(w, err, "worker")
		return
	}
	s.audit(r, "site.worker.delete", fmt.Sprintf("worker:%d", workerID), map[string]any{"unit": worker.Unit})
	w.WriteHeader(http.StatusNoContent)
}
