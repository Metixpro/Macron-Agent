package desk

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log"
	"mime"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"runtime/debug"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Metixpro/macron-agent/pkg/tui"
)

//go:embed web
var webFiles embed.FS

const cookieName = "macron_desk"

type Server struct {
	host   Host
	token  string
	hub    *hub
	Notify func(title, body string)

	mu       sync.Mutex
	projects map[string]*project
	mode     string
	addr     string
	remotes  *remotes
	upd      updateState
	extOnce  sync.Once
	ext      *extensionBridge
	mpOAuth  *marketplaceOAuthStore
	mpIcons  *marketplaceIconCache
}

func New(host Host) *Server {
	b := make([]byte, 24)
	_, _ = rand.Read(b)
	s := &Server{
		host:     host,
		token:    hex.EncodeToString(b),
		hub:      newHub(),
		projects: map[string]*project{},
		mode:     "build",
		mpOAuth:  newMarketplaceOAuthStore(),
		mpIcons:  newMarketplaceIconCache(host.DataDir()),
	}
	s.remotes = &remotes{srv: s}
	s.remotes.load()
	paths := host.Projects()
	if d := host.DefaultProject(); d != "" {
		paths = append([]string{d}, paths...)
	}
	for _, path := range paths {
		migrateProjectLog(host.DataDir(), path)
		s.addProject(path)
	}
	return s
}

func (s *Server) Token() string { return s.token }

func (s *Server) notify(title, body string) {
	if s.Notify != nil {
		s.Notify(title, body)
	}
}

func (s *Server) addProject(path string) *project {
	path = filepath.Clean(path)
	id := projectID(path)
	s.mu.Lock()
	defer s.mu.Unlock()
	if p, ok := s.projects[id]; ok {
		return p
	}
	p := &project{srv: s, id: id, path: path, mode: s.mode}
	s.projects[id] = p
	return p
}

func (s *Server) saveProjects() {
	s.mu.Lock()
	var paths []string
	def := filepath.Clean(s.host.DefaultProject())
	for _, p := range s.projects {
		if p.path != def {
			paths = append(paths, p.path)
		}
	}
	s.mu.Unlock()
	sort.Strings(paths)
	_ = s.host.SaveProjects(paths)
}

func (s *Server) project(id string) *project {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.projects[id]
}

func (s *Server) Listen(addr string) (net.Listener, string, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		return nil, "", err
	}
	s.addr = ln.Addr().String()
	return ln, "http://" + s.addr + "/?t=" + s.token, nil
}

func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	static, _ := fs.Sub(webFiles, "web")
	files := http.FileServer(http.FS(static))
	mux.HandleFunc("GET /{$}", s.index)
	mux.Handle("GET /assets/", http.StripPrefix("/assets/", files))
	mux.HandleFunc("GET /code.css", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/css; charset=utf-8")
		_, _ = w.Write(chromaCSS())
	})
	mux.HandleFunc("GET /api/state", s.state)
	mux.HandleFunc("GET /api/events", s.events)
	mux.HandleFunc("POST /api/projects", s.addProjectAPI)
	mux.HandleFunc("DELETE /api/projects/{id}", s.removeProject)
	mux.HandleFunc("GET /api/projects/{id}", s.projectAPI)
	mux.HandleFunc("POST /api/projects/{id}/send", s.sendAPI)
	mux.HandleFunc("POST /api/projects/{id}/stop", s.stopAPI)
	mux.HandleFunc("POST /api/projects/{id}/new", s.newAPI)
	mux.HandleFunc("POST /api/projects/{id}/compact", s.compactAPI)
	mux.HandleFunc("POST /api/projects/{id}/answer", s.answerAPI)
	mux.HandleFunc("POST /api/projects/{id}/upload", s.uploadAPI)
	mux.HandleFunc("GET /api/projects/{id}/files", s.projectFilesAPI)
	mux.HandleFunc("GET /api/projects/{id}/changes", s.changesAPI)
	mux.HandleFunc("GET /api/projects/{id}/diff", s.diffAPI)
	mux.HandleFunc("POST /api/projects/{id}/revert", s.revertAPI)
	mux.HandleFunc("GET /api/projects/{id}/threads", s.threadsAPI)
	mux.HandleFunc("POST /api/projects/{id}/threads/{tid}/switch", s.switchThreadAPI)
	mux.HandleFunc("DELETE /api/projects/{id}/threads/{tid}", s.deleteThreadAPI)
	mux.HandleFunc("GET /api/projects/{id}/file", s.fileAPI)
	mux.HandleFunc("GET /api/projects/{id}/browser", s.browserStateAPI)
	mux.HandleFunc("GET /api/projects/{id}/browser/screenshot", s.browserScreenshotAPI)
	mux.HandleFunc("GET /api/projects/{id}/browser/stream", s.browserStreamAPI)
	mux.HandleFunc("POST /api/projects/{id}/browser/action", s.browserActionAPI)
	mux.HandleFunc("POST /api/projects/{id}/browser/input", s.browserInputAPI)
	mux.HandleFunc("POST /api/projects/{id}/browser/takeover", s.browserTakeoverAPI)
	mux.HandleFunc("POST /api/projects/{id}/browser/dialog", s.browserDialogAPI)
	mux.HandleFunc("POST /api/projects/{id}/browser/context-menu", s.browserContextMenuAPI)
	mux.HandleFunc("POST /api/projects/{id}/browser/resize", s.browserResizeAPI)
	mux.HandleFunc("POST /api/projects/{id}/browser/profile", s.setProjectBrowserProfileAPI)
	mux.HandleFunc("GET /api/browser/profiles", s.browserProfilesAPI)
	mux.HandleFunc("POST /api/browser/profiles", s.saveBrowserProfileAPI)
	mux.HandleFunc("PUT /api/browser/profiles/{id}", s.saveBrowserProfileAPI)
	mux.HandleFunc("DELETE /api/browser/profiles/{id}", s.deleteBrowserProfileAPI)
	mux.HandleFunc("GET /api/browser/extension", s.extensionStatusAPI)
	mux.HandleFunc("POST /api/browser/extension/rotate", s.extensionRotateTokenAPI)
	mux.HandleFunc("POST /api/browser/extension/open", s.extensionOpenFolderAPI)
	mux.HandleFunc("POST /api/browser/extension/command", s.extensionCommandAPI)
	mux.HandleFunc("POST /api/open-external", s.openExternalAPI)
	mux.HandleFunc("POST /api/projects/{id}/reveal", s.revealAPI)
	mux.HandleFunc("POST /api/projects/{id}/shell", s.shellAPI)
	mux.HandleFunc("GET /api/projects/{id}/status", s.projectStatusAPI)
	mux.HandleFunc("GET /api/models", s.modelsAPI)
	mux.HandleFunc("POST /api/model", s.setModelAPI)
	mux.HandleFunc("GET /api/providers", s.providersDetailAPI)
	mux.HandleFunc("POST /api/providers", s.addProviderAPI)
	mux.HandleFunc("PUT /api/providers/{id}", s.updateProviderAPI)
	mux.HandleFunc("DELETE /api/providers/{id}", s.deleteProviderAPI)
	mux.HandleFunc("POST /api/providers/{id}/test", s.testProviderAPI)
	mux.HandleFunc("GET /api/providers/{id}/models", s.providerModelsAPI)
	mux.HandleFunc("POST /api/provider", s.setProviderAPI)
	mux.HandleFunc("POST /api/providers/connect", s.connectModelAPI)
	mux.HandleFunc("POST /api/providers/models", s.listModelsAPI)
	mux.HandleFunc("GET /api/providers/local", s.localProvidersAPI)
	mux.HandleFunc("GET /api/diagnostics", s.diagnosticsAPI)
	mux.HandleFunc("GET /api/themes", s.themesAPI)
	mux.HandleFunc("POST /api/failover", s.failoverAPI)
	mux.HandleFunc("GET /api/routing", s.routingGetAPI)
	mux.HandleFunc("POST /api/routing", s.routingSaveAPI)
	mux.HandleFunc("POST /api/routing/test", s.routingTestAPI)
	mux.HandleFunc("GET /api/moa", s.moaGetAPI)
	mux.HandleFunc("POST /api/moa/presets", s.moaSavePresetAPI)
	mux.HandleFunc("DELETE /api/moa/presets/{name}", s.moaDeletePresetAPI)
	mux.HandleFunc("POST /api/moa/config", s.moaConfigAPI)
	mux.HandleFunc("GET /api/search", s.searchSessionsAPI)
	mux.HandleFunc("GET /api/soul", s.soulGetAPI)
	mux.HandleFunc("POST /api/soul", s.soulSaveAPI)
	mux.HandleFunc("GET /api/plugins", s.pluginsAPI)
	mux.HandleFunc("POST /api/plugins", s.addPluginAPI)
	mux.HandleFunc("POST /api/plugins/{key}/enable", s.enablePluginAPI)
	mux.HandleFunc("DELETE /api/plugins/{key}", s.removePluginAPI)
	mux.HandleFunc("GET /api/tuning", s.tuningAPI)
	mux.HandleFunc("POST /api/tuning", s.setTuningAPI)
	mux.HandleFunc("POST /api/mode", s.modeAPI)
	mux.HandleFunc("POST /api/approvals", s.approvalsAPI)
	mux.HandleFunc("POST /api/execution", s.executionAPI)
	mux.HandleFunc("POST /api/yolo", s.yoloAPI)
	mux.HandleFunc("GET /api/memories", s.memoriesAPI)
	mux.HandleFunc("POST /api/memories", s.addMemoryAPI)
	mux.HandleFunc("DELETE /api/memories/{id}", s.deleteMemoryAPI)
	mux.HandleFunc("GET /api/skills", s.skillsAPI)
	mux.HandleFunc("POST /api/skills/{name}/enable", s.enableSkillAPI)
	mux.HandleFunc("DELETE /api/skills/{name}", s.deleteSkillAPI)
	mux.HandleFunc("GET /api/marketplace/catalog", s.marketplaceCatalogAPI)
	mux.HandleFunc("GET /api/marketplace/icon/{slug}", s.marketplaceIconAPI)
	mux.HandleFunc("GET /api/marketplace/state", s.marketplaceStateAPI)
	mux.HandleFunc("POST /api/marketplace/apps/{id}/connect", s.marketplaceConnectAppAPI)
	mux.HandleFunc("POST /api/marketplace/apps/{id}/test", s.marketplaceTestAppAPI)
	mux.HandleFunc("POST /api/marketplace/apps/{id}/enable", s.marketplaceEnableAppAPI)
	mux.HandleFunc("POST /api/marketplace/apps/{id}/disconnect", s.marketplaceDisconnectAppAPI)
	mux.HandleFunc("POST /api/marketplace/apps/telegram/remote-deploy", s.marketplaceTelegramDeployAPI)
	mux.HandleFunc("POST /api/marketplace/apps/telegram/remote-action", s.marketplaceTelegramActionAPI)
	mux.HandleFunc("POST /api/marketplace/apps/{id}/oauth/start", s.marketplaceOAuthStartAPI)
	mux.HandleFunc("GET /api/marketplace/apps/{id}/oauth/status", s.marketplaceOAuthStatusAPI)
	mux.HandleFunc("POST /api/marketplace/oauth/complete", s.marketplaceOAuthCompleteAPI)
	mux.HandleFunc("GET /api/marketplace/apps/github/auth-info", s.marketplaceGitHubAuthInfoAPI)
	mux.HandleFunc("POST /api/marketplace/apps/github/device/start", s.marketplaceGitHubDeviceStartAPI)
	mux.HandleFunc("POST /api/marketplace/apps/github/gh-import", s.marketplaceGitHubImportCLIAPI)
	mux.HandleFunc("POST /api/marketplace/skills/install", s.marketplaceInstallSkillAPI)
	mux.HandleFunc("GET /api/update", s.updateStatusAPI)
	mux.HandleFunc("POST /api/update/install", s.updateInstallAPI)
	mux.HandleFunc("GET /api/fs", s.fsAPI)
	mux.HandleFunc("GET /api/servers", s.serversAPI)
	mux.HandleFunc("POST /api/servers", s.addServerAPI)
	mux.HandleFunc("DELETE /api/servers/{id}", s.removeServerAPI)
	mux.HandleFunc("POST /api/servers/{id}/connect", s.connectServerAPI)
	mux.HandleFunc("POST /api/servers/{id}/install", s.installServerAPI)
	mux.HandleFunc("POST /api/servers/{id}/disconnect", s.disconnectServerAPI)
	mux.HandleFunc("/remote/{id}/api/{rest...}", s.remoteProxy)
	return s.guard(mux)
}

func (s *Server) guard(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		host := r.Host
		if h, _, err := net.SplitHostPort(host); err == nil {
			host = h
		}
		if host != "127.0.0.1" && host != "localhost" && host != "::1" {
			http.Error(w, "forbidden host", http.StatusForbidden)
			return
		}
		if r.URL.Path == "/api/browser/extension/ws" {
			s.extensionWSAPI(w, r)
			return
		}
		if r.Method == http.MethodGet && r.URL.Path == "/api/marketplace/oauth/callback" {
			s.marketplaceOAuthCallbackAPI(w, r)
			return
		}
		if sfs := strings.ToLower(strings.TrimSpace(r.Header.Get("Sec-Fetch-Site"))); sfs != "" && sfs != "same-origin" && sfs != "none" {
			http.Error(w, "forbidden cross-site request", http.StatusForbidden)
			return
		}
		if orig := strings.TrimSpace(r.Header.Get("Origin")); orig != "" {
			ou, oerr := url.Parse(orig)
			scheme := "http"
			if r.TLS != nil {
				scheme = "https"
			}
			if oerr != nil || ou.Scheme != scheme || ou.User != nil || ou.Path != "" || ou.RawQuery != "" || ou.ForceQuery || ou.Fragment != "" || !strings.EqualFold(ou.Host, r.Host) {
				http.Error(w, "forbidden origin", http.StatusForbidden)
				return
			}
		}
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Referrer-Policy", "no-referrer")
		w.Header().Set("Content-Security-Policy", "default-src 'self'; img-src 'self' data:; style-src 'self' 'unsafe-inline'; script-src 'self'; connect-src 'self'; frame-ancestors 'none'")
		if r.URL.Path == "/" && r.URL.Query().Get("t") != "" {
			if subtle.ConstantTimeCompare([]byte(r.URL.Query().Get("t")), []byte(s.token)) == 1 {
				http.SetCookie(w, &http.Cookie{Name: cookieName, Value: s.token, Path: "/", HttpOnly: true, SameSite: http.SameSiteStrictMode})
				http.Redirect(w, r, "/", http.StatusFound)
				return
			}
		}
		if !s.authorized(r) {
			http.Error(w, "open Macron from its own window or link", http.StatusUnauthorized)
			return
		}
		if r.Method != http.MethodGet && r.Header.Get("X-Macron") != "1" {
			http.Error(w, "missing request header", http.StatusForbidden)
			return
		}
		rec := &recorder{ResponseWriter: w}
		defer func() {
			v := recover()
			if v == nil {
				return
			}
			if v == http.ErrAbortHandler {
				if r.Context().Err() == nil {
					log.Printf("desktop: %s %s: the reply was cut off", r.Method, r.URL.Path)
				}
				panic(v)
			}
			log.Printf("desktop: %s %s failed: %v\n%s", r.Method, r.URL.Path, v, debug.Stack())
			if !rec.wrote {
				writeErr(w, http.StatusInternalServerError, fmt.Errorf("the engine hit an internal error: %v", v))
			}
		}()
		next.ServeHTTP(rec, r)
	})
}

func (s *Server) authorized(r *http.Request) bool {
	if c, err := r.Cookie(cookieName); err == nil && subtle.ConstantTimeCompare([]byte(c.Value), []byte(s.token)) == 1 {
		return true
	}
	auth := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	return auth != "" && subtle.ConstantTimeCompare([]byte(auth), []byte(s.token)) == 1
}

func (s *Server) index(w http.ResponseWriter, r *http.Request) {
	data, err := webFiles.ReadFile("web/index.html")
	if err != nil {
		http.Error(w, "missing page", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write(data)
}

func writeJSON(w http.ResponseWriter, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	_ = json.NewEncoder(w).Encode(v)
}

func writeErr(w http.ResponseWriter, code int, err error) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	title, hint := explain(err)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": title, "hint": hint, "detail": err.Error()})
}

func readJSON(r *http.Request, v any) error {
	return readJSONLimit(r, v, 1<<20)
}

func readJSONLimit(r *http.Request, v any, limit int64) error {
	return json.NewDecoder(http.MaxBytesReader(nil, r.Body, limit)).Decode(v)
}

var deskHints = map[string]string{
	"Connect one with /connect model":                                  "Connect one in Settings, or press Ctrl+K and choose Connect a model",
	"Check the key with /connect model, or switch with /provider":      "Check the API key: Settings, then Connect a model",
	"Wait a moment and try again, or switch with /provider":            "Wait a moment and try again, or switch provider in Settings",
	"Free room with /compact, or start fresh with /new":                "Free room with /compact, or start a new conversation",
	"Pick another one with /model":                                     "Pick another one from the model menu under the message box",
	"Try again in a moment, or switch with /model or /provider":        "Try again in a moment, or pick another model",
	"Check the network, or the provider's address with /connect model": "Check the network, or the provider's address: Settings, then Connect a model",
}

func explain(err error) (string, string) {
	title, hint := tui.ExplainError(err)
	if h, ok := deskHints[hint]; ok {
		hint = h
	}
	return title, hint
}

func (s *Server) pluginsAPI(w http.ResponseWriter, r *http.Request) {
	list := s.host.Plugins()
	if list == nil {
		list = []Plugin{}
	}
	writeJSON(w, map[string]any{"plugins": list})
}

func (s *Server) addPluginAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name   string            `json:"name"`
		Target string            `json:"target"`
		Args   []string          `json:"args"`
		Env    map[string]string `json:"env"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(in.Name) == "" || strings.TrimSpace(in.Target) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("a name and a command or address are needed"))
		return
	}
	p, err := s.host.AddMCP(in.Name, strings.TrimSpace(in.Target), in.Args, in.Env)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if s.hub != nil {
		s.hub.publish(map[string]any{"type": "plugins"})
	}
	writeJSON(w, p)
}

func (s *Server) enablePluginAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		On bool `json:"on"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	p, err := s.host.SetPluginEnabled(r.PathValue("key"), in.On)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if s.hub != nil {
		s.hub.publish(map[string]any{"type": "plugins"})
	}
	writeJSON(w, p)
}

func (s *Server) removePluginAPI(w http.ResponseWriter, r *http.Request) {
	if err := s.host.RemovePlugin(r.PathValue("key")); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if s.hub != nil {
		s.hub.publish(map[string]any{"type": "plugins"})
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) tuningAPI(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, s.host.Tuning())
}

func (s *Server) setTuningAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Field string          `json:"field"`
		Value json.RawMessage `json:"value"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var err error
	switch in.Field {
	case "effort":
		var v string
		if err = json.Unmarshal(in.Value, &v); err == nil {
			if v == "auto" {
				v = ""
			}
			err = s.host.SetEffort(v)
		}
	case "window":
		var v int
		if err = json.Unmarshal(in.Value, &v); err == nil {
			err = s.host.SetContextWindow(v)
		}
	case "temperature":
		var v *float64
		if err = json.Unmarshal(in.Value, &v); err == nil {
			err = s.host.SetTemperature(v)
		}
	default:
		err = errors.New("unknown setting")
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.hub.publish(map[string]any{"type": "info"})
	writeJSON(w, s.host.Tuning())
}

type modelRequest struct {
	Name  string `json:"name"`
	URL   string `json:"url"`
	Key   string `json:"key"`
	Model string `json:"model"`
}

func (s *Server) connectModelAPI(w http.ResponseWriter, r *http.Request) {
	var in modelRequest
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	in.URL, in.Model, in.Name = strings.TrimSpace(in.URL), strings.TrimSpace(in.Model), strings.TrimSpace(in.Name)
	if in.URL == "" || in.Model == "" {
		writeErr(w, http.StatusBadRequest, errors.New("the provider's address and a model are needed"))
		return
	}
	if in.Name == "" {
		in.Name = "default"
	}
	ctx, cancel := context.WithTimeout(r.Context(), 90*time.Second)
	defer cancel()
	if err := s.host.ConnectModel(ctx, in.Name, in.URL, strings.TrimSpace(in.Key), in.Model); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.hub.publish(map[string]any{"type": "info"})
	writeJSON(w, s.info())
}

func (s *Server) listModelsAPI(w http.ResponseWriter, r *http.Request) {
	var in modelRequest
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	list, err := s.host.ListModels(ctx, strings.TrimSpace(in.URL), strings.TrimSpace(in.Key))
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, map[string]any{"models": list})
}

func (s *Server) info() map[string]any {
	i := s.host.Info()
	if i.Platform == "" {
		i.Platform = runtime.GOOS
	}
	s.mu.Lock()
	mode := s.mode
	s.mu.Unlock()
	return map[string]any{"info": i, "mode": mode}
}

func (s *Server) summaries() []Summary {
	s.mu.Lock()
	list := make([]*project, 0, len(s.projects))
	for _, p := range s.projects {
		list = append(list, p)
	}
	def := filepath.Clean(s.host.DefaultProject())
	s.mu.Unlock()
	out := make([]Summary, 0, len(list))
	for _, p := range list {
		out = append(out, p.summary())
	}
	sort.SliceStable(out, func(i, j int) bool {
		if (out[i].Path == def) != (out[j].Path == def) {
			return out[i].Path == def
		}
		return out[i].Updated > out[j].Updated
	})
	return out
}

func (s *Server) state(w http.ResponseWriter, r *http.Request) {
	st := s.info()
	st["projects"] = s.summaries()
	st["default"] = projectID(filepath.Clean(s.host.DefaultProject()))
	st["home"], _ = os.UserHomeDir()
	writeJSON(w, st)
}

func (s *Server) addProjectAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Path string `json:"path"`
	}
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Path) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("a folder path is needed"))
		return
	}
	path, err := filepath.Abs(strings.TrimSpace(in.Path))
	if err == nil {
		var fi os.FileInfo
		if fi, err = os.Stat(path); err == nil && !fi.IsDir() {
			err = errors.New("that is a file, not a folder")
		}
	}
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	p := s.addProject(path)
	s.saveProjects()
	s.hub.publish(map[string]any{"type": "projects"})
	writeJSON(w, p.summary())
}

func (s *Server) removeProject(w http.ResponseWriter, r *http.Request) {
	p := s.project(r.PathValue("id"))
	if p == nil || filepath.Clean(p.path) == filepath.Clean(s.host.DefaultProject()) {
		writeErr(w, http.StatusBadRequest, errors.New("this conversation cannot be removed"))
		return
	}
	p.stop()
	s.mu.Lock()
	delete(s.projects, p.id)
	s.mu.Unlock()
	s.saveProjects()
	s.hub.publish(map[string]any{"type": "projects"})
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) withProject(w http.ResponseWriter, r *http.Request) *project {
	p := s.project(r.PathValue("id"))
	if p == nil {
		writeErr(w, http.StatusNotFound, errors.New("no such project"))
	}
	return p
}

func (s *Server) projectAPI(w http.ResponseWriter, r *http.Request) {
	if p := s.withProject(w, r); p != nil {
		writeJSON(w, p.snapshot())
	}
}

func (s *Server) sendAPI(w http.ResponseWriter, r *http.Request) {
	p := s.withProject(w, r)
	if p == nil {
		return
	}
	var in struct {
		Text        string `json:"text"`
		Attachments []File `json:"attachments"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := p.sendWithAttachments(in.Text, in.Attachments); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) stopAPI(w http.ResponseWriter, r *http.Request) {
	if p := s.withProject(w, r); p != nil {
		p.stop()
		writeJSON(w, map[string]bool{"ok": true})
	}
}

func (s *Server) newAPI(w http.ResponseWriter, r *http.Request) {
	p := s.withProject(w, r)
	if p == nil {
		return
	}
	p.mu.Lock()
	running := p.live.Running
	p.mu.Unlock()
	if running {
		writeErr(w, http.StatusConflict, errors.New("stop the current job first"))
		return
	}
	sess, err := p.session()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	thread := p.startNewThread(sess)
	if err := sess.New(r.Context()); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	p.emit("thread", map[string]any{"thread": thread.ID})
	writeJSON(w, map[string]any{"ok": true, "thread": thread, "snapshot": p.snapshot()})
}

func (s *Server) compactAPI(w http.ResponseWriter, r *http.Request) {
	p := s.withProject(w, r)
	if p == nil {
		return
	}
	p.mu.Lock()
	running := p.live.Running || p.starting
	p.mu.Unlock()
	if running {
		writeErr(w, http.StatusConflict, errors.New("stop the current job first"))
		return
	}
	sess, err := p.session()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 3*time.Minute)
	defer cancel()
	text, err := sess.Compact(ctx)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	p.mu.Lock()
	b := p.appendLocked(Block{Kind: "note", Text: text})
	p.mu.Unlock()
	p.emit("block", map[string]any{"block": b})
	writeJSON(w, map[string]string{"text": text})
}

func (s *Server) answerAPI(w http.ResponseWriter, r *http.Request) {
	p := s.withProject(w, r)
	if p == nil {
		return
	}
	var in struct {
		ID     string `json:"id"`
		Choice string `json:"choice"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := p.answer(in.ID, in.Choice); err != nil {
		writeErr(w, http.StatusConflict, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) modelsAPI(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	cur, list, err := s.host.Models(ctx)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	writeJSON(w, map[string]any{"current": cur, "models": list})
}

func (s *Server) setModelAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name string `json:"name"`
	}
	if err := readJSON(r, &in); err != nil || strings.TrimSpace(in.Name) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("a model name is needed"))
		return
	}
	if err := s.host.SetModel(r.Context(), strings.TrimSpace(in.Name)); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.hub.publish(map[string]any{"type": "info"})
	writeJSON(w, s.info())
}

func (s *Server) setProviderAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID int64 `json:"id"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.host.SetProvider(r.Context(), in.ID); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.hub.publish(map[string]any{"type": "info"})
	writeJSON(w, s.info())
}

func (s *Server) modeAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mode string `json:"mode"`
	}
	if err := readJSON(r, &in); err != nil || (in.Mode != "build" && in.Mode != "plan") {
		writeErr(w, http.StatusBadRequest, errors.New("mode is build or plan"))
		return
	}
	s.mu.Lock()
	s.mode = in.Mode
	list := make([]*project, 0, len(s.projects))
	for _, p := range s.projects {
		list = append(list, p)
	}
	s.mu.Unlock()
	for _, p := range list {
		p.mu.Lock()
		p.mode = in.Mode
		sess := p.sess
		p.mu.Unlock()
		if sess != nil {
			_ = sess.SetMode(in.Mode)
		}
	}
	s.hub.publish(map[string]any{"type": "info"})
	writeJSON(w, s.info())
}

func (s *Server) approvalsAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Mode string `json:"mode"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := s.host.SetApprovals(in.Mode); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.hub.publish(map[string]any{"type": "info"})
	writeJSON(w, s.info())
}

func (s *Server) yoloAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		On bool `json:"on"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.host.Yolo(in.On)
	s.hub.publish(map[string]any{"type": "info"})
	writeJSON(w, s.info())
}

func (s *Server) fsAPI(w http.ResponseWriter, r *http.Request) {
	path := strings.TrimSpace(r.URL.Query().Get("path"))
	if path == "" {
		path, _ = os.UserHomeDir()
	}
	path, _ = filepath.Abs(path)
	entries, err := os.ReadDir(path)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var dirs []string
	for _, e := range entries {
		if e.IsDir() && !strings.HasPrefix(e.Name(), ".") {
			dirs = append(dirs, e.Name())
		}
	}
	sort.Slice(dirs, func(i, j int) bool { return strings.ToLower(dirs[i]) < strings.ToLower(dirs[j]) })
	parent := filepath.Dir(path)
	if parent == path {
		parent = ""
	}
	home, _ := os.UserHomeDir()
	writeJSON(w, map[string]any{"path": path, "parent": parent, "dirs": dirs, "home": home, "roots": roots(), "sep": string(filepath.Separator)})
}

func roots() []string {
	if runtime.GOOS != "windows" {
		return []string{"/"}
	}
	var out []string
	for c := 'C'; c <= 'Z'; c++ {
		d := string(c) + `:\`
		if _, err := os.Stat(d); err == nil {
			out = append(out, d)
		}
	}
	return out
}

func (s *Server) events(w http.ResponseWriter, r *http.Request) {
	flusher, ok := w.(http.Flusher)
	if !ok {
		http.Error(w, "streaming unsupported", http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("X-Accel-Buffering", "no")
	ch, drop := s.hub.subscribe()
	defer drop()
	if _, err := w.Write([]byte("retry: 1500\n\n")); err != nil {
		return
	}
	flusher.Flush()
	ping := time.NewTicker(20 * time.Second)
	defer ping.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ping.C:
			if _, err := w.Write([]byte(": ping\n\n")); err != nil {
				return
			}
			flusher.Flush()
		case ev, ok := <-ch:
			if !ok {
				return
			}
			if _, err := w.Write([]byte("data: ")); err != nil {
				return
			}
			if _, err := w.Write(ev); err != nil {
				return
			}
			if _, err := w.Write([]byte("\n\n")); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

type hub struct {
	mu   sync.Mutex
	subs map[chan []byte]bool
	seq  int64
}

func newHub() *hub { return &hub{subs: map[chan []byte]bool{}} }

func (h *hub) subscribe() (chan []byte, func()) {
	ch := make(chan []byte, 512)
	h.mu.Lock()
	h.subs[ch] = true
	h.mu.Unlock()
	return ch, func() {
		h.mu.Lock()
		if h.subs[ch] {
			delete(h.subs, ch)
			close(ch)
		}
		h.mu.Unlock()
	}
}

func (h *hub) publish(ev map[string]any) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.seq++
	ev["seq"] = h.seq
	raw, err := json.Marshal(ev)
	if err != nil {
		return
	}
	for ch := range h.subs {
		select {
		case ch <- raw:
		default:
			delete(h.subs, ch)
			close(ch)
		}
	}
}

var safeRevealExt = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true, ".bmp": true, ".avif": true, ".ico": true,
	".pdf": true, ".txt": true, ".md": true, ".csv": true, ".tsv": true, ".json": true, ".yaml": true, ".yml": true, ".toml": true, ".log": true,
	".mp3": true, ".wav": true, ".ogg": true, ".m4a": true, ".flac": true, ".aac": true,
	".mp4": true, ".webm": true, ".mov": true, ".mkv": true,
	".docx": true, ".xlsx": true, ".pptx": true, ".odt": true, ".ods": true, ".odp": true, ".rtf": true,
}

var inlineTypes = []string{"image/png", "image/svg+xml", "image/jpeg", "image/gif", "image/webp", "image/bmp", "image/avif", "application/pdf", "text/plain", "audio/", "video/"}

func (s *Server) projectFile(w http.ResponseWriter, r *http.Request, name string) (string, fs.FileInfo, bool) {
	p := s.withProject(w, r)
	if p == nil {
		return "", nil, false
	}
	sess, err := p.session()
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return "", nil, false
	}
	abs, info, err := sess.FilePath(name)
	if err != nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("%s is not there any more", name))
		return "", nil, false
	}
	baseReal, berr := filepath.EvalSymlinks(p.path)
	if berr != nil {
		baseReal, _ = filepath.Abs(p.path)
	}
	absReal, aerr := filepath.EvalSymlinks(abs)
	if aerr != nil {
		writeErr(w, http.StatusNotFound, fmt.Errorf("%s is not there any more", name))
		return "", nil, false
	}
	rel, rerr := filepath.Rel(baseReal, absReal)
	if rerr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		writeErr(w, http.StatusForbidden, errors.New("path must stay inside the project folder"))
		return "", nil, false
	}
	return absReal, info, true
}

func (s *Server) fileAPI(w http.ResponseWriter, r *http.Request) {
	abs, info, ok := s.projectFile(w, r, r.URL.Query().Get("name"))
	if !ok {
		return
	}
	f, err := os.Open(abs)
	if err != nil {
		writeErr(w, http.StatusNotFound, err)
		return
	}
	defer f.Close()
	kind := fileType(abs)
	inline := false
	for _, t := range inlineTypes {
		if kind != "" && strings.HasPrefix(kind, t) {
			inline = true
		}
	}
	if kind == "" || !inline {
		kind = "application/octet-stream"
	}
	how := "attachment"
	if inline && r.URL.Query().Get("download") == "" {
		how = "inline"
	}
	w.Header().Set("Content-Type", kind)
	w.Header().Set("Content-Disposition", mime.FormatMediaType(how, map[string]string{"filename": info.Name()}))
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; img-src 'self'; media-src 'self'; style-src 'unsafe-inline'")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

func (s *Server) openExternalAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		URL          string `json:"url"`
		PreferChrome bool   `json:"preferChrome"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if strings.TrimSpace(in.URL) == "" {
		writeErr(w, http.StatusBadRequest, errors.New("url is required"))
		return
	}
	if err := openExternalBrowser(in.URL, in.PreferChrome); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

func (s *Server) revealAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Name   string `json:"name"`
		Folder bool   `json:"folder"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	abs, _, ok := s.projectFile(w, r, in.Name)
	if !ok {
		return
	}
	if !safeRevealExt[strings.ToLower(filepath.Ext(abs))] {
		in.Folder = true
	}
	if err := reveal(abs, in.Folder); err != nil {
		writeErr(w, http.StatusInternalServerError, fmt.Errorf("could not open it: %w", err))
		return
	}
	writeJSON(w, map[string]bool{"ok": true})
}

type recorder struct {
	http.ResponseWriter
	wrote bool
}

func (r *recorder) WriteHeader(code int) {
	r.wrote = true
	r.ResponseWriter.WriteHeader(code)
}

func (r *recorder) Write(b []byte) (int, error) {
	r.wrote = true
	return r.ResponseWriter.Write(b)
}

func (r *recorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		r.wrote = true
		f.Flush()
	}
}

func (r *recorder) Unwrap() http.ResponseWriter { return r.ResponseWriter }
