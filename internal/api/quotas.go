package api

import (
	"context"
	"fmt"
	"net/http"

	"github.com/dmitrymenshikov/base200/internal/store"
)

// Quota kinds back the per-user creation limits.
type quotaKind int

const (
	quotaSites quotaKind = iota
	quotaDatabases
	quotaSFTP
)

func (k quotaKind) String() string {
	switch k {
	case quotaSites:
		return "sites"
	case quotaDatabases:
		return "databases"
	default:
		return "sftp"
	}
}

// ErrQuotaExceeded is wrapped by checkQuota so handlers can answer 409 with the
// operator's language instead of a bare number.
type ErrQuotaExceeded struct {
	Kind  quotaKind
	Limit int64
	Used  int64
}

func (e ErrQuotaExceeded) Error() string {
	return fmt.Sprintf("%s limit reached (%d of %d)", e.Kind, e.Used, e.Limit)
}

// checkQuota reports whether the user may create one more object of the kind.
// A limit of -1 means "no limit".
func (s *Server) checkQuota(ctx context.Context, userID int64, kind quotaKind) error {
	user, err := s.store.GetUserByID(ctx, userID)
	if err != nil {
		return err
	}
	var limit, used int64
	switch kind {
	case quotaSites:
		limit = user.LimitSites
		used, err = s.store.CountSiteOwnership(ctx, userID)
	case quotaDatabases:
		limit = user.LimitDatabases
		used, err = s.store.CountDatabases(ctx, userID)
	case quotaSFTP:
		limit = user.LimitSFTP
		used, err = s.store.CountSFTPAccounts(ctx, userID)
	}
	if err != nil {
		return err
	}
	if limit >= 0 && used >= limit {
		return ErrQuotaExceeded{Kind: kind, Limit: limit, Used: used}
	}

	return nil
}

// writeQuotaError renders a quota failure: exceeded limits are a conflict the
// client can resolve by deleting something, everything else is internal.
func (s *Server) writeQuotaError(w http.ResponseWriter, err error) {
	if q, ok := err.(ErrQuotaExceeded); ok {
		label := map[quotaKind]string{
			quotaSites:     "сайтов",
			quotaDatabases: "баз данных",
			quotaSFTP:      "SFTP-доступов",
		}[q.Kind]
		writeError(w, http.StatusConflict, "limit_reached",
			fmt.Sprintf("достигнут лимит %s: %d из %d — удалите лишнее или попросите администратора поднять лимит", label, q.Used, q.Limit))
		return
	}
	if isNotFound(err) {
		writeError(w, http.StatusNotFound, "not_found", "user not found")
		return
	}
	writeError(w, http.StatusInternalServerError, "internal", err.Error())
}

// getMyQuotas reports the caller's own hosting permission and current usage, so
// the panel can offer "create site" without admin rights.
func (s *Server) getMyQuotas(w http.ResponseWriter, r *http.Request) {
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
	usage := map[string]int64{}
	if usage["sites"], err = s.store.CountSiteOwnership(r.Context(), p.UserID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if usage["databases"], err = s.store.CountDatabases(r.Context(), p.UserID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	if usage["sftp"], err = s.store.CountSFTPAccounts(r.Context(), p.UserID); err != nil {
		writeError(w, http.StatusInternalServerError, "internal", err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"can_create_sites": user.CanCreateSites || user.Role == "admin",
		"limits": map[string]int64{
			"sites":     user.LimitSites,
			"databases": user.LimitDatabases,
			"sftp":      user.LimitSFTP,
		},
		"usage": usage,
	})
}

// quotaFromPointers applies optional patch fields on top of a base quota and
// validates them: -1 = unlimited, 0 = may not create, otherwise the cap.
func quotaFromPointers(base store.UserQuota, canCreate *bool, sites, databases, sftp *int64) (store.UserQuota, error) {
	if canCreate != nil {
		base.CanCreateSites = *canCreate
	}
	for _, item := range []struct {
		label string
		ptr   *int64
		dst   *int64
	}{
		{"limit_sites", sites, &base.Sites},
		{"limit_databases", databases, &base.Databases},
		{"limit_sftp", sftp, &base.SFTP},
	} {
		if item.ptr == nil {
			continue
		}
		if *item.ptr < -1 || *item.ptr > 10000 {
			return base, fmt.Errorf("%s must be -1 (unlimited), 0 or a positive number", item.label)
		}
		*item.dst = *item.ptr
	}

	return base, nil
}
