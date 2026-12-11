package desk

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Metixpro/macron-agent/pkg/agent"
	"github.com/Metixpro/macron-agent/pkg/updater"
)

type fakeSession struct {
	dir     string
	thread  string
	newHits int
}

func (f *fakeSession) Turn(context.Context, string, *agent.EventListener, func() []string, func() <-chan struct{}) (*agent.Result, error) {
	return &agent.Result{Answer: "ok"}, nil
}
func (f *fakeSession) New(context.Context) error               { f.newHits++; return nil }
func (f *fakeSession) Compact(context.Context) (string, error) { return "", nil }
func (f *fakeSession) SetMode(string) error                    { return nil }
func (f *fakeSession) SetThread(tid string)                    { f.thread = tid }
func (f *fakeSession) FilePath(name string) (string, fs.FileInfo, error) {
	p := filepath.Join(f.dir, filepath.FromSlash(name))
	info, err := os.Stat(p)
	return p, info, err
}

type testFeaturesHost struct {
	Host
	dataDir string
	projDir string
	sess    *fakeSession

	memories   []MemoryEntry
	skills     []SkillView
	connectors []MarketplaceConnectorState
	savedEnv   map[string]string
	plugins    []Plugin
	soul       string
}

func (h *testFeaturesHost) Info() Info                     { return Info{Version: "1.16.0", Platform: "linux"} }
func (h *testFeaturesHost) DataDir() string                { return h.dataDir }
func (h *testFeaturesHost) DefaultProject() string         { return h.projDir }
func (h *testFeaturesHost) Projects() []string             { return nil }
func (h *testFeaturesHost) SaveProjects([]string) error    { return nil }
func (h *testFeaturesHost) Servers() []ServerSpec          { return nil }
func (h *testFeaturesHost) SaveServers([]ServerSpec) error { return nil }
func (h *testFeaturesHost) Open(dir string) (Session, error) {
	if h.sess == nil {
		h.sess = &fakeSession{dir: dir}
	}
	return h.sess, nil
}
func (h *testFeaturesHost) Memories() ([]MemoryEntry, error) { return h.memories, nil }
func (h *testFeaturesHost) AddMemory(scope, text string) (MemoryEntry, error) {
	e := MemoryEntry{ID: len(h.memories) + 1, Scope: scope, Text: text}
	h.memories = append(h.memories, e)
	return e, nil
}
func (h *testFeaturesHost) DeleteMemory(scope string, id int) error {
	for i, m := range h.memories {
		if m.ID == id && m.Scope == scope {
			h.memories = append(h.memories[:i], h.memories[i+1:]...)
			return nil
		}
	}
	return nil
}
func (h *testFeaturesHost) Skills() []SkillView { return h.skills }
func (h *testFeaturesHost) SetSkillEnabled(name string, on bool) error {
	for i := range h.skills {
		if h.skills[i].Name == name {
			h.skills[i].Enabled = on
		}
	}
	return nil
}
func (h *testFeaturesHost) DeleteSkill(name string) error {
	for i := range h.skills {
		if h.skills[i].Name == name {
			h.skills = append(h.skills[:i], h.skills[i+1:]...)
			return nil
		}
	}
	return nil
}

func (h *testFeaturesHost) Plugins() []Plugin { return h.plugins }
func (h *testFeaturesHost) AddMCP(name, target string, args []string, env map[string]string) (Plugin, error) {
	p := Plugin{Key: "@" + name, Name: name, Kind: "mcp", Target: target, Enabled: true, Status: "ready", Removable: true, Tools: []string{"ping"}}
	h.plugins = append(h.plugins, p)
	return p, nil
}
func (h *testFeaturesHost) SetPluginEnabled(key string, on bool) (Plugin, error) {
	for i := range h.plugins {
		if h.plugins[i].Key == key {
			h.plugins[i].Enabled = on
			if on {
				h.plugins[i].Status = "ready"
			} else {
				h.plugins[i].Status = "off"
			}
			return h.plugins[i], nil
		}
	}
	return Plugin{}, errors.New("plugin not found")
}
func (h *testFeaturesHost) RemovePlugin(key string) error {
	for i := range h.plugins {
		if h.plugins[i].Key == key {
			h.plugins = append(h.plugins[:i], h.plugins[i+1:]...)
			return nil
		}
	}
	return nil
}
func (h *testFeaturesHost) Connectors() []MarketplaceConnectorState { return h.connectors }
func (h *testFeaturesHost) SaveConnectorValues(v map[string]string) error {
	if h.savedEnv == nil {
		h.savedEnv = map[string]string{}
	}
	for k, val := range v {
		if val == "" {
			delete(h.savedEnv, k)
		} else {
			h.savedEnv[k] = val
		}
		for ci := range h.connectors {
			for fi := range h.connectors[ci].Fields {
				if h.connectors[ci].Fields[fi].Key == k {
					h.connectors[ci].Fields[fi].Set = val != ""
					h.connectors[ci].Ready = val != ""
				}
			}
		}
	}
	return nil
}
func (h *testFeaturesHost) TestConnector(_ context.Context, service, _ string) (string, error) {
	return "verified " + service, nil
}
func (h *testFeaturesHost) InstallSkill(name, desc, _, cat string) error {
	for i := range h.skills {
		if h.skills[i].Name == name {
			h.skills[i].Description = desc
			return nil
		}
	}
	h.skills = append(h.skills, SkillView{Name: name, Description: desc, Category: cat, Enabled: true})
	return nil
}
func (h *testFeaturesHost) Soul() (string, string) { return h.soul, "/tmp/SOUL.md" }
func (h *testFeaturesHost) SaveSoul(text string) error {
	h.soul = text
	return nil
}
func (h *testFeaturesHost) ResetSoul() (string, error) {
	h.soul = ""
	return "", nil
}

func newFeatureTestServer(t *testing.T) (*Server, *testFeaturesHost, string) {
	t.Helper()
	dataDir := t.TempDir()
	projDir := t.TempDir()
	h := &testFeaturesHost{
		dataDir: dataDir,
		projDir: projDir,
		skills:  []SkillView{{Name: "code-review", Category: "dev", Description: "Review code", Enabled: true}},
		connectors: []MarketplaceConnectorState{{
			ID:     "github",
			Name:   "GitHub",
			Fields: []MarketplaceConnectorField{{Key: "GITHUB_TOKEN", Secret: true}},
		}},
	}
	s := New(h)
	pid := projectID(projDir)
	return s, h, pid
}

func authedReq(s *Server, method, target string, body []byte, contentType string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(method, "http://127.0.0.1"+target, bytes.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+s.Token())
	req.Header.Set("X-Macron", "1")
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	w := httptest.NewRecorder()
	s.Handler().ServeHTTP(w, req)
	return w
}

func TestUploadAndFilesAPI(t *testing.T) {
	s, h, pid := newFeatureTestServer(t)

	// 1. Multipart upload
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, err := mw.CreateFormFile("file", "../evil/screen shot.png")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = fw.Write([]byte("fake-png-bytes"))
	_ = mw.Close()

	w := authedReq(s, http.MethodPost, "/api/projects/"+pid+"/upload", buf.Bytes(), mw.FormDataContentType())
	if w.Code != http.StatusOK {
		t.Fatalf("multipart upload status %d: %s", w.Code, w.Body.String())
	}
	var uploaded File
	if err := json.Unmarshal(w.Body.Bytes(), &uploaded); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(uploaded.Name, ".macron-uploads/") || strings.Contains(uploaded.Name, "..") {
		t.Fatalf("unexpected uploaded path: %q", uploaded.Name)
	}

	// 2. JSON base64 upload
	payload, _ := json.Marshal(map[string]string{
		"name": "notes.txt",
		"data": "data:text/plain;base64," + base64.StdEncoding.EncodeToString([]byte("hello desktop")),
	})
	w2 := authedReq(s, http.MethodPost, "/api/projects/"+pid+"/upload", payload, "application/json")
	if w2.Code != http.StatusOK {
		t.Fatalf("json upload status %d: %s", w2.Code, w2.Body.String())
	}

	// 3. Project files search (@mention) skips .macron-uploads and finds project files
	_ = os.MkdirAll(filepath.Join(h.projDir, "pkg", "demo"), 0o755)
	_ = os.WriteFile(filepath.Join(h.projDir, "pkg", "demo", "alpha.go"), []byte("package demo"), 0o644)
	_ = os.WriteFile(filepath.Join(h.projDir, "README.md"), []byte("# demo"), 0o644)

	wf := authedReq(s, http.MethodGet, "/api/projects/"+pid+"/files?q=alpha", nil, "")
	if wf.Code != http.StatusOK {
		t.Fatalf("files API status %d: %s", wf.Code, wf.Body.String())
	}
	var fres struct {
		Files []string `json:"files"`
	}
	if err := json.Unmarshal(wf.Body.Bytes(), &fres); err != nil {
		t.Fatal(err)
	}
	if len(fres.Files) != 1 || fres.Files[0] != "pkg/demo/alpha.go" {
		t.Fatalf("unexpected files result: %+v", fres.Files)
	}
}

func TestGitChangesDiffAndRevertAPI(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	s, h, pid := newFeatureTestServer(t)

	git := func(args ...string) {
		t.Helper()
		cmd := exec.Command("git", append([]string{"-C", h.projDir}, args...)...)
		cmd.Env = append(os.Environ(), "GIT_AUTHOR_NAME=Test", "GIT_AUTHOR_EMAIL=t@example.com", "GIT_COMMITTER_NAME=Test", "GIT_COMMITTER_EMAIL=t@example.com")
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	git("init", "-b", "main")
	_ = os.WriteFile(filepath.Join(h.projDir, "app.go"), []byte("package main\nfunc main() {}\n"), 0o644)
	git("add", "app.go")
	git("commit", "-m", "init")

	// Modify tracked file + add untracked file
	_ = os.WriteFile(filepath.Join(h.projDir, "app.go"), []byte("package main\nfunc main() { println(1) }\n"), 0o644)
	_ = os.WriteFile(filepath.Join(h.projDir, "extra.txt"), []byte("new line\n"), 0o644)

	wc := authedReq(s, http.MethodGet, "/api/projects/"+pid+"/changes", nil, "")
	if wc.Code != http.StatusOK {
		t.Fatalf("changes status %d: %s", wc.Code, wc.Body.String())
	}
	var cres struct {
		Git    bool        `json:"git"`
		Branch string      `json:"branch"`
		Files  []GitChange `json:"files"`
	}
	if err := json.Unmarshal(wc.Body.Bytes(), &cres); err != nil {
		t.Fatal(err)
	}
	if !cres.Git || cres.Branch != "main" || len(cres.Files) != 2 {
		t.Fatalf("unexpected changes: %+v", cres)
	}

	// Diff tracked file
	wd := authedReq(s, http.MethodGet, "/api/projects/"+pid+"/diff?path=app.go", nil, "")
	if wd.Code != http.StatusOK || !strings.Contains(wd.Body.String(), "println(1)") {
		t.Fatalf("unexpected diff response (%d): %s", wd.Code, wd.Body.String())
	}

	// Revert tracked file
	wr := authedReq(s, http.MethodPost, "/api/projects/"+pid+"/revert", []byte(`{"path":"app.go"}`), "application/json")
	if wr.Code != http.StatusOK {
		t.Fatalf("revert status %d: %s", wr.Code, wr.Body.String())
	}
	raw, _ := os.ReadFile(filepath.Join(h.projDir, "app.go"))
	if strings.Contains(string(raw), "println(1)") {
		t.Fatalf("expected app.go to be reverted, got: %s", raw)
	}
}

func TestThreadsLifecycleAPI(t *testing.T) {
	s, h, pid := newFeatureTestServer(t)
	p := s.projects[pid]
	p.mu.Lock()
	p.loadLocked()
	p.appendLocked(Block{Kind: "user", Text: "First thread prompt"})
	firstID := p.activeThread
	p.mu.Unlock()

	// Create new thread via /new
	wn := authedReq(s, http.MethodPost, "/api/projects/"+pid+"/new", nil, "")
	if wn.Code != http.StatusOK {
		t.Fatalf("/new status %d: %s", wn.Code, wn.Body.String())
	}
	var nres struct {
		Thread ThreadSummary `json:"thread"`
	}
	if err := json.Unmarshal(wn.Body.Bytes(), &nres); err != nil {
		t.Fatal(err)
	}
	if nres.Thread.ID == "" || nres.Thread.ID == firstID {
		t.Fatalf("expected a new thread id, got %q (first %q)", nres.Thread.ID, firstID)
	}
	if h.sess == nil || h.sess.thread != nres.Thread.ID {
		t.Fatalf("expected session SetThread(%q), got %+v", nres.Thread.ID, h.sess)
	}

	// Switch back to first thread
	ws := authedReq(s, http.MethodPost, "/api/projects/"+pid+"/threads/"+firstID+"/switch", nil, "")
	if ws.Code != http.StatusOK || !strings.Contains(ws.Body.String(), "First thread prompt") {
		t.Fatalf("switch thread failed (%d): %s", ws.Code, ws.Body.String())
	}

	// Delete second thread
	wd := authedReq(s, http.MethodDelete, "/api/projects/"+pid+"/threads/"+nres.Thread.ID, nil, "")
	if wd.Code != http.StatusOK {
		t.Fatalf("delete thread failed (%d): %s", wd.Code, wd.Body.String())
	}
}

func TestManageAndUpdateAPIs(t *testing.T) {
	s, h, _ := newFeatureTestServer(t)

	// Memory add / list / delete
	wa := authedReq(s, http.MethodPost, "/api/memories", []byte(`{"scope":"memory","text":"Prefer Go 1.26"}`), "application/json")
	if wa.Code != http.StatusOK {
		t.Fatalf("add memory status %d: %s", wa.Code, wa.Body.String())
	}
	wl := authedReq(s, http.MethodGet, "/api/memories", nil, "")
	if wl.Code != http.StatusOK || !strings.Contains(wl.Body.String(), "Prefer Go 1.26") {
		t.Fatalf("list memories unexpected: %s", wl.Body.String())
	}
	wd := authedReq(s, http.MethodDelete, "/api/memories/1?scope=memory", nil, "")
	if wd.Code != http.StatusOK {
		t.Fatalf("delete memory status %d", wd.Code)
	}

	// Skills toggle
	ws := authedReq(s, http.MethodPost, "/api/skills/code-review/enable", []byte(`{"on":false}`), "application/json")
	if ws.Code != http.StatusOK || h.skills[0].Enabled {
		t.Fatalf("toggle skill failed (%d): enabled=%v", ws.Code, h.skills[0].Enabled)
	}

	// GitHub update check against mock release server
	gh := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"tag_name":"v9.9.9","html_url":"https://github.com/Metixpro/Macron-Agent/releases/tag/v9.9.9","body":"New release notes"}`))
	}))
	defer gh.Close()
	origAPI := updater.ReleaseAPI
	updater.ReleaseAPI = gh.URL
	defer func() { updater.ReleaseAPI = origAPI }()

	wu := authedReq(s, http.MethodGet, "/api/update?force=1", nil, "")
	if wu.Code != http.StatusOK {
		t.Fatalf("update status %d: %s", wu.Code, wu.Body.String())
	}
	var ures UpdateStatus
	if err := json.Unmarshal(wu.Body.Bytes(), &ures); err != nil {
		t.Fatal(err)
	}
	if !ures.Available || ures.Latest != "9.9.9" {
		t.Fatalf("expected available update 9.9.9, got %+v", ures)
	}
}

func TestMarketplaceAPIsAndCatalogIntegrity(t *testing.T) {
	s, h, _ := newFeatureTestServer(t)

	// 1. Catalog returns all 267 MCP apps + builtin connectors and 40 skills, with zero leaked upstream brand
	wc := authedReq(s, http.MethodGet, "/api/marketplace/catalog", nil, "")
	if wc.Code != http.StatusOK {
		t.Fatalf("marketplace catalog failed (%d): %s", wc.Code, wc.Body.String())
	}
	bodyLower := strings.ToLower(wc.Body.String())
	if strings.Contains(bodyLower, "open"+"bot") {
		t.Fatal("marketplace catalog leaked external branding")
	}
	if strings.Contains(bodyLower, `"agents"`) {
		t.Fatal("marketplace catalog should not expose agents section")
	}
	var cat MarketplaceCatalogResponse
	if err := json.Unmarshal(wc.Body.Bytes(), &cat); err != nil {
		t.Fatal(err)
	}
	if len(cat.Apps) < 270 || len(cat.Skills) < 40 {
		t.Fatalf("unexpected catalog counts: apps=%d skills=%d", len(cat.Apps), len(cat.Skills))
	}

	// 2. Native connector connect -> test -> disconnect
	wconn := authedReq(s, http.MethodPost, "/api/marketplace/apps/github/connect", []byte(`{"mode":"connector","values":{"GITHUB_TOKEN":"ghp_demo"},"test":true}`), "application/json")
	if wconn.Code != http.StatusOK || h.savedEnv["GITHUB_TOKEN"] != "ghp_demo" || !strings.Contains(wconn.Body.String(), `"testOk":true`) {
		t.Fatalf("connector connect failed (%d): %s", wconn.Code, wconn.Body.String())
	}
	wdisc := authedReq(s, http.MethodPost, "/api/marketplace/apps/github/disconnect", []byte(`{"mode":"connector"}`), "application/json")
	if wdisc.Code != http.StatusOK || h.savedEnv["GITHUB_TOKEN"] != "" {
		t.Fatalf("connector disconnect failed (%d): env=%+v", wdisc.Code, h.savedEnv)
	}

	// 3. Catalog MCP app connect & clean replacement (no -2 duplicate) -> enable toggle -> remove
	wmcp := authedReq(s, http.MethodPost, "/api/marketplace/apps/stripe/connect", []byte(`{"mode":"mcp","env":{"Authorization":"Bearer sk_test"}}`), "application/json")
	if wmcp.Code != http.StatusOK || len(h.plugins) != 1 || h.plugins[0].Key != "@stripe" {
		t.Fatalf("mcp connect failed (%d): plugins=%+v body=%s", wmcp.Code, h.plugins, wmcp.Body.String())
	}
	wmcp2 := authedReq(s, http.MethodPost, "/api/marketplace/apps/stripe/connect", []byte(`{"mode":"mcp","env":{"Authorization":"Bearer sk_test_2"}}`), "application/json")
	if wmcp2.Code != http.StatusOK || len(h.plugins) != 1 {
		t.Fatalf("mcp reconnect created duplicate (%d): plugins=%+v", wmcp2.Code, h.plugins)
	}
	wdis := authedReq(s, http.MethodPost, "/api/marketplace/apps/stripe/enable", []byte(`{"on":false}`), "application/json")
	if wdis.Code != http.StatusOK || h.plugins[0].Enabled {
		t.Fatalf("mcp disable failed (%d): plugins=%+v", wdis.Code, h.plugins)
	}
	wdel := authedReq(s, http.MethodPost, "/api/marketplace/apps/stripe/disconnect", []byte(`{"mode":"mcp"}`), "application/json")
	if wdel.Code != http.StatusOK || len(h.plugins) != 0 {
		t.Fatalf("mcp disconnect failed (%d): plugins=%+v", wdel.Code, h.plugins)
	}

	// 4. Skill install
	wsk := authedReq(s, http.MethodPost, "/api/marketplace/skills/install", []byte(`{"slug":"release-notes"}`), "application/json")
	if wsk.Code != http.StatusOK || len(h.skills) < 2 {
		t.Fatalf("skill install failed (%d): %+v", wsk.Code, h.skills)
	}

	// 5. Catalog apps report hasIcon for real upstream iconUrl entries
	var stripeHasIcon bool
	for _, a := range cat.Apps {
		if a.Slug == "stripe" {
			stripeHasIcon = a.HasIcon
			break
		}
	}
	if !stripeHasIcon {
		t.Fatal("expected stripe catalog app to expose hasIcon=true")
	}
}

func TestMarketplaceIconsAndTelegramRemoteHelpers(t *testing.T) {
	s, _, _ := newFeatureTestServer(t)

	// Icon endpoint rejects invalid or unknown slugs
	if w := authedReq(s, http.MethodGet, "/api/marketplace/icon/not-in-catalog", nil, ""); w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown slug, got %d", w.Code)
	}
	if w := authedReq(s, http.MethodGet, "/api/marketplace/icon/bad.slug", nil, ""); w.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for invalid slug, got %d", w.Code)
	}

	// SSRF public IP filtering
	blocked := []string{"127.0.0.1", "10.0.0.5", "192.168.1.1", "169.254.169.254", "100.64.0.1", "::1"}
	for _, raw := range blocked {
		if isPublicIconIP(netip.MustParseAddr(raw)) {
			t.Fatalf("expected non-public IP %s to be blocked", raw)
		}
	}
	if !isPublicIconIP(netip.MustParseAddr("8.8.8.8")) {
		t.Fatal("expected public IP 8.8.8.8 to be allowed")
	}

	// MIME sniffing & HTML rejection
	if got := sniffIconMIME([]byte("<svg xmlns='http://www.w3.org/2000/svg'></svg>"), "image/svg+xml"); got != "image/svg+xml" {
		t.Fatalf("expected svg mime, got %q", got)
	}
	if got := sniffIconMIME([]byte{0x00, 0x00, 0x01, 0x00, 0x01, 0x00}, ""); got != "image/x-icon" {
		t.Fatalf("expected ico mime, got %q", got)
	}
	if got := sniffIconMIME([]byte("<!DOCTYPE html><html>404</html>"), "image/png"); got != "" {
		t.Fatalf("expected HTML fallback response to be rejected, got %q", got)
	}

	// Telegram owner CSV, host spec parsing, and remote-deploy validation
	owners, err := parseOwnerIDsCSV("12345, 67890 12345")
	if err != nil || owners != "12345,67890" {
		t.Fatalf("unexpected owners result: %q err=%v", owners, err)
	}
	if _, err := parseOwnerIDsCSV("abc"); err == nil {
		t.Fatal("expected error for non-numeric Telegram owner ID")
	}
	host, user, port := parseRemoteHostSpec("ubuntu@198.51.100.2:2222", "", 0)
	if host != "198.51.100.2" || user != "ubuntu" || port != 2222 {
		t.Fatalf("unexpected parsed host spec: host=%q user=%q port=%d", host, user, port)
	}
	list := upsertTelegramDeployment(nil, TelegramRemoteDeployment{Host: "198.51.100.2", User: "root", Port: 22, BotUsername: "demo_bot", Status: "running"})
	if len(list) != 1 || list[0].ID == "" {
		t.Fatalf("expected generated ID on upsert, got %+v", list)
	}
	list = upsertTelegramDeployment(list, TelegramRemoteDeployment{Host: "198.51.100.2", User: "root", Port: 22, BotUsername: "demo_v2_bot", Status: "running"})
	if len(list) != 1 || list[0].BotUsername != "demo_v2_bot" {
		t.Fatalf("expected upsert to replace matching host+user entry cleanly, got %+v", list)
	}

	// API validation checks
	wMissingOwners := authedReq(s, http.MethodPost, "/api/marketplace/apps/telegram/remote-deploy", []byte(`{"host":"203.0.113.10","botToken":"123:abc","owners":""}`), "application/json")
	if wMissingOwners.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on missing owners, got %d", wMissingOwners.Code)
	}
	wBadToken := authedReq(s, http.MethodPost, "/api/marketplace/apps/telegram/remote-deploy", []byte(`{"host":"203.0.113.10","botToken":"badtoken","owners":"123456"}`), "application/json")
	if wBadToken.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 on malformed bot token, got %d", wBadToken.Code)
	}
}
