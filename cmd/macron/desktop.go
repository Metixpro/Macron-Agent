package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Metixpro/macron-agent/pkg/app"
	"github.com/Metixpro/macron-agent/pkg/config"
	"github.com/Metixpro/macron-agent/pkg/desk"
	"github.com/Metixpro/macron-agent/pkg/llm"
	"github.com/Metixpro/macron-agent/pkg/providers"
	"github.com/Metixpro/macron-agent/pkg/store"
	"github.com/Metixpro/macron-agent/pkg/tools"
	"github.com/Metixpro/macron-agent/pkg/tui"
)

const (
	settingDeskProjects        = "desk_projects"
	settingDeskServers         = "desk_servers"
	settingDeskTelegramRemotes = "desk_telegram_remotes"
	desktopLog                 = "desktop.log"
	desktopLock                = "desktop.json"
)

type deskHost struct {
	w        *workspace
	mu       sync.Mutex
	sessions map[string]*terminal
	home     string
}

func (h *deskHost) term(dir string) (*terminal, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if t, ok := h.sessions[dir]; ok {
		return t, nil
	}
	t, err := h.w.open(dir)
	if err != nil {
		return nil, err
	}
	h.sessions[dir] = t
	return t, nil
}

func (h *deskHost) Open(dir string) (desk.Session, error) {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	return h.term(dir)
}

func (h *deskHost) any() *terminal {
	t, err := h.term(h.home)
	if err != nil {
		return &terminal{st: h.w.st, prov: h.w.prov, app: h.w.app, bot: h.w.bot, window: h.w.window, gate: h.w.gate, mem: h.w.mem}
	}
	return t
}

func (h *deskHost) Info() desk.Info {
	host, _ := os.Hostname()
	i := desk.Info{
		Version:       app.Version,
		Creator:       app.Creator,
		CreatorURL:    app.CreatorURL,
		License:       app.License,
		Platform:      runtime.GOOS,
		Host:          host,
		Approvals:     h.w.bot.gateMode(),
		ContextWindow: h.w.window(),
		Failover:      h.w.st.SettingBool(store.SettingFailover, true),
		RoutingActive: h.w.bot.routerConf(tierOwner).on,
	}
	if act, _ := h.w.st.Setting(settingMoaActive); act != "" {
		i.MoaActive = act
	}
	i.Yolo, _ = h.w.gate.Yolo()
	if h.w.app != nil && h.w.app.Machine != nil {
		i.ExecutionMode = h.w.app.Machine.ExecutionMode()
		i.Sandboxed = h.w.app.Machine.Sandboxed()
		i.SandboxBackend = h.w.app.Machine.SandboxBackend()
	}
	if p, ok := h.w.prov.Active(); ok {
		i.Model, i.Provider, i.Effort = p.Model, p.Name, p.Effort
	}
	return i
}

func (h *deskHost) Models(ctx context.Context) (string, []string, error) { return h.any().Models(ctx) }
func (h *deskHost) SetModel(ctx context.Context, name string) error {
	return h.any().SetModel(ctx, name)
}
func (h *deskHost) SetApprovals(mode string) error { return h.any().SetApprovals(mode) }
func (h *deskHost) SetExecutionMode(mode string) (string, error) {
	return h.any().SetExecutionMode(mode)
}
func (h *deskHost) Yolo(on bool) bool { return h.any().Yolo(on) }

func (h *deskHost) Providers(ctx context.Context) ([]desk.ProviderChoice, error) {
	list, err := h.any().Providers(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]desk.ProviderChoice, len(list))
	for i, p := range list {
		out[i] = desk.ProviderChoice{ID: p.ID, Name: p.Name, Model: p.Model, Active: p.Active, Enabled: p.Enabled}
	}
	return out, nil
}

func (h *deskHost) SetProvider(ctx context.Context, id int64) error {
	return h.any().SetProvider(ctx, id)
}

func (h *deskHost) Memories() ([]desk.MemoryEntry, error) {
	if h.w.bot == nil || h.w.bot.brain == nil {
		return []desk.MemoryEntry{}, nil
	}
	var out []desk.MemoryEntry
	if list, err := h.w.bot.brain.Memory.List(); err == nil {
		for _, e := range list {
			out = append(out, desk.MemoryEntry{ID: e.ID, Scope: "memory", Text: e.Text})
		}
	}
	if list, err := h.w.bot.brain.User.List(); err == nil {
		for _, e := range list {
			out = append(out, desk.MemoryEntry{ID: e.ID, Scope: "user", Text: e.Text})
		}
	}
	return out, nil
}

func (h *deskHost) AddMemory(scope, text string) (desk.MemoryEntry, error) {
	if h.w.bot == nil || h.w.bot.brain == nil {
		return desk.MemoryEntry{}, errors.New("memory store is not initialized")
	}
	notes := h.w.bot.brain.Memory
	if scope == "user" {
		notes = h.w.bot.brain.User
	} else {
		scope = "memory"
	}
	id, _, err := notes.Add(text)
	if err != nil {
		return desk.MemoryEntry{}, err
	}
	return desk.MemoryEntry{ID: id, Scope: scope, Text: strings.TrimSpace(text)}, nil
}

func (h *deskHost) DeleteMemory(scope string, id int) error {
	if h.w.bot == nil || h.w.bot.brain == nil {
		return errors.New("memory store is not initialized")
	}
	notes := h.w.bot.brain.Memory
	if scope == "user" {
		notes = h.w.bot.brain.User
	}
	ok, err := notes.Delete(id)
	if err != nil {
		return err
	}
	if !ok {
		return errors.New("memory entry not found")
	}
	return nil
}

func (h *deskHost) SiteMemories() []desk.MemoryEntry {
	if h.w.app == nil || h.w.app.Registry == nil {
		return nil
	}
	list := h.w.app.Registry.ListSiteMemories()
	out := make([]desk.MemoryEntry, 0, len(list))
	for _, m := range list {
		out = append(out, desk.MemoryEntry{ID: m.ID, Scope: "site", Host: m.Host, Text: m.Text})
	}
	return out
}

func (h *deskHost) AddSiteMemory(host, text string) (desk.MemoryEntry, error) {
	if h.w.app == nil || h.w.app.Registry == nil {
		return desk.MemoryEntry{}, errors.New("tool registry is not initialized")
	}
	m, err := h.w.app.Registry.AddSiteMemory(host, text)
	if err != nil {
		return desk.MemoryEntry{}, err
	}
	return desk.MemoryEntry{ID: m.ID, Scope: "site", Host: m.Host, Text: m.Text}, nil
}

func (h *deskHost) DeleteSiteMemory(id int) error {
	if h.w.app == nil || h.w.app.Registry == nil {
		return errors.New("tool registry is not initialized")
	}
	return h.w.app.Registry.DeleteSiteMemory(id)
}

func (h *deskHost) BrowserProfiles() []desk.BrowserProfileView {
	if h.w.app == nil || h.w.app.Registry == nil {
		return nil
	}
	list := h.w.app.Registry.ListBrowserProfiles()
	out := make([]desk.BrowserProfileView, len(list))
	for i, p := range list {
		out[i] = convertProfileView(p)
	}
	return out
}

func (h *deskHost) SaveBrowserProfile(in desk.BrowserProfileUpsert) (desk.BrowserProfileView, error) {
	if h.w.app == nil || h.w.app.Registry == nil {
		return desk.BrowserProfileView{}, errors.New("tool registry is not initialized")
	}
	prof := tools.BrowserProfile{
		ID:    in.ID,
		Name:  in.Name,
		Color: in.Color,
	}
	if in.Proxy != nil {
		prof.Proxy = &tools.BrowserProxyConfig{
			Scheme:   in.Proxy.Scheme,
			Host:     in.Proxy.Host,
			Port:     in.Proxy.Port,
			Username: in.Proxy.Username,
			Password: in.Proxy.Password,
			Bypass:   in.Proxy.Bypass,
		}
	}
	saved, err := h.w.app.Registry.SaveBrowserProfile(prof, in.KeepExistingPassword)
	if err != nil {
		return desk.BrowserProfileView{}, err
	}
	return convertProfileView(saved), nil
}

func (h *deskHost) DeleteBrowserProfile(id string) error {
	if h.w.app == nil || h.w.app.Registry == nil {
		return errors.New("tool registry is not initialized")
	}
	return h.w.app.Registry.DeleteBrowserProfile(id)
}

func (h *deskHost) Skills() []desk.SkillView {
	if h.w.app == nil || h.w.app.Skills == nil {
		return []desk.SkillView{}
	}
	snap := h.w.app.Skills.Snapshot()
	out := make([]desk.SkillView, 0, len(snap))
	for _, sk := range snap {
		out = append(out, desk.SkillView{
			Name:        sk.Name,
			Category:    sk.Category,
			Description: sk.Description,
			Version:     sk.Version,
			Enabled:     sk.Enabled,
			Uses:        sk.Uses,
			Files:       sk.Files,
		})
	}
	return out
}

func (h *deskHost) SetSkillEnabled(name string, on bool) error {
	if h.w.app == nil || h.w.app.Skills == nil {
		return errors.New("skills store is not initialized")
	}
	return h.w.app.Skills.SetEnabled(name, on)
}

func (h *deskHost) DeleteSkill(name string) error {
	if h.w.app == nil || h.w.app.Skills == nil {
		return errors.New("skills store is not initialized")
	}
	return h.w.app.Skills.Delete(name)
}

func (h *deskHost) InstallSkill(name, description, body, category string) error {
	if h.w.app == nil || h.w.app.Skills == nil {
		return errors.New("skills store is not initialized")
	}
	return h.w.app.Skills.Save(name, description, body, category)
}

func (h *deskHost) Connectors() []desk.MarketplaceConnectorState {
	specs := tools.ConnectionSpecs()
	out := make([]desk.MarketplaceConnectorState, 0, len(specs))
	for _, spec := range specs {
		fields := make([]desk.MarketplaceConnectorField, 0, len(spec.Fields))
		for _, key := range spec.Fields {
			meta := tools.ConnectionFieldMeta(key)
			fields = append(fields, desk.MarketplaceConnectorField{
				Key:     meta.Key,
				Type:    meta.Type,
				Purpose: meta.Purpose,
				Default: meta.Default,
				Secret:  meta.Secret,
				Set:     meta.Set,
			})
		}
		out = append(out, desk.MarketplaceConnectorState{
			ID:         spec.ID,
			Name:       spec.Name,
			Capability: spec.Capability,
			Ready:      tools.ConnectionReady(spec),
			Restart:    spec.Restart,
			Fields:     fields,
		})
	}
	return out
}

func (h *deskHost) SaveConnectorValues(values map[string]string) error {
	allowed := map[string]bool{}
	for _, spec := range tools.ConnectionSpecs() {
		for _, k := range spec.Fields {
			allowed[k] = true
		}
	}
	clean := map[string]string{}
	for k, v := range values {
		if !allowed[k] {
			return fmt.Errorf("unknown connector setting %q", k)
		}
		clean[k] = strings.TrimSpace(v)
	}
	if err := config.SaveToolEnv(clean); err != nil {
		return err
	}
	for k, v := range clean {
		if v == "" {
			_ = os.Unsetenv(k)
		} else {
			_ = os.Setenv(k, v)
		}
	}
	return nil
}

func (h *deskHost) TestConnector(ctx context.Context, service, resource string) (string, error) {
	if h.w.app == nil || h.w.app.Registry == nil {
		return "", errors.New("tool registry is not initialized")
	}
	return h.w.app.Registry.TestConnection(ctx, service, resource)
}

func (h *deskHost) TelegramRemotes() []desk.TelegramRemoteDeployment {
	raw, _ := h.w.st.Setting(settingDeskTelegramRemotes)
	var out []desk.TelegramRemoteDeployment
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func (h *deskHost) SaveTelegramRemotes(list []desk.TelegramRemoteDeployment) error {
	raw, err := json.Marshal(list)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return h.w.st.SetSetting(ctx, settingDeskTelegramRemotes, string(raw))
}

func (h *deskHost) ActiveProviderEnv() map[string]string {
	if h.w == nil || h.w.st == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	list, err := h.w.st.Providers(ctx)
	if err != nil {
		return nil
	}
	for _, p := range list {
		if !p.Enabled || p.BaseURL == "" {
			continue
		}
		// Never sync local-only endpoints (localhost / 127.0.0.1) to a remote server.
		if u, uerr := url.Parse(p.BaseURL); uerr == nil {
			host := strings.ToLower(u.Hostname())
			if host == "localhost" || host == "127.0.0.1" || host == "::1" {
				continue
			}
		}
		out := map[string]string{
			config.EnvAPIURL: p.BaseURL,
		}
		if p.Model != "" {
			out[config.EnvModel] = p.Model
		}
		if p.APIKey != "" {
			out[config.EnvAPIKey] = p.APIKey
		}
		return out
	}
	return nil
}

func (h *deskHost) Projects() []string {
	raw, _ := h.w.st.Setting(settingDeskProjects)
	var out []string
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func (h *deskHost) SaveProjects(paths []string) error {
	raw, err := json.Marshal(paths)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return h.w.st.SetSetting(ctx, settingDeskProjects, string(raw))
}

func (h *deskHost) Servers() []desk.ServerSpec {
	raw, _ := h.w.st.Setting(settingDeskServers)
	var out []desk.ServerSpec
	_ = json.Unmarshal([]byte(raw), &out)
	return out
}

func (h *deskHost) SaveServers(specs []desk.ServerSpec) error {
	raw, err := json.Marshal(specs)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return h.w.st.SetSetting(ctx, settingDeskServers, string(raw))
}

func (h *deskHost) ConnectModel(ctx context.Context, name, endpoint, key, model string) error {
	p := store.Provider{Name: name, Enabled: true, Vision: true, APIKey: key, Model: model}
	p.BaseURL, p.API = llm.CleanBaseURL(endpoint)
	if _, err := h.w.prov.Test(ctx, p); err != nil {
		return fmt.Errorf("the model did not answer: %w", err)
	}
	if _, err := providers.Configure(ctx, h.w.st, name, endpoint, key, model); err != nil {
		return err
	}
	return h.w.prov.Reload(ctx)
}

func (h *deskHost) Tuning() desk.Tuning {
	t := h.any().Tuning()
	support := map[int]string{0: "maybe", 1: "yes", 2: "no"}[t.EffortSupport]
	limit := 2.0
	if t.API == llm.APIAnthropic {
		limit = 1
	}
	return desk.Tuning{Model: t.Model, Effort: t.Effort, EffortParam: t.EffortParam, EffortValue: t.EffortValue, EffortSupport: support,
		Window: t.Window, AutoWindow: t.AutoWindow, Temperature: t.Temperature, TempLimit: limit}
}

func deskPlugin(p tui.Plugin) desk.Plugin {
	tools := p.Tools
	if tools == nil {
		tools = []string{}
	}
	return desk.Plugin{Key: p.Key, Name: p.Name, Kind: p.Kind, Source: p.Source, Target: p.Target, Enabled: p.Enabled, Status: p.Status,
		Error: p.Error, Removable: p.Removable, Tools: tools}
}

func (h *deskHost) Plugins() []desk.Plugin {
	var out []desk.Plugin
	for _, p := range h.any().Plugins() {
		out = append(out, deskPlugin(p))
	}
	return out
}

func (h *deskHost) AddMCP(name, target string, args []string, env map[string]string) (desk.Plugin, error) {
	p, err := h.any().AddMCP(name, target, args, env)
	return deskPlugin(p), err
}

func (h *deskHost) SetPluginEnabled(key string, on bool) (desk.Plugin, error) {
	p, err := h.any().SetPluginEnabled(key, on)
	return deskPlugin(p), err
}

func (h *deskHost) RemovePlugin(key string) error { return h.any().RemovePlugin(key) }

func (h *deskHost) SetEffort(level string) error      { return h.any().SetEffort(level) }
func (h *deskHost) SetContextWindow(tokens int) error { return h.any().SetContextWindow(tokens) }
func (h *deskHost) SetTemperature(v *float64) error   { return h.any().SetTemperature(v) }

func (h *deskHost) ListModels(ctx context.Context, endpoint, key string) ([]string, error) {
	p := store.Provider{Name: "probe", Enabled: true, APIKey: key, Model: "probe"}
	p.BaseURL, p.API = llm.CleanBaseURL(endpoint)
	return h.w.prov.Models(ctx, p)
}

func (h *deskHost) DataDir() string        { return config.Home() }
func (h *deskHost) DefaultProject() string { return h.home }

func defaultDeskFolder() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return config.HomePath("chat")
	}
	return filepath.Join(home, "Macron")
}

var launch string

func deskFail(format string, a ...any) int {
	msg := fmt.Sprintf(format, a...)
	if launch == "desktop" {
		alert("Macron", msg)
		return 1
	}
	return fail("%s", msg)
}

type deskLock struct {
	URL string `json:"url"`
	PID int    `json:"pid"`
}

func lockPath() string { return config.HomePath(desktopLock) }

func runningDesktop() (string, bool) {
	raw, err := os.ReadFile(lockPath())
	if err != nil {
		return "", false
	}
	var l deskLock
	if json.Unmarshal(raw, &l) != nil || l.URL == "" {
		return "", false
	}
	u, err := url.Parse(l.URL)
	if err != nil || u.Hostname() != "127.0.0.1" {
		return "", false
	}
	req, err := http.NewRequest(http.MethodGet, u.Scheme+"://"+u.Host+"/api/state", nil)
	if err != nil {
		return "", false
	}
	req.Header.Set("Authorization", "Bearer "+u.Query().Get("t"))
	client := &http.Client{Timeout: 3 * time.Second}
	res, err := client.Do(req)
	if err != nil {
		return "", false
	}
	res.Body.Close()
	return l.URL, res.StatusCode == http.StatusOK
}

func writeLock(address string) {
	raw, _ := json.Marshal(deskLock{URL: address, PID: os.Getpid()})
	_ = os.WriteFile(lockPath(), raw, 0o600)
}

func removeLock(address string) {
	raw, err := os.ReadFile(lockPath())
	if err != nil {
		return
	}
	var l deskLock
	if json.Unmarshal(raw, &l) == nil && l.URL == address {
		_ = os.Remove(lockPath())
	}
}

func runDesktop(args []string) int {
	fs := flag.NewFlagSet("desktop", flag.ContinueOnError)
	addr := fs.String("addr", "127.0.0.1:0", "where the desktop engine listens (keep it on 127.0.0.1)")
	noOpen := fs.Bool("no-open", false, "do not open a window or a browser")
	serve := fs.Bool("serve", false, "run only the engine (for a server the desktop app connects to)")
	asJSON := fs.Bool("json", false, "with --serve: print the address and token as JSON and stop when stdin closes")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	_ = config.LoadDefaultDotEnv()
	if err := os.MkdirAll(config.Home(), 0o700); err != nil {
		return deskFail("%v", err)
	}
	if f, err := os.OpenFile(config.HomePath(desktopLog), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600); err == nil {
		defer f.Close()
		log.SetOutput(f)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if !*serve && !*noOpen {
		if address, ok := runningDesktop(); ok {
			if !showWindow(ctx, address) {
				if err := openAppBrowser(address); err != nil {
					return deskFail("Macron is already running at %s", address)
				}
			}
			return 0
		}
	}
	folder := defaultDeskFolder()
	if err := os.MkdirAll(folder, 0o755); err != nil {
		return deskFail("%v", err)
	}
	userHome, _ := os.UserHomeDir()
	w, err := setupWorkspace(userHome)
	if err != nil {
		return deskFail("%v", err)
	}
	defer w.close()
	host := &deskHost{w: w, sessions: map[string]*terminal{}, home: folder}
	srv := desk.New(host)
	srv.Notify = desktopNotify
	if w.app != nil && w.app.Registry != nil {
		w.app.Registry.SetExtensionCaller(srv)
	}
	ln, address, err := srv.Listen(*addr)
	if err != nil {
		return deskFail("%v", err)
	}
	hs := &http.Server{Handler: srv.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() {
		if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Printf("desktop server: %v", err)
		}
	}()
	switch {
	case *serve && *asJSON:
		_ = json.NewEncoder(os.Stdout).Encode(map[string]string{"addr": ln.Addr().String(), "token": srv.Token(), "version": app.Version})
		go func() {
			_, _ = io.Copy(io.Discard, os.Stdin)
			stop()
		}()
	case *serve:
		fmt.Printf("Macron engine on %s (token %s)\n", ln.Addr(), srv.Token())
	default:
		writeLock(address)
		defer removeLock(address)
		fmt.Println("Macron desktop:", address)
		if !*noOpen {
			if showWindow(ctx, address) {
				stop()
			} else if err := openAppBrowser(address); err != nil {
				fmt.Fprintln(os.Stderr, "open it in your browser:", address)
			}
		}
	}
	<-ctx.Done()
	srv.Close()
	sctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = hs.Shutdown(sctx)
	host.mu.Lock()
	terms := make([]*terminal, 0, len(host.sessions))
	for _, t := range host.sessions {
		terms = append(terms, t)
	}
	host.mu.Unlock()
	for _, t := range terms {
		w.app.Machine.StopShell(t.session)
	}
	if w.app != nil && w.app.Registry != nil {
		w.app.Registry.CloseAllBrowsers()
	}
	tidyDone := make(chan struct{})
	go func() {
		for _, t := range terms {
			t.tidy.Wait()
		}
		close(tidyDone)
	}()
	select {
	case <-tidyDone:
	case <-time.After(10 * time.Second):
	}
	return 0
}
