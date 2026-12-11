package desk

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"
)

type mpTestHost struct {
	Host
	dir         string
	plugins     []Plugin
	removedKeys []string
	connectors  map[string]string
}

func (h *mpTestHost) DataDir() string        { return h.dir }
func (h *mpTestHost) Projects() []string     { return nil }
func (h *mpTestHost) DefaultProject() string { return "" }
func (h *mpTestHost) Servers() []ServerSpec  { return nil }
func (h *mpTestHost) Info() Info             { return Info{Version: "test"} }
func (h *mpTestHost) Plugins() []Plugin      { return append([]Plugin(nil), h.plugins...) }

func (h *mpTestHost) AddMCP(name, target string, _ []string, env map[string]string) (Plugin, error) {
	if strings.Contains(target, "fail") || env["Authorization"] == "Bearer bad" {
		p := Plugin{
			Key:       "@" + name,
			Name:      name,
			Kind:      "mcp",
			Source:    "panel",
			Target:    target,
			Enabled:   true,
			Status:    "error",
			Error:     "HTTP 401 unauthorized",
			Removable: true,
		}
		h.plugins = append(h.plugins, p)
		return p, nil
	}
	p := Plugin{
		Key:       "@" + name,
		Name:      name,
		Kind:      "mcp",
		Source:    "panel",
		Target:    target,
		Enabled:   true,
		Status:    "ready",
		Removable: true,
		Tools:     []string{"linear_list_issues", "linear_create_issue"},
	}
	h.plugins = append(h.plugins, p)
	return p, nil
}

func (h *mpTestHost) SetPluginEnabled(key string, on bool) (Plugin, error) {
	for i := range h.plugins {
		if h.plugins[i].Key == key {
			h.plugins[i].Enabled = on
			return h.plugins[i], nil
		}
	}
	return Plugin{}, http.ErrMissingFile
}

func (h *mpTestHost) RemovePlugin(key string) error {
	h.removedKeys = append(h.removedKeys, key)
	out := h.plugins[:0]
	for _, p := range h.plugins {
		if p.Key != key {
			out = append(out, p)
		}
	}
	h.plugins = out
	return nil
}

func (h *mpTestHost) Connectors() []MarketplaceConnectorState {
	return []MarketplaceConnectorState{
		{
			ID:     "github",
			Ready:  h.connectors["GITHUB_TOKEN"] != "",
			Fields: []MarketplaceConnectorField{{Key: "GITHUB_TOKEN", Secret: true, Set: h.connectors["GITHUB_TOKEN"] != ""}},
		},
	}
}

func (h *mpTestHost) SaveConnectorValues(values map[string]string) error {
	if h.connectors == nil {
		h.connectors = map[string]string{}
	}
	for k, v := range values {
		if v == "" {
			delete(h.connectors, k)
		} else {
			h.connectors[k] = v
		}
	}
	return nil
}

func (h *mpTestHost) TestConnector(_ context.Context, _, _ string) (string, error) {
	if h.connectors["GITHUB_TOKEN"] == "" {
		return "", http.ErrNoCookie
	}
	return "github: authenticated", nil
}

func TestMarketplaceCatalogTryPostURLAndCounts(t *testing.T) {
	cat := loadMarketplaceCatalog()
	if len(cat.Apps) < 250 {
		t.Fatalf("expected >= 250 marketplace apps, got %d", len(cat.Apps))
	}
	if u := marketplaceIconURLs["trypost"]; u != "https://app.trypost.it/images/integrations/openbot.png" {
		t.Fatalf("unexpected trypost icon URL: %q", u)
	}
}

func TestMarketplaceIconCacheFallbackAndSSRF(t *testing.T) {
	if isPublicIconIP(netip.MustParseAddr("127.0.0.1")) {
		t.Fatal("expected loopback IP to be rejected")
	}
	if isPublicIconIP(netip.MustParseAddr("10.0.0.5")) {
		t.Fatal("expected RFC1918 IP to be rejected")
	}
	if !isPublicIconIP(netip.MustParseAddr("1.1.1.1")) {
		t.Fatal("expected public IP to be allowed")
	}
	cands := iconCandidateURLs("https://hex.tech/favicon.ico")
	if len(cands) < 3 {
		t.Fatalf("expected fallback icon candidates, got %v", cands)
	}
	if cands[1] != "https://www.google.com/s2/favicons?domain=hex.tech&sz=128" {
		t.Fatalf("expected google s2 fallback second, got %v", cands)
	}
}

func TestMarketplaceOAuthCallbackStatusAndRefresh(t *testing.T) {
	tokenServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = r.ParseForm()
		grant := r.FormValue("grant_type")
		w.Header().Set("Content-Type", "application/json")
		if grant == "refresh_token" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"access_token":  "refreshed-tok-2",
				"refresh_token": "ref-tok-2",
				"expires_in":    3600,
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"access_token":  "tok-1",
			"refresh_token": "ref-tok-1",
			"expires_in":    3600,
		})
	}))
	defer tokenServer.Close()

	h := &mpTestHost{dir: t.TempDir()}
	srv := New(h)
	defer srv.Close()

	state := "test-state-123"
	srv.mpOAuth.put(&pendingOAuthSession{
		AppSlug:       "linear",
		AppName:       "Linear",
		ServerURL:     "https://mcp.linear.app/mcp",
		ResourceURL:   "https://mcp.linear.app/mcp",
		State:         state,
		CodeVerifier:  "verifier-abc",
		ClientID:      "cid-1",
		RedirectURI:   "http://127.0.0.1:41361/api/marketplace/oauth/callback",
		TokenEndpoint: tokenServer.URL,
		ExpiresAt:     time.Now().Add(5 * time.Minute),
	})

	req := httptest.NewRequest(http.MethodGet, "/api/marketplace/oauth/callback?state="+state+"&code=auth-code-1", nil)
	rec := httptest.NewRecorder()
	srv.marketplaceOAuthCallbackAPI(rec, req)
	if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Linear connected") {
		t.Fatalf("unexpected callback status=%d body=%s", rec.Code, rec.Body.String())
	}

	sreq := httptest.NewRequest(http.MethodGet, "/api/marketplace/apps/linear/oauth/status?state="+state, nil)
	sreq.SetPathValue("id", "linear")
	srec := httptest.NewRecorder()
	srv.marketplaceOAuthStatusAPI(srec, sreq)
	if srec.Code != http.StatusOK {
		t.Fatalf("expected 200 status poll, got %d", srec.Code)
	}
	var statusBody struct {
		Status    string   `json:"status"`
		PluginKey string   `json:"pluginKey"`
		Tools     []string `json:"tools"`
	}
	if err := json.Unmarshal(srec.Body.Bytes(), &statusBody); err != nil {
		t.Fatal(err)
	}
	if statusBody.Status != "done" || statusBody.PluginKey != "@linear" || len(statusBody.Tools) != 2 {
		t.Fatalf("unexpected oauth status payload: %+v", statusBody)
	}

	if !srv.tryRefreshStoredOAuth(context.Background(), "linear") {
		t.Fatal("expected stored OAuth refresh to succeed")
	}
}

func TestMarketplaceConnectRollbackOnFailedTest(t *testing.T) {
	h := &mpTestHost{dir: t.TempDir()}
	srv := New(h)
	defer srv.Close()

	body := strings.NewReader(`{"mode":"mcp","name":"badmcp","target":"https://fail.example/mcp","test":true}`)
	req := httptest.NewRequest(http.MethodPost, "/api/marketplace/apps/badmcp/connect", body)
	req.SetPathValue("id", "badmcp")
	rec := httptest.NewRecorder()
	srv.marketplaceConnectAppAPI(rec, req)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 rollback on failed MCP test, got %d (%s)", rec.Code, rec.Body.String())
	}
	if len(h.plugins) != 0 || len(h.removedKeys) != 1 {
		t.Fatalf("expected plugin rollback, plugins=%v removed=%v", h.plugins, h.removedKeys)
	}
}
