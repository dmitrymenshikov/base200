package api

import (
	"bytes"
	"encoding/base64"
	"net/http"
	"path/filepath"
	"strings"
)

// fileRoot is one directory the caller is allowed to browse. The label is
// shown in the Web UI as a quick jump link.
type fileRoot struct {
	Path  string `json:"path"`
	Label string `json:"label"`
}

// fileRoots returns only the homes and sites the current principal owns.
// Administrators see all of them; the root directory itself is browsable
// only by an administrator.
func (s *Server) fileRoots(r *http.Request) ([]fileRoot, error) {
	p := principalFrom(r)
	if p == nil {
		return nil, errFileAuth
	}
	roots := []fileRoot{}
	if isAdmin(r) {
		roots = append(roots, fileRoot{Path: "/var/www/users", Label: "Все пользователи"})
	}
	sites, err := s.store.ListSites(r.Context())
	if err != nil {
		return nil, err
	}
	for _, site := range sites {
		if !isAdmin(r) {
			owners, err := s.store.SiteOwnerIDs(r.Context(), site.ID)
			if err != nil {
				return nil, err
			}
			allowed := false
			for _, id := range owners {
				if id == p.UserID {
					allowed = true
					break
				}
			}
			if !allowed {
				continue
			}
		}
		roots = append(roots, fileRoot{Path: filepath.Clean(site.Root), Label: site.Domain})
	}
	if !isAdmin(r) {
		if sys, err := s.store.GetSystemUser(r.Context(), p.UserID); err == nil && sys.Home != "" {
			roots = append([]fileRoot{{Path: filepath.Clean(sys.Home), Label: "Мой каталог"}}, roots...)
		}
	}
	return roots, nil
}

type fileError string

func (e fileError) Error() string { return string(e) }

const (
	errFileAuth   = fileError("Нужно войти в панель")
	errFileScope  = fileError("Каталог не доступен этому пользователю")
	errFilePath   = fileError("Неправильный путь к файлу")
	errFileAbsent = fileError("Файл или каталог не найден")
)

// resolveFilePath validates the requested path against the caller's roots.
// Symlinks are resolved on both sides so a link cannot escape the home dir.
func (s *Server) resolveFilePath(r *http.Request, requested string) (string, []fileRoot, error) {
	roots, err := s.fileRoots(r)
	if err != nil {
		return "", nil, err
	}
	if requested == "" {
		if len(roots) == 0 {
			return "", roots, errFileScope
		}
		requested = roots[0].Path
	}
	if strings.Contains(requested, "..") || !filepath.IsAbs(requested) {
		return "", roots, errFilePath
	}
	clean := filepath.Clean(requested)
	real, err := filepath.EvalSymlinks(clean)
	if err != nil {
		return "", roots, errFileAbsent
	}
	for _, root := range roots {
		realRoot, err := filepath.EvalSymlinks(root.Path)
		if err != nil {
			continue
		}
		if real == realRoot || strings.HasPrefix(real, realRoot+string(filepath.Separator)) {
			// Pass the resolved path to the helper so its O_NOFOLLOW/openat
			// traversal matches the path we just checked against the roots.
			return real, roots, nil
		}
	}
	return "", roots, errFileScope
}

func writeFileError(w http.ResponseWriter, err error) {
	switch err {
	case errFileAuth:
		writeError(w, http.StatusUnauthorized, "unauthorized", "authentication required")
	case errFilePath:
		writeError(w, http.StatusBadRequest, "bad_request", "Неправильный путь к файлу. Используйте путь внутри своего каталога")
	case errFileAbsent:
		writeError(w, http.StatusNotFound, "not_found", "Файл или каталог не найден")
	default:
		writeError(w, http.StatusForbidden, "forbidden", "Каталог не доступен этому пользователю")
	}
}

func (s *Server) listFiles(w http.ResponseWriter, r *http.Request) {
	path, roots, err := s.resolveFilePath(r, r.URL.Query().Get("path"))
	if err != nil {
		writeFileError(w, err)
		return
	}
	entries, err := s.helper.ListDir(path)
	if err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", "Не удалось прочитать каталог: "+err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path": path, "entries": entries, "roots": roots,
	})
}

func (s *Server) readFile(w http.ResponseWriter, r *http.Request) {
	path, _, err := s.resolveFilePath(r, r.URL.Query().Get("path"))
	if err != nil {
		writeFileError(w, err)
		return
	}
	exists, data, err := s.helper.ReadFile(path)
	if err != nil {
		writeError(w, http.StatusBadGateway, "helper_error", "Не удалось прочитать файл: "+err.Error())
		return
	}
	if !exists {
		writeError(w, http.StatusNotFound, "not_found", "Файл не найден")
		return
	}
	if bytes.IndexByte(data, 0) >= 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"path": path, "binary": true,
			"content_b64": base64.StdEncoding.EncodeToString(data), "size": len(data),
		})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"path": path, "binary": false, "content": string(data), "size": len(data),
	})
}
