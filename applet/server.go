package applet

import (
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"net/http"
	"path/filepath"
	"strings"
	"time"
)

//go:embed web/index.html web/app.js web/style.css
var webFS embed.FS

var webTypes = map[string]string{
	"index.html": "text/html; charset=utf-8",
	"app.js":     "application/javascript; charset=utf-8",
	"style.css":  "text/css; charset=utf-8",
}

// Handler builds the HTTP mux. Paths work both when the host reverse-proxies
// /api/v1/rpkg-ui/zerotier/... (prefix stripped) and if the full prefix is
// forwarded verbatim.
func (a *App) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("/api/health", a.handleHealth)
	mux.HandleFunc("/api/status", a.handleStatus)
	mux.HandleFunc("/api/settings", a.handleSettings)
	mux.HandleFunc("/api/planet", a.handlePlanet)
	mux.HandleFunc("/api/peers", a.handlePeers)
	mux.HandleFunc("/", a.handleStatic)

	const prefix = "/api/v1/rpkg-ui/zerotier"
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, prefix) {
			clone := r.Clone(r.Context())
			clone.URL.Path = strings.TrimPrefix(r.URL.Path, prefix)
			if clone.URL.Path == "" {
				clone.URL.Path = "/"
			}
			mux.ServeHTTP(w, clone)
			return
		}
		mux.ServeHTTP(w, r)
	})
}

func (a *App) handleHealth(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
}

func (a *App) handleStatus(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	writeJSON(w, http.StatusOK, a.Snapshot())
}

func (a *App) handleSettings(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	var in Settings
	dec := json.NewDecoder(r.Body)
	dec.DisallowUnknownFields()
	if err := dec.Decode(&in); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "配置格式无效: " + err.Error()})
		return
	}
	clean, err := a.UpdateSettings(in)
	if err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "settings": clean})
}

// handlePlanet manages the private root server ("planet") file:
//
//	GET    /api/planet  -> current PlanetStatus (same object as in /api/status)
//	POST   /api/planet  -> body is the raw planet file; validated, stored and
//	                       synced to ZeroTier's home dir, then the kernel restarts
//	DELETE /api/planet  -> remove the private planet and restore official Earth
func (a *App) handlePlanet(w http.ResponseWriter, r *http.Request) {
	home := filepath.Join(a.opt.DataDir, "zerotier-one")
	switch r.Method {
	case http.MethodGet:
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "planet": a.Snapshot().Planet})
	case http.MethodPost:
		r.Body = http.MaxBytesReader(w, r.Body, planetMaxSize)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			var mbe *http.MaxBytesError
			if errors.As(err, &mbe) {
				writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"ok": false, "error": "planet 文件过大（上限 64 KiB）"})
				return
			}
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "读取上传内容失败: " + err.Error()})
			return
		}
		info, err := SavePlanet(a.opt.DataDir, body)
		if err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "planet": info})
	case http.MethodDelete:
		removed, err := RemovePlanet(a.opt.DataDir, home)
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "删除 planet 失败: " + err.Error()})
			return
		}
		if removed {
			a.requestRestart()
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "removed": removed})
	default:
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
	}
}

// handlePeers returns the kernel's current peer table, queried fresh on every
// request so the UI's refresh button always shows live node state.
//
//	GET /api/peers -> {ok, peers: [...], updated_at}
func (a *App) handlePeers(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSON(w, http.StatusMethodNotAllowed, map[string]any{"ok": false, "error": "method not allowed"})
		return
	}
	peers, err := a.Peers(r.Context())
	if err != nil {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	views := BuildZTPeerViews(peers, time.Now().UnixMilli())
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "peers": views, "updated_at": nowRFC3339()})
}

func (a *App) handleStatic(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		http.NotFound(w, r)
		return
	}
	name := strings.TrimPrefix(r.URL.Path, "/")
	if name == "" {
		name = "index.html"
	}
	ct, ok := webTypes[name]
	if !ok {
		http.NotFound(w, r)
		return
	}
	data, err := fs.ReadFile(webFS, "web/"+name)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", ct)
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = w.Write(data)
	}
}

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}
