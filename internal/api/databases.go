package api

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/dmitrymenshikov/base200/internal/auth"
	"github.com/dmitrymenshikov/base200/internal/helper"
	"github.com/dmitrymenshikov/base200/internal/store"
)

// dbNameRe mirrors the helper allowlist; the API rejects early so the caller
// gets a 400 instead of a helper error.
var dbNameRe = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]{0,62}$`)

func (s *Server) canManageDatabase(r *http.Request, ownerID int64) bool {
	return isAdmin(r) || (principalFrom(r) != nil && principalFrom(r).UserID == ownerID)
}

// engineReady gives a clear 409 instead of a cryptic helper socket error when
// the operator tries to create a database on a service that is not installed.
func (s *Server) engineReady(ctx context.Context, engine string) bool {
	svc, err := s.store.GetService(ctx, engine)
	return err == nil && svc.Installed
}

func (s *Server) listDatabases(w http.ResponseWriter, r *http.Request) {
	ownerID := int64(0)
	if !isAdmin(r) {
		p := principalFrom(r)
		if p == nil {
			writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
			return
		}
		ownerID = p.UserID
	}
	list, err := s.store.ListDatabases(r.Context(), ownerID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if list == nil {
		list = []store.Database{}
	}
	writeJSON(w, http.StatusOK, list)
}

type createDatabaseRequest struct {
	Name    string `json:"name"`
	Engine  string `json:"engine"`
	OwnerID int64  `json:"owner_id"`
	RedisDB int    `json:"redis_db"`
}

func (s *Server) createDatabase(w http.ResponseWriter, r *http.Request) {
	var req createDatabaseRequest
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Engine == "" {
		req.Engine = "postgresql"
	}
	if req.Engine == "redis" {
		// Redis is a cache/message broker, not a database to create here.
		writeError(w, http.StatusBadRequest, "bad_request",
			"Redis — только кэш и брокер сообщений; базы данных создаются PostgreSQL и MySQL")
		return
	}
	if req.Engine != "postgresql" && req.Engine != "mysql" {
		writeError(w, http.StatusBadRequest, "bad_request", "engine must be postgresql or mysql")
		return
	}
	if !dbNameRe.MatchString(req.Name) {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid database name")
		return
	}
	if req.OwnerID == 0 && !isAdmin(r) {
		req.OwnerID = principalFrom(r).UserID
	}
	if !isAdmin(r) {
		if err := s.checkQuota(r.Context(), req.OwnerID, quotaDatabases); err != nil {
			s.writeQuotaError(w, err)
			return
		}
	}
	if !s.canManageDatabase(r, req.OwnerID) {
		writeError(w, http.StatusForbidden, "forbidden", "cannot create a database for another owner")
		return
	}
	// The database quota belongs to the owner, whoever creates the database.
	// An unowned database (owner 0, admin only) is not subject to a quota.
	if req.OwnerID != 0 {
		if err := s.checkQuota(r.Context(), req.OwnerID, quotaDatabases); err != nil {
			s.writeQuotaError(w, err)
			return
		}
	}
	if _, err := s.store.GetDatabaseByName(r.Context(), req.Name); err == nil {
		writeError(w, http.StatusConflict, "conflict", "database already exists in Base200")
		return
	}
	if req.Engine == "postgresql" || req.Engine == "mysql" {
		if !s.engineReady(r.Context(), req.Engine) {
			writeError(w, http.StatusConflict, "service_not_installed",
				"Сервис "+req.Engine+" не установлен — установите его в разделе «Сервисы»")
			return
		}
		if _, err := s.helper.Database("create_db", req.Engine, req.Name, "", "", ""); err != nil {
			writeError(w, http.StatusBadGateway, "helper_error", err.Error())
			return
		}
	}
	db, err := s.store.CreateDatabase(r.Context(), req.Name, req.Engine, req.OwnerID, req.RedisDB)
	if err != nil {
		if req.Engine == "postgresql" || req.Engine == "mysql" {
			_, _ = s.helper.Database("drop_db", req.Engine, req.Name, "", "", "")
		}
		s.writeStoreError(w, err, "database")
		return
	}
	s.audit(r, "database.create", "database:"+db.Name, map[string]any{"id": db.ID, "engine": db.Engine})
	writeJSON(w, http.StatusCreated, db)
}

func (s *Server) getDatabase(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid database id")
		return
	}
	db, err := s.store.GetDatabaseByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "database")
		return
	}
	if !s.canManageDatabase(r, db.OwnerID) {
		writeError(w, http.StatusNotFound, "not_found", "database not found")
		return
	}
	writeJSON(w, http.StatusOK, db)
}

type updateDatabaseRequest struct {
	Name *string `json:"name"`
}

func (s *Server) updateDatabase(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid database id")
		return
	}
	db, err := s.store.GetDatabaseByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "database")
		return
	}
	if !s.canManageDatabase(r, db.OwnerID) {
		writeError(w, http.StatusForbidden, "forbidden", "database belongs to another owner")
		return
	}
	var req updateDatabaseRequest
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	if req.Name != nil {
		name := strings.TrimSpace(*req.Name)
		if !dbNameRe.MatchString(name) {
			writeError(w, http.StatusBadRequest, "bad_request", "invalid database name")
			return
		}
		if name != db.Name {
			// Idempotent PATCH: re-submitting the same name is a no-op.
			if db.Engine == "mysql" {
				writeError(w, http.StatusBadRequest, "unsupported", "переименование MySQL-БД не поддерживается")
				return
			}
			if db.Engine == "postgresql" {
				if _, err := s.helper.Database("rename_db", "postgresql", name, "", "", db.Name); err != nil {
					writeError(w, http.StatusBadGateway, "helper_error", err.Error())
					return
				}
			}
			if err := s.store.RenameDatabase(r.Context(), id, name); err != nil {
				writeError(w, http.StatusInternalServerError, "internal", err.Error())
				return
			}
		}
	}
	s.audit(r, "database.update", "database:"+db.Name, req)
	updated, _ := s.store.GetDatabaseByID(r.Context(), id)
	writeJSON(w, http.StatusOK, updated)
}

func (s *Server) deleteDatabase(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid database id")
		return
	}
	db, err := s.store.GetDatabaseByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "database")
		return
	}
	if !s.canManageDatabase(r, db.OwnerID) {
		writeError(w, http.StatusForbidden, "forbidden", "database belongs to another owner")
		return
	}
	if db.Engine == "postgresql" || db.Engine == "mysql" {
		if _, err := s.helper.Database("drop_db", db.Engine, db.Name, "", "", ""); err != nil {
			writeError(w, http.StatusBadGateway, "helper_error", err.Error())
			return
		}
	}
	if err := s.store.DeleteDatabase(r.Context(), id); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "database.delete", "database:"+db.Name, nil)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) listDBUsers(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid database id")
		return
	}
	db, err := s.store.GetDatabaseByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "database")
		return
	}
	if !s.canManageDatabase(r, db.OwnerID) {
		writeError(w, http.StatusNotFound, "not_found", "database not found")
		return
	}
	list, err := s.store.ListDBUsers(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if list == nil {
		list = []store.DBUser{}
	}
	writeJSON(w, http.StatusOK, list)
}

// getDBUser returns one database user for the edit form. The response never
// contains the password: the stored value is encrypted and the plaintext is
// shown only once, at creation or reset.
func (s *Server) getDBUser(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid database id")
		return
	}
	db, err := s.store.GetDatabaseByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "database")
		return
	}
	if !s.canManageDatabase(r, db.OwnerID) {
		writeError(w, http.StatusNotFound, "not_found", "database not found")
		return
	}
	u, err := s.store.GetDBUser(r.Context(), id, r.PathValue("username"))
	if err != nil {
		s.writeStoreError(w, err, "database user")
		return
	}
	writeJSON(w, http.StatusOK, u)
}

type dbUserRequest struct {
	Username   string `json:"username"`
	Password   string `json:"password"`
	Privileges string `json:"privileges"`
}

// normalizePrivileges maps an optional access level to one of the three
// levels the helper understands. An empty value means "all rights" for
// backwards compatibility with existing records.
func normalizePrivileges(level string) (string, bool) {
	switch level {
	case "":
		return store.DBPrivAll, true
	case store.DBPrivRead, store.DBPrivReadWrite, store.DBPrivAll:
		return level, true
	}
	return "", false
}

// refreshDatabaseSites reapplies sites that use this database so their FPM
// pools pick up the current DB_USER/DB_PASS. Best effort: a failed reapply must
// not undo a successfully created database user.
func (s *Server) refreshDatabaseSites(ctx context.Context, dbID int64) {
	ids, err := s.store.SitesWithDatabase(ctx, dbID)
	if err != nil {
		return
	}
	for _, siteID := range ids {
		site, err := s.store.GetSiteByID(ctx, siteID)
		if err != nil {
			continue
		}
		if err := s.applySite(ctx, site); err != nil {
			s.log.Warn("reapply site after database user change", "site", siteID, "error", err)
		}
	}
}

func (s *Server) createDBUser(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid database id")
		return
	}
	db, err := s.store.GetDatabaseByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "database")
		return
	}
	if !s.canManageDatabase(r, db.OwnerID) {
		writeError(w, http.StatusForbidden, "forbidden", "database belongs to another owner")
		return
	}
	if db.Engine != "postgresql" && db.Engine != "mysql" {
		writeError(w, http.StatusBadRequest, "bad_request", "users are managed only for PostgreSQL and MySQL databases")
		return
	}
	var req dbUserRequest
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	if !dbNameRe.MatchString(req.Username) || len(req.Password) < 8 {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid username or password (min 8 chars)")
		return
	}
	// MySQL accounts and PostgreSQL roles are global to the server: a second
	// database user with the same name would reuse the existing account and
	// keep its old password, so the operator could not log in with the new one.
	if exists, err := s.store.DBUsernameExists(r.Context(), req.Username); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	} else if exists {
		writeError(w, http.StatusConflict, "conflict", "пользователь с таким именем уже существует у другой базы данных")
		return
	}
	privileges, ok := normalizePrivileges(req.Privileges)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "неизвестный уровень доступа")
		return
	}
	if s.secrets == nil {
		writeError(w, http.StatusInternalServerError, "internal", "credential store is unavailable")
		return
	}
	if _, err := s.helper.Database("create_user", db.Engine, "", req.Username, req.Password, ""); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	if _, err := s.helper.Database("set_privileges", db.Engine, "", req.Username, "", db.Name, privileges); err != nil {
		_, _ = s.helper.Database("drop_user", db.Engine, "", req.Username, "", db.Name)
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	enc, err := s.secrets.Encrypt(req.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	ownerID := db.OwnerID
	if p := principalFrom(r); p != nil && !isAdmin(r) {
		ownerID = p.UserID
	}
	u, err := s.store.CreateDBUser(r.Context(), id, ownerID, req.Username, enc, privileges)
	if err != nil {
		_, _ = s.helper.Database("drop_user", db.Engine, "", req.Username, "", db.Name)
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	u.Password = req.Password // returned once, never stored in plaintext
	s.audit(r, "database.user.create", "database:"+db.Name,
		map[string]any{"user": req.Username, "privileges": privileges})
	s.refreshDatabaseSites(r.Context(), id)
	writeJSON(w, http.StatusCreated, u)
}

func (s *Server) updateDBUser(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid database id")
		return
	}
	username := r.PathValue("username")
	db, err := s.store.GetDatabaseByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "database")
		return
	}
	if !s.canManageDatabase(r, db.OwnerID) {
		writeError(w, http.StatusForbidden, "forbidden", "database belongs to another owner")
		return
	}
	current, err := s.store.GetDBUser(r.Context(), id, username)
	if err != nil {
		s.writeStoreError(w, err, "database user")
		return
	}
	var req dbUserRequest
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	// Both fields are optional: an empty password means "keep the current
	// one", so the edit form can change only the access level.
	changed := map[string]any{"user": username}
	if req.Password != "" {
		if len(req.Password) < 8 {
			writeError(w, http.StatusBadRequest, "bad_request", "password must be at least 8 characters")
			return
		}
		if s.secrets == nil {
			writeError(w, http.StatusInternalServerError, "internal", "credential store is unavailable")
			return
		}
		if _, err := s.helper.Database("alter_password", db.Engine, "", username, req.Password, ""); err != nil {
			writeError(w, http.StatusBadGateway, "helper_error", err.Error())
			return
		}
		enc, err := s.secrets.Encrypt(req.Password)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "internal", err.Error())
			return
		}
		if err := s.store.UpdateDBUserPassword(r.Context(), id, username, enc); err != nil {
			s.writeStoreError(w, err, "database user")
			return
		}
		changed["password"] = "updated"
	}
	if req.Privileges != "" {
		privileges, ok := normalizePrivileges(req.Privileges)
		if !ok {
			writeError(w, http.StatusBadRequest, "bad_request", "неизвестный уровень доступа")
			return
		}
		if privileges != current.Privileges {
			if _, err := s.helper.Database("set_privileges", db.Engine, "", username, "", db.Name, privileges); err != nil {
				writeError(w, http.StatusBadGateway, "helper_error", err.Error())
				return
			}
			if err := s.store.UpdateDBUserPrivileges(r.Context(), id, username, privileges); err != nil {
				s.writeStoreError(w, err, "database user")
				return
			}
			changed["privileges"] = privileges
		}
	}
	u, _ := s.store.GetDBUser(r.Context(), id, username)
	if req.Password != "" {
		u.Password = req.Password // returned once
	}
	s.audit(r, "database.user.update", "database:"+db.Name, changed)
	s.refreshDatabaseSites(r.Context(), id)
	writeJSON(w, http.StatusOK, u)
}

func (s *Server) deleteDBUser(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid database id")
		return
	}
	username := r.PathValue("username")
	db, err := s.store.GetDatabaseByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "database")
		return
	}
	if !s.canManageDatabase(r, db.OwnerID) {
		writeError(w, http.StatusForbidden, "forbidden", "database belongs to another owner")
		return
	}
	// The PostgreSQL helper needs the database name to revoke schema and
	// table grants before dropping the role.
	if _, err := s.helper.Database("drop_user", db.Engine, "", username, "", db.Name); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	if err := s.store.DeleteDBUser(r.Context(), id, username); err != nil {
		s.writeStoreError(w, err, "database user")
		return
	}
	s.audit(r, "database.user.delete", "database:"+db.Name, map[string]any{"user": username})
	s.refreshDatabaseSites(r.Context(), id)
	w.WriteHeader(http.StatusNoContent)
}

func (s *Server) dumpDatabase(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid database id")
		return
	}
	db, err := s.store.GetDatabaseByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "database")
		return
	}
	if !s.canManageDatabase(r, db.OwnerID) {
		writeError(w, http.StatusForbidden, "forbidden", "database belongs to another owner")
		return
	}
	if db.Engine != "postgresql" && db.Engine != "mysql" {
		writeError(w, http.StatusBadRequest, "bad_request", "dumps are supported only for PostgreSQL and MySQL")
		return
	}
	path := fmt.Sprintf("/var/lib/base200/backups/db-%s-%d.sql", db.Name, time.Now().UnixNano())
	if _, err := s.helper.DatabaseDump(db.Name, db.Engine, path); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	s.audit(r, "database.dump", "database:"+db.Name, map[string]any{"path": path})
	writeJSON(w, http.StatusOK, map[string]string{"path": path})
}

func (s *Server) restoreDatabase(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid database id")
		return
	}
	db, err := s.store.GetDatabaseByID(r.Context(), id)
	if err != nil {
		s.writeStoreError(w, err, "database")
		return
	}
	if !s.canManageDatabase(r, db.OwnerID) {
		writeError(w, http.StatusForbidden, "forbidden", "database belongs to another owner")
		return
	}
	var req struct {
		Path string `json:"path"`
	}
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	if err := helper.ValidateDBDumpPath(req.Path); err != nil {
		writeError(w, http.StatusBadRequest, "bad_request", err.Error())
		return
	}
	if err := s.helper.DatabaseRestore(db.Name, db.Engine, req.Path); err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", err.Error())
		return
	}
	s.audit(r, "database.restore", "database:"+db.Name, map[string]any{"path": req.Path})
	writeJSON(w, http.StatusOK, map[string]string{"status": "restored"})
}

// listUserTokens and createUserToken expose the existing token store so the
// panel can manage bearer tokens and sessions without bypassing the API.
func (s *Server) listUserTokens(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid user id")
		return
	}
	p := principalFrom(r)
	if !isAdmin(r) && (p == nil || p.UserID != id) {
		writeError(w, http.StatusForbidden, "forbidden", "admin role required")
		return
	}
	list, err := s.store.ListTokens(r.Context(), id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if list == nil {
		list = []store.Token{}
	}
	writeJSON(w, http.StatusOK, list)
}

func (s *Server) createUserToken(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid user id")
		return
	}
	p := principalFrom(r)
	if !isAdmin(r) && (p == nil || p.UserID != id) {
		writeError(w, http.StatusForbidden, "forbidden", "admin role required")
		return
	}
	if _, err := s.store.GetUserByID(r.Context(), id); err != nil {
		s.writeStoreError(w, err, "user")
		return
	}
	var req struct {
		Name string `json:"name"`
		TTL  int    `json:"ttl_hours"`
	}
	if err := jsonDecode(w, r, &req); err != nil {
		return
	}
	if req.Name == "" {
		req.Name = "api"
	}
	ttl := req.TTL
	if ttl <= 0 {
		ttl = int(s.tokenTTL() / time.Hour)
	}
	plain, hash, err := auth.NewToken()
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	tok, err := s.store.CreateToken(r.Context(), id, req.Name, hash, time.Duration(ttl)*time.Hour)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	s.audit(r, "token.create", "token:"+strconv.FormatInt(tok.ID, 10), map[string]any{"user_id": id})
	writeJSON(w, http.StatusCreated, map[string]any{
		"token": tok, "plain": plain,
	})
}

func (s *Server) deleteUserToken(w http.ResponseWriter, r *http.Request) {
	id, ok := parseID(r)
	if !ok {
		writeError(w, http.StatusBadRequest, "bad_request", "invalid token id")
		return
	}
	var userID int64
	if p := principalFrom(r); p != nil && !isAdmin(r) {
		userID = p.UserID
	}
	if err := s.store.RevokeToken(r.Context(), id, userID); err != nil {
		s.writeStoreError(w, err, "token")
		return
	}
	s.audit(r, "token.revoke", "token:"+strconv.FormatInt(id, 10), nil)
	w.WriteHeader(http.StatusNoContent)
}
