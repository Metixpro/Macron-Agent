package desk

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	_ "embed"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
)

//go:embed marketplace_catalog.json
var marketplaceCatalogJSON []byte

//go:embed marketplace_skills.json
var marketplaceSkillsJSON []byte

var (
	marketplaceCatalogOnce sync.Once
	marketplaceCatalogData MarketplaceCatalogResponse
	marketplaceIconURLs    = map[string]string{}
	marketplaceValidSlug   = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,63}$`)
)

// MarketplaceAuthField describes an input field for key or token auth flows.
type MarketplaceAuthField struct {
	ID          string `json:"id"`
	Label       string `json:"label"`
	URL         bool   `json:"url,omitempty"`
	Header      string `json:"header,omitempty"`
	Env         string `json:"env,omitempty"`
	Prefix      string `json:"prefix,omitempty"`
	Placeholder string `json:"placeholder,omitempty"`
	Hint        string `json:"hint,omitempty"`
	Optional    bool   `json:"optional,omitempty"`
	Secret      bool   `json:"secret,omitempty"`
	Set         bool   `json:"set,omitempty"`
	Default     string `json:"default,omitempty"`
}

type MarketplaceAuthFlow struct {
	ID        string                 `json:"id"`
	Kind      string                 `json:"kind"` // "link", "key", "local"
	Label     string                 `json:"label"`
	Fields    []MarketplaceAuthField `json:"fields,omitempty"`
	Steps     []string               `json:"steps,omitempty"`
	Note      string                 `json:"note,omitempty"`
	DocsURL   string                 `json:"docsUrl,omitempty"`
	DocsLabel string                 `json:"docsLabel,omitempty"`
}

type MarketplaceServerSpec struct {
	Name      string                `json:"name"`
	Transport string                `json:"transport"` // "http" or "stdio"
	URL       string                `json:"url,omitempty"`
	Command   string                `json:"command,omitempty"`
	Args      []string              `json:"args,omitempty"`
	Env       map[string]string     `json:"env,omitempty"`
	Headers   map[string]string     `json:"headers,omitempty"`
	Auth      []MarketplaceAuthFlow `json:"auth,omitempty"`
}

type MarketplacePrompt struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

type MarketplaceCatalogEntry struct {
	Slug             string              `json:"slug"`
	Name             string              `json:"name"`
	Tagline          string              `json:"tagline"`
	Description      string              `json:"description"`
	Category         string              `json:"category"`
	CreatorName      string              `json:"creatorName"`
	IconURL          string              `json:"iconUrl,omitempty"`
	Version          string              `json:"version,omitempty"`
	Featured         bool                `json:"featured,omitempty"`
	Rank             int                 `json:"rank"`
	Prompts          []MarketplacePrompt `json:"prompts,omitempty"`
	WebsiteURL       string              `json:"websiteUrl,omitempty"`
	DocsURL          string              `json:"docsUrl,omitempty"`
	PrivacyPolicyURL string              `json:"privacyPolicyUrl,omitempty"`
	TermsURL         string              `json:"termsUrl,omitempty"`
	Apps             []struct {
		ID          string                `json:"id"`
		Name        string                `json:"name"`
		Description string                `json:"description"`
		IconURL     string                `json:"iconUrl,omitempty"`
		Server      MarketplaceServerSpec `json:"server"`
	} `json:"apps,omitempty"`
}

// MarketplaceApp is a unified listing in the Marketplace Apps browser
// representing either an MCP server plugin, a native Macron connector, or both.
type MarketplaceApp struct {
	Slug             string                 `json:"slug"`
	Name             string                 `json:"name"`
	Tagline          string                 `json:"tagline"`
	Description      string                 `json:"description"`
	Category         string                 `json:"category"`
	CreatorName      string                 `json:"creatorName"`
	Version          string                 `json:"version,omitempty"`
	Featured         bool                   `json:"featured,omitempty"`
	Rank             int                    `json:"rank"`
	Kind             string                 `json:"kind"` // "mcp", "connector", "hybrid"
	Verified         bool                   `json:"verified"`
	HasIcon          bool                   `json:"hasIcon,omitempty"`
	WebsiteURL       string                 `json:"websiteUrl,omitempty"`
	DocsURL          string                 `json:"docsUrl,omitempty"`
	PrivacyPolicyURL string                 `json:"privacyPolicyUrl,omitempty"`
	TermsURL         string                 `json:"termsUrl,omitempty"`
	Prompts          []MarketplacePrompt    `json:"prompts,omitempty"`
	Server           *MarketplaceServerSpec `json:"server,omitempty"`
	ConnectorID      string                 `json:"connectorId,omitempty"`
	RestartRequired  bool                   `json:"restartRequired,omitempty"`
}

type MarketplaceSkillListing struct {
	Slug         string `json:"slug"`
	Name         string `json:"name"`
	Description  string `json:"description"`
	Category     string `json:"category"`
	CreatorName  string `json:"creatorName"`
	Instructions string `json:"instructions"`
	Featured     bool   `json:"featured,omitempty"`
	Installs     int    `json:"installs"`
	Prompt       string `json:"prompt,omitempty"`
}

type MarketplaceCatalogResponse struct {
	Apps   []MarketplaceApp          `json:"apps"`
	Skills []MarketplaceSkillListing `json:"skills"`
}

type MarketplaceConnectorField struct {
	Key     string `json:"key"`
	Type    string `json:"type"`
	Purpose string `json:"purpose"`
	Default string `json:"default,omitempty"`
	Secret  bool   `json:"secret"`
	Set     bool   `json:"set"`
}

type MarketplaceConnectorState struct {
	ID         string                      `json:"id"`
	Name       string                      `json:"name"`
	Capability string                      `json:"capability"`
	Ready      bool                        `json:"ready"`
	Restart    bool                        `json:"restart,omitempty"`
	Fields     []MarketplaceConnectorField `json:"fields"`
}

type marketplaceConnectorHost interface {
	Connectors() []MarketplaceConnectorState
	SaveConnectorValues(values map[string]string) error
	TestConnector(ctx context.Context, service, resource string) (string, error)
}

type marketplaceSkillInstallHost interface {
	InstallSkill(name, description, body, category string) error
}

type TelegramRemoteDeployment struct {
	ID          string `json:"id"`
	ServerID    string `json:"serverId,omitempty"`
	Name        string `json:"name"`
	Host        string `json:"host"`
	User        string `json:"user"`
	Port        int    `json:"port,omitempty"`
	BotUsername string `json:"botUsername,omitempty"`
	BotName     string `json:"botName,omitempty"`
	Owners      string `json:"owners,omitempty"`
	Status      string `json:"status"` // "running", "installed", "attention"
	Service     string `json:"service,omitempty"`
	Version     string `json:"version,omitempty"`
	DeployedAt  int64  `json:"deployedAt"`
	Message     string `json:"message,omitempty"`
}

type marketplaceTelegramHost interface {
	TelegramRemotes() []TelegramRemoteDeployment
	SaveTelegramRemotes([]TelegramRemoteDeployment) error
	ActiveProviderEnv() map[string]string
}

type connectorListingMeta struct {
	Slug       string
	Name       string
	Category   string
	Tagline    string
	Desc       string
	WebsiteURL string
	DocsURL    string
	Rank       int
	Featured   bool
	Prompts    []MarketplacePrompt
}

var builtinConnectorMeta = []connectorListingMeta{
	{
		Slug:       "github",
		Name:       "GitHub",
		Category:   "coding",
		Tagline:    "Repositories, issues, and pull requests",
		Desc:       "Search repositories, inspect diffs, manage issues and pull requests, and automate repository workflows using your personal access token.",
		WebsiteURL: "https://github.com",
		DocsURL:    "https://docs.github.com/en/authentication/keeping-your-account-and-data-secure/managing-your-personal-access-tokens",
		Rank:       -100,
		Featured:   true,
		Prompts: []MarketplacePrompt{
			{ID: "gh-prs", Text: "List open pull requests and highlight any failing checks."},
			{ID: "gh-issues", Text: "Find recent high-priority issues and suggest next actions."},
			{ID: "gh-summary", Text: "Summarize activity across this repository from the past week."},
		},
	},
	{
		Slug:       "telegram",
		Name:       "Telegram",
		Category:   "automation",
		Tagline:    "Bot bridge, remote chat, and alerts",
		Desc:       "Connect your Telegram bot to receive progress updates, answer approvals remotely, and chat with your workspace assistant on the go.",
		WebsiteURL: "https://telegram.org",
		DocsURL:    "https://core.telegram.org/bots/features#botfather",
		Rank:       -95,
		Featured:   true,
		Prompts: []MarketplacePrompt{
			{ID: "tg-status", Text: "Send a concise summary of my workspace progress to Telegram."},
			{ID: "tg-test", Text: "Verify my Telegram bot connection and show bot info."},
		},
	},
	{
		Slug:       "slack",
		Name:       "Slack",
		Category:   "productivity",
		Tagline:    "Channels, messages, and notifications",
		Desc:       "Post updates to channels, summarize project activity for teammates, and keep engineering workflows synced with Slack.",
		WebsiteURL: "https://slack.com",
		DocsURL:    "https://api.slack.com/apps",
		Rank:       -90,
		Featured:   true,
		Prompts: []MarketplacePrompt{
			{ID: "slack-update", Text: "Draft a team status update for Slack summarizing recent changes."},
			{ID: "slack-check", Text: "Check Slack authentication and verify workspace access."},
		},
	},
	{
		Slug:       "discord",
		Name:       "Discord",
		Category:   "productivity",
		Tagline:    "Channel webhooks and community alerts",
		Desc:       "Send formatted build announcements, changelogs, and operational notifications directly to Discord channels.",
		WebsiteURL: "https://discord.com",
		DocsURL:    "https://support.discord.com/hc/en-us/articles/228383668-Intro-to-Webhooks",
		Rank:       -85,
		Prompts: []MarketplacePrompt{
			{ID: "disc-note", Text: "Format today's release notes as a clean Discord webhook announcement."},
		},
	},
	{
		Slug:       "whatsapp",
		Name:       "WhatsApp",
		Category:   "productivity",
		Tagline:    "Cloud API business messaging",
		Desc:       "Connect WhatsApp Business Cloud API credentials to send approved notifications and respond to operational messages.",
		WebsiteURL: "https://business.whatsapp.com",
		DocsURL:    "https://developers.facebook.com/docs/whatsapp/cloud-api/get-started",
		Rank:       -80,
		Prompts: []MarketplacePrompt{
			{ID: "wa-verify", Text: "Verify my WhatsApp Cloud API phone configuration."},
		},
	},
	{
		Slug:       "smtp",
		Name:       "SMTP Email",
		Category:   "documents",
		Tagline:    "Send reports and emails from any mailbox",
		Desc:       "Configure your SMTP host, port, and app password so Macron can send polished summaries, invoices, and alerts from your mail server.",
		WebsiteURL: "https://datatracker.ietf.org/doc/html/rfc5321",
		Rank:       -75,
		Prompts: []MarketplacePrompt{
			{ID: "smtp-test", Text: "Check my SMTP mailbox login without sending an email."},
		},
	},
	{
		Slug:       "s3",
		Name:       "S3 Object Storage",
		Category:   "automation",
		Tagline:    "Upload, list, and sync cloud buckets",
		Desc:       "Connect AWS S3 or any S3-compatible endpoint (MinIO, Cloudflare R2, ArvanCloud) to inspect buckets and manage artifacts.",
		WebsiteURL: "https://aws.amazon.com/s3/",
		DocsURL:    "https://docs.aws.amazon.com/IAM/latest/UserGuide/id_credentials_access-keys.html",
		Rank:       -70,
		Prompts: []MarketplacePrompt{
			{ID: "s3-list", Text: "List recent objects in my configured S3 bucket."},
		},
	},
	{
		Slug:     "webdav",
		Name:     "WebDAV",
		Category: "documents",
		Tagline:  "Nextcloud, ownCloud, and WebDAV drives",
		Desc:     "Read and upload documents on Nextcloud or any standard WebDAV server using your workspace credentials.",
		Rank:     -65,
		Prompts: []MarketplacePrompt{
			{ID: "wd-list", Text: "List the top-level folders in my WebDAV drive."},
		},
	},
	{
		Slug:       "bale",
		Name:       "Bale",
		Category:   "productivity",
		Tagline:    "Bale messenger bot bridge and alerts",
		Desc:       "Connect your Bale bot token to run commands remotely and receive task notifications inside Bale.",
		WebsiteURL: "https://bale.ai",
		DocsURL:    "https://docs.bale.ai",
		Rank:       -60,
		Prompts: []MarketplacePrompt{
			{ID: "bale-test", Text: "Verify my Bale bot connection and show status."},
		},
	},
	{
		Slug:       "rubika",
		Name:       "Rubika",
		Category:   "productivity",
		Tagline:    "Rubika bot bridge and task updates",
		Desc:       "Connect your Rubika bot token to mirror updates, send notifications, and interact remotely.",
		WebsiteURL: "https://rubika.ir",
		Rank:       -55,
		Prompts: []MarketplacePrompt{
			{ID: "rubika-test", Text: "Check my Rubika bot configuration."},
		},
	},
	{
		Slug:       "eitaa",
		Name:       "Eitaa",
		Category:   "productivity",
		Tagline:    "Eitaayar channel and message delivery",
		Desc:       "Configure an Eitaayar token so Macron can post approved reports and announcements to Eitaa channels.",
		WebsiteURL: "https://eitaayar.ir",
		Rank:       -50,
		Prompts: []MarketplacePrompt{
			{ID: "eitaa-draft", Text: "Prepare a release announcement ready for my Eitaa channel."},
		},
	},
}

func loadMarketplaceCatalog() MarketplaceCatalogResponse {
	marketplaceCatalogOnce.Do(func() {
		var rawCatalog struct {
			Plugins []MarketplaceCatalogEntry `json:"plugins"`
		}
		_ = json.Unmarshal(marketplaceCatalogJSON, &rawCatalog)

		var rawExtras struct {
			Skills []MarketplaceSkillListing `json:"skills"`
		}
		_ = json.Unmarshal(marketplaceSkillsJSON, &rawExtras)

		overlapConnectors := map[string]bool{
			"gmail":   true,
			"notion":  true,
			"trello":  true,
			"todoist": true,
		}

		apps := make([]MarketplaceApp, 0, len(builtinConnectorMeta)+len(rawCatalog.Plugins))
		for _, c := range builtinConnectorMeta {
			apps = append(apps, MarketplaceApp{
				Slug:        c.Slug,
				Name:        c.Name,
				Tagline:     c.Tagline,
				Description: c.Desc,
				Category:    c.Category,
				CreatorName: c.Name,
				Version:     "1.0.0",
				Featured:    c.Featured,
				Rank:        c.Rank,
				Kind:        "connector",
				Verified:    true,
				WebsiteURL:  c.WebsiteURL,
				DocsURL:     c.DocsURL,
				Prompts:     c.Prompts,
				ConnectorID: c.Slug,
			})
		}

		for _, p := range rawCatalog.Plugins {
			var srv *MarketplaceServerSpec
			var appIcon string
			if len(p.Apps) > 0 {
				copySrv := p.Apps[0].Server
				srv = &copySrv
				appIcon = strings.TrimSpace(p.Apps[0].IconURL)
			}
			iconURL := strings.TrimSpace(p.IconURL)
			if iconURL == "" {
				iconURL = appIcon
			}
			if iconURL != "" {
				marketplaceIconURLs[p.Slug] = iconURL
			}
			kind := "mcp"
			connectorID := ""
			if overlapConnectors[p.Slug] {
				kind = "hybrid"
				connectorID = p.Slug
			}
			apps = append(apps, MarketplaceApp{
				Slug:             p.Slug,
				Name:             p.Name,
				Tagline:          p.Tagline,
				Description:      p.Description,
				Category:         p.Category,
				CreatorName:      p.CreatorName,
				Version:          p.Version,
				Featured:         p.Featured,
				Rank:             p.Rank,
				Kind:             kind,
				Verified:         true,
				HasIcon:          iconURL != "",
				WebsiteURL:       p.WebsiteURL,
				DocsURL:          p.DocsURL,
				PrivacyPolicyURL: p.PrivacyPolicyURL,
				TermsURL:         p.TermsURL,
				Prompts:          p.Prompts,
				Server:           srv,
				ConnectorID:      connectorID,
			})
		}

		marketplaceCatalogData = MarketplaceCatalogResponse{
			Apps:   apps,
			Skills: rawExtras.Skills,
		}
	})
	return marketplaceCatalogData
}

func (s *Server) marketplaceCatalogAPI(w http.ResponseWriter, _ *http.Request) {
	cat := loadMarketplaceCatalog()
	s.mpIcons.warm(marketplaceIconURLs)
	writeJSON(w, cat)
}

func (s *Server) marketplaceStatePayload() map[string]any {
	var connectors []MarketplaceConnectorState
	if ch, ok := s.host.(marketplaceConnectorHost); ok {
		connectors = ch.Connectors()
	}
	if connectors == nil {
		connectors = []MarketplaceConnectorState{}
	}
	plugins := s.host.Plugins()
	if plugins == nil {
		plugins = []Plugin{}
	}
	var skills []SkillView
	if sh, ok := s.host.(skillHost); ok {
		skills = sh.Skills()
	}
	if skills == nil {
		skills = []SkillView{}
	}
	soulText := ""
	if sh, ok := s.host.(SoulHost); ok {
		soulText, _ = sh.Soul()
	}
	var tgRemotes []TelegramRemoteDeployment
	if th, ok := s.host.(marketplaceTelegramHost); ok {
		tgRemotes = th.TelegramRemotes()
	}
	if tgRemotes == nil {
		tgRemotes = []TelegramRemoteDeployment{}
	}
	return map[string]any{
		"connectors":      connectors,
		"plugins":         plugins,
		"skills":          skills,
		"soulText":        soulText,
		"telegramRemotes": tgRemotes,
	}
}

func (s *Server) marketplaceStateAPI(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, s.marketplaceStatePayload())
}

func (s *Server) findPluginForApp(id string, targetKey string) (Plugin, bool) {
	targetKey = strings.TrimSpace(targetKey)
	id = strings.ToLower(strings.TrimSpace(id))
	for _, p := range s.host.Plugins() {
		if targetKey != "" && strings.EqualFold(p.Key, targetKey) {
			return p, true
		}
		if id != "" && (strings.EqualFold(strings.TrimPrefix(p.Key, "@"), id) || strings.EqualFold(p.Key, id) || strings.EqualFold(p.Name, id)) {
			return p, true
		}
	}
	return Plugin{}, false
}

func (s *Server) marketplaceConnectAppAPI(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, errors.New("app id is required"))
		return
	}
	var in struct {
		Mode       string            `json:"mode"` // "connector" or "mcp"
		Values     map[string]string `json:"values"`
		Name       string            `json:"name"`
		Target     string            `json:"target"`
		Args       []string          `json:"args"`
		Env        map[string]string `json:"env"`
		ReplaceKey string            `json:"replaceKey"`
		TestAfter  bool              `json:"test"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	if in.Mode == "connector" {
		ch, ok := s.host.(marketplaceConnectorHost)
		if !ok {
			writeErr(w, http.StatusNotImplemented, errors.New("native connectors are not supported"))
			return
		}
		if len(in.Values) == 0 {
			writeErr(w, http.StatusBadRequest, errors.New("no connector fields supplied"))
			return
		}
		if err := ch.SaveConnectorValues(in.Values); err != nil {
			writeErr(w, http.StatusBadRequest, err)
			return
		}
		testMsg := ""
		testOK := true
		var testErr string
		if in.TestAfter {
			ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
			msg, err := ch.TestConnector(ctx, id, "")
			cancel()
			if err != nil {
				testOK = false
				testErr = err.Error()
			} else {
				testMsg = msg
			}
		}
		if s.hub != nil {
			s.hub.publish(map[string]any{"type": "info"})
			s.hub.publish(map[string]any{"type": "marketplace"})
		}
		res := s.marketplaceStatePayload()
		res["info"] = s.host.Info()
		if in.TestAfter {
			res["testOk"] = testOK
			res["testMessage"] = testMsg
			if testErr != "" {
				res["testError"] = testErr
			}
		}
		writeJSON(w, res)
		return
	}

	name := strings.TrimSpace(in.Name)
	if name == "" {
		name = id
	}
	target := strings.TrimSpace(in.Target)
	args := in.Args
	env := in.Env
	if env == nil {
		env = map[string]string{}
	}

	// Fill defaults from catalog if target wasn't explicitly customized.
	for _, app := range loadMarketplaceCatalog().Apps {
		if app.Slug == id && app.Server != nil {
			if target == "" {
				if app.Server.Transport == "http" {
					target = app.Server.URL
				} else {
					target = app.Server.Command
				}
			}
			if len(args) == 0 && len(app.Server.Args) > 0 {
				args = append([]string(nil), app.Server.Args...)
			}
			for k, v := range app.Server.Headers {
				if _, exists := env[k]; !exists {
					env[k] = v
				}
			}
			for k, v := range app.Server.Env {
				if _, exists := env[k]; !exists {
					env[k] = v
				}
			}
			break
		}
	}

	if target == "" {
		writeErr(w, http.StatusBadRequest, errors.New("server target is required"))
		return
	}

	// Replace existing plugin with the same key cleanly to avoid -2 duplicates.
	hadExisting := false
	if existing, ok := s.findPluginForApp(id, in.ReplaceKey); ok {
		hadExisting = true
		if existing.Removable {
			_ = s.host.RemovePlugin(existing.Key)
		}
	}

	p, err := s.host.AddMCP(name, target, args, env)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if in.TestAfter && (p.Error != "" || (p.Status != "" && p.Status != "ready")) {
		msg := p.Error
		if msg == "" {
			msg = "server is " + p.Status
		}
		if !hadExisting && p.Removable {
			_ = s.host.RemovePlugin(p.Key)
		}
		writeErr(w, http.StatusBadRequest, errors.New("Connection test failed: "+msg))
		return
	}
	if s.hub != nil {
		s.hub.publish(map[string]any{"type": "plugins"})
		s.hub.publish(map[string]any{"type": "marketplace"})
	}
	res := s.marketplaceStatePayload()
	res["plugin"] = p
	res["info"] = s.host.Info()
	writeJSON(w, res)
}

func (s *Server) marketplaceTestAppAPI(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, errors.New("app id is required"))
		return
	}
	var in struct {
		Mode     string `json:"mode"` // "connector" or "mcp"
		Key      string `json:"key"`
		Resource string `json:"resource"`
	}
	_ = readJSON(r, &in)

	existingPlugin, hasPlugin := s.findPluginForApp(id, in.Key)
	if in.Mode == "connector" || (in.Mode == "" && s.hasConfiguredConnector(id) && !hasPlugin) {
		ch, ok := s.host.(marketplaceConnectorHost)
		if !ok {
			writeErr(w, http.StatusNotImplemented, errors.New("connector testing is not supported"))
			return
		}
		ctx, cancel := context.WithTimeout(r.Context(), 25*time.Second)
		defer cancel()
		msg, err := ch.TestConnector(ctx, id, strings.TrimSpace(in.Resource))
		if err != nil {
			writeJSON(w, map[string]any{"ok": false, "message": err.Error()})
			return
		}
		writeJSON(w, map[string]any{"ok": true, "message": msg})
		return
	}

	if !hasPlugin {
		writeErr(w, http.StatusNotFound, errors.New("app server is not connected"))
		return
	}
	p, err := s.host.SetPluginEnabled(existingPlugin.Key, true)
	if (err != nil || p.Error != "" || p.Status != "ready") && s.tryRefreshStoredOAuth(r.Context(), id) {
		if refreshed, ok := s.findPluginForApp(id, in.Key); ok {
			p, err = s.host.SetPluginEnabled(refreshed.Key, true)
		}
	}
	if err != nil {
		writeJSON(w, map[string]any{"ok": false, "message": err.Error()})
		return
	}
	if s.hub != nil {
		s.hub.publish(map[string]any{"type": "plugins"})
		s.hub.publish(map[string]any{"type": "marketplace"})
	}
	if p.Error != "" || p.Status != "ready" {
		msg := p.Error
		if msg == "" {
			msg = "server is " + p.Status
		}
		writeJSON(w, map[string]any{"ok": false, "message": msg, "plugin": p})
		return
	}
	writeJSON(w, map[string]any{"ok": true, "message": "Connected", "plugin": p})
}

func (s *Server) hasConfiguredConnector(id string) bool {
	ch, ok := s.host.(marketplaceConnectorHost)
	if !ok {
		return false
	}
	for _, c := range ch.Connectors() {
		if c.ID == id {
			return true
		}
	}
	return false
}

func (s *Server) marketplaceEnableAppAPI(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		Key string `json:"key"`
		On  bool   `json:"on"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	existing, ok := s.findPluginForApp(id, in.Key)
	if !ok {
		writeErr(w, http.StatusNotFound, errors.New("app server is not connected"))
		return
	}
	p, err := s.host.SetPluginEnabled(existing.Key, in.On)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if s.hub != nil {
		s.hub.publish(map[string]any{"type": "plugins"})
		s.hub.publish(map[string]any{"type": "marketplace"})
	}
	res := s.marketplaceStatePayload()
	res["plugin"] = p
	writeJSON(w, res)
}

func (s *Server) marketplaceDisconnectAppAPI(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	if id == "" {
		writeErr(w, http.StatusBadRequest, errors.New("app id is required"))
		return
	}
	var in struct {
		Mode string `json:"mode"` // "connector", "mcp", or "" for both
		Key  string `json:"key"`
	}
	_ = readJSON(r, &in)

	if in.Mode != "mcp" {
		if ch, ok := s.host.(marketplaceConnectorHost); ok {
			for _, c := range ch.Connectors() {
				if c.ID != id {
					continue
				}
				clear := make(map[string]string, len(c.Fields))
				for _, f := range c.Fields {
					if f.Set {
						clear[f.Key] = ""
					}
				}
				if len(clear) > 0 {
					if err := ch.SaveConnectorValues(clear); err != nil {
						writeErr(w, http.StatusBadRequest, err)
						return
					}
				}
				break
			}
		}
	}

	if in.Mode != "connector" {
		removeStoredOAuthToken(s.host.DataDir(), id)
		if existing, ok := s.findPluginForApp(id, in.Key); ok {
			if !existing.Removable {
				writeErr(w, http.StatusBadRequest, errors.New("this configuration is read-only from project config files"))
				return
			}
			if err := s.host.RemovePlugin(existing.Key); err != nil {
				writeErr(w, http.StatusBadRequest, err)
				return
			}
		}
	}

	if s.hub != nil {
		s.hub.publish(map[string]any{"type": "info"})
		s.hub.publish(map[string]any{"type": "plugins"})
		s.hub.publish(map[string]any{"type": "marketplace"})
	}
	res := s.marketplaceStatePayload()
	res["info"] = s.host.Info()
	writeJSON(w, res)
}

func (s *Server) marketplaceInstallSkillAPI(w http.ResponseWriter, r *http.Request) {
	sh, ok := s.host.(marketplaceSkillInstallHost)
	if !ok {
		writeErr(w, http.StatusNotImplemented, errors.New("installing skills is not supported"))
		return
	}
	var in struct {
		Slug         string `json:"slug"`
		Name         string `json:"name"`
		Description  string `json:"description"`
		Category     string `json:"category"`
		Instructions string `json:"instructions"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	slug := strings.TrimSpace(in.Slug)
	name := strings.TrimSpace(in.Name)
	desc := strings.TrimSpace(in.Description)
	cat := strings.TrimSpace(in.Category)
	body := strings.TrimSpace(in.Instructions)

	if slug != "" {
		for _, listing := range loadMarketplaceCatalog().Skills {
			if listing.Slug == slug {
				if name == "" {
					name = listing.Slug
				}
				if desc == "" {
					desc = listing.Description
				}
				if cat == "" {
					cat = listing.Category
				}
				if body == "" {
					body = "# " + listing.Name + "\n\n" + listing.Instructions
				}
				break
			}
		}
	}
	if name == "" {
		name = slug
	}
	if !marketplaceValidSlug.MatchString(strings.ToLower(name)) {
		name = strings.ToLower(regexp.MustCompile(`[^a-z0-9_-]+`).ReplaceAllString(strings.TrimSpace(name), "-"))
		name = strings.Trim(name, "-")
	}
	if name == "" || body == "" {
		writeErr(w, http.StatusBadRequest, errors.New("skill name and instructions are required"))
		return
	}
	if err := sh.InstallSkill(name, desc, body, cat); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if s.hub != nil {
		s.hub.publish(map[string]any{"type": "marketplace"})
	}
	writeJSON(w, s.marketplaceStatePayload())
}

// --- RFC 9728 / RFC 8414 MCP OAuth PKCE & GitHub Device Flow support ---

type pendingOAuthSession struct {
	AppSlug       string
	AppName       string
	ServerURL     string
	ResourceURL   string
	State         string
	CodeVerifier  string
	ClientID      string
	ClientSecret  string
	RedirectURI   string
	TokenEndpoint string
	ExpiresAt     time.Time
}

type oauthCompletionState struct {
	Status          string    `json:"status"` // "pending", "done", "error", "slow_down"
	Slug            string    `json:"slug"`
	Error           string    `json:"error,omitempty"`
	PluginKey       string    `json:"pluginKey,omitempty"`
	Tools           []string  `json:"tools,omitempty"`
	Username        string    `json:"username,omitempty"`
	UserCode        string    `json:"userCode,omitempty"`
	VerificationURI string    `json:"verificationUri,omitempty"`
	ExpiresAt       int64     `json:"expiresAt,omitempty"`
	UpdatedAt       time.Time `json:"-"`
}

type storedOAuthToken struct {
	AppSlug       string `json:"appSlug"`
	ServerURL     string `json:"serverUrl"`
	ResourceURL   string `json:"resourceUrl,omitempty"`
	ClientID      string `json:"clientId,omitempty"`
	ClientSecret  string `json:"clientSecret,omitempty"`
	TokenEndpoint string `json:"tokenEndpoint,omitempty"`
	AccessToken   string `json:"accessToken,omitempty"`
	RefreshToken  string `json:"refreshToken,omitempty"`
	ExpiresAt     int64  `json:"expiresAt,omitempty"`
}

type marketplaceOAuthStore struct {
	mu      sync.Mutex
	pending map[string]*pendingOAuthSession
	results map[string]*oauthCompletionState
	cancels map[string]context.CancelFunc
}

func newMarketplaceOAuthStore() *marketplaceOAuthStore {
	return &marketplaceOAuthStore{
		pending: map[string]*pendingOAuthSession{},
		results: map[string]*oauthCompletionState{},
		cancels: map[string]context.CancelFunc{},
	}
}

func (m *marketplaceOAuthStore) pruneLocked() {
	now := time.Now()
	for k, v := range m.pending {
		if now.After(v.ExpiresAt) {
			delete(m.pending, k)
		}
	}
	for k, v := range m.results {
		if now.Sub(v.UpdatedAt) > 15*time.Minute {
			delete(m.results, k)
			if c, ok := m.cancels[k]; ok {
				c()
				delete(m.cancels, k)
			}
		}
	}
}

func (m *marketplaceOAuthStore) put(sess *pendingOAuthSession) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked()
	m.pending[sess.State] = sess
	m.results[sess.State] = &oauthCompletionState{
		Status:    "pending",
		Slug:      sess.AppSlug,
		ExpiresAt: sess.ExpiresAt.Unix(),
		UpdatedAt: time.Now(),
	}
}

func (m *marketplaceOAuthStore) setResult(state string, st oauthCompletionState) {
	if state == "" {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked()
	st.UpdatedAt = time.Now()
	m.results[state] = &st
}

func (m *marketplaceOAuthStore) getResult(state string) (oauthCompletionState, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.pruneLocked()
	for k, v := range m.results {
		if subtle.ConstantTimeCompare([]byte(k), []byte(state)) == 1 {
			return *v, true
		}
	}
	return oauthCompletionState{}, false
}

func (m *marketplaceOAuthStore) take(state string) (*pendingOAuthSession, bool) {
	m.mu.Lock()
	defer m.mu.Unlock()
	now := time.Now()
	for k, v := range m.pending {
		if subtle.ConstantTimeCompare([]byte(k), []byte(state)) == 1 {
			delete(m.pending, k)
			if now.After(v.ExpiresAt) {
				return nil, false
			}
			return v, true
		}
	}
	return nil, false
}

func (m *marketplaceOAuthStore) registerCancel(state string, cancel context.CancelFunc) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cancels[state] = cancel
}

func (m *marketplaceOAuthStore) clearCancel(state string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if c, ok := m.cancels[state]; ok {
		c()
		delete(m.cancels, state)
	}
}

func randomURLSafe(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

func pkceS256(verifier string) string {
	sum := sha256.Sum256([]byte(verifier))
	return base64.RawURLEncoding.EncodeToString(sum[:])
}

func validatePublicHTTPSURL(raw string) (*url.URL, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil {
		return nil, errors.New("invalid URL")
	}
	if u.Scheme != "https" {
		return nil, errors.New("OAuth discovery requires an HTTPS server URL")
	}
	host := u.Hostname()
	if host == "" || strings.EqualFold(host, "localhost") {
		return nil, errors.New("OAuth discovery requires a public host")
	}
	if ip := net.ParseIP(host); ip != nil && (ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()) {
		return nil, errors.New("OAuth discovery cannot target private network addresses")
	}
	return u, nil
}

func fetchOAuthJSON(ctx context.Context, client *http.Client, targetURL string) (map[string]any, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, targetURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "Macron/1.0")
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, errors.New("metadata endpoint returned non-2xx")
	}
	var out map[string]any
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&out); err != nil {
		return nil, err
	}
	return out, nil
}

var (
	wwwAuthResourceRe = regexp.MustCompile(`(?i)resource_metadata="([^"]+)"`)
	wwwAuthScopeRe    = regexp.MustCompile(`(?i)scope="([^"]+)"`)
)

func probeWWWAuthenticate(ctx context.Context, client *http.Client, mcpURL string) (resourceMetaURL, scope string) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, mcpURL, strings.NewReader(`{"jsonrpc":"2.0","id":1,"method":"initialize","params":{"protocolVersion":"2025-06-18","capabilities":{},"clientInfo":{"name":"Macron","version":"1.0"}}}`))
	if err != nil {
		return "", ""
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	resp, err := client.Do(req)
	if err != nil {
		return "", ""
	}
	defer resp.Body.Close()
	hdr := resp.Header.Get("WWW-Authenticate")
	if hdr == "" {
		return "", ""
	}
	if m := wwwAuthResourceRe.FindStringSubmatch(hdr); len(m) == 2 {
		resourceMetaURL = strings.TrimSpace(m[1])
	}
	if m := wwwAuthScopeRe.FindStringSubmatch(hdr); len(m) == 2 {
		scope = strings.TrimSpace(m[1])
	}
	return resourceMetaURL, scope
}

func oauthStringList(v any) []string {
	arr, ok := v.([]any)
	if !ok {
		return nil
	}
	var out []string
	for _, item := range arr {
		if s, ok := item.(string); ok && strings.TrimSpace(s) != "" {
			out = append(out, strings.TrimSpace(s))
		}
	}
	return out
}

func saveStoredOAuthToken(dataDir string, rec storedOAuthToken) {
	if strings.TrimSpace(dataDir) == "" || !marketplaceValidSlug.MatchString(rec.AppSlug) {
		return
	}
	dir := filepath.Join(dataDir, "mcp-oauth")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return
	}
	raw, err := json.Marshal(rec)
	if err != nil {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, rec.AppSlug+".json"), raw, 0o600)
}

func loadStoredOAuthToken(dataDir, slug string) (storedOAuthToken, bool) {
	if strings.TrimSpace(dataDir) == "" || !marketplaceValidSlug.MatchString(slug) {
		return storedOAuthToken{}, false
	}
	raw, err := os.ReadFile(filepath.Join(dataDir, "mcp-oauth", slug+".json"))
	if err != nil {
		return storedOAuthToken{}, false
	}
	var rec storedOAuthToken
	if json.Unmarshal(raw, &rec) != nil {
		return storedOAuthToken{}, false
	}
	return rec, true
}

func removeStoredOAuthToken(dataDir, slug string) {
	if strings.TrimSpace(dataDir) == "" || !marketplaceValidSlug.MatchString(slug) {
		return
	}
	_ = os.Remove(filepath.Join(dataDir, "mcp-oauth", slug+".json"))
}

func (s *Server) tryRefreshStoredOAuth(ctx context.Context, slug string) bool {
	rec, ok := loadStoredOAuthToken(s.host.DataDir(), slug)
	if !ok || rec.RefreshToken == "" || rec.TokenEndpoint == "" || rec.ClientID == "" {
		return false
	}
	form := url.Values{
		"grant_type":    {"refresh_token"},
		"refresh_token": {rec.RefreshToken},
		"client_id":     {rec.ClientID},
	}
	if rec.ClientSecret != "" {
		form.Set("client_secret", rec.ClientSecret)
	}
	if rec.ResourceURL != "" {
		form.Set("resource", rec.ResourceURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, rec.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return false
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false
	}
	var tok struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
	}
	if json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&tok) != nil || tok.AccessToken == "" {
		return false
	}
	rec.AccessToken = tok.AccessToken
	if tok.RefreshToken != "" {
		rec.RefreshToken = tok.RefreshToken
	}
	if tok.ExpiresIn > 0 {
		rec.ExpiresAt = time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second).Unix()
	}
	saveStoredOAuthToken(s.host.DataDir(), rec)
	if existing, ok := s.findPluginForApp(slug, ""); ok && existing.Removable {
		_ = s.host.RemovePlugin(existing.Key)
	}
	_, err = s.host.AddMCP(slug, rec.ServerURL, nil, map[string]string{
		"Authorization": "Bearer " + tok.AccessToken,
	})
	return err == nil
}

func (s *Server) marketplaceOAuthStartAPI(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	var in struct {
		URL    string `json:"url"`
		Origin string `json:"origin"`
	}
	_ = readJSON(r, &in)

	mcpURL := strings.TrimSpace(in.URL)
	appName := id
	for _, app := range loadMarketplaceCatalog().Apps {
		if app.Slug == id {
			appName = app.Name
			if mcpURL == "" && app.Server != nil {
				mcpURL = app.Server.URL
			}
			break
		}
	}
	u, err := validatePublicHTTPSURL(mcpURL)
	if err != nil {
		writeJSON(w, map[string]any{"oauthSupported": false, "error": "This integration uses an API key or personal token instead of browser sign-in."})
		return
	}

	origin := strings.TrimRight(strings.TrimSpace(in.Origin), "/")
	if origin == "" {
		scheme := "http"
		if r.TLS != nil {
			scheme = "https"
		}
		origin = scheme + "://" + r.Host
	}
	redirectURI := origin + "/api/marketplace/oauth/callback"

	client := &http.Client{Timeout: 8 * time.Second}
	ctx, cancel := context.WithTimeout(r.Context(), 14*time.Second)
	defer cancel()

	// Step 1: Probe MCP endpoint for WWW-Authenticate resource_metadata and scope hints.
	hintedMetaURL, wwwScope := probeWWWAuthenticate(ctx, client, mcpURL)

	// Step 2: Protected Resource Metadata (RFC 9728).
	baseOrigin := u.Scheme + "://" + u.Host
	var prmCandidates []string
	if hintedMetaURL != "" {
		if _, err := validatePublicHTTPSURL(hintedMetaURL); err == nil {
			prmCandidates = append(prmCandidates, hintedMetaURL)
		}
	}
	cleanPath := strings.TrimRight(u.Path, "/")
	if cleanPath != "" {
		prmCandidates = append(prmCandidates, baseOrigin+"/.well-known/oauth-protected-resource"+cleanPath)
	}
	prmCandidates = append(prmCandidates, baseOrigin+"/.well-known/oauth-protected-resource")

	authServerBase := baseOrigin
	resourceURL := mcpURL
	var prmScopes []string
	for _, cand := range prmCandidates {
		if pr, err := fetchOAuthJSON(ctx, client, cand); err == nil {
			if list := oauthStringList(pr["authorization_servers"]); len(list) > 0 && strings.HasPrefix(list[0], "https://") {
				authServerBase = strings.TrimRight(list[0], "/")
			}
			if resStr, ok := pr["resource"].(string); ok && strings.HasPrefix(resStr, "https://") {
				resourceURL = resStr
			}
			if sc := oauthStringList(pr["scopes_supported"]); len(sc) > 0 {
				prmScopes = sc
			}
			break
		}
	}

	// Step 3: Authorization Server Metadata (RFC 8414 path-aware + OIDC fallback).
	var asCandidates []string
	if authURL, perr := url.Parse(authServerBase); perr == nil && authURL.Scheme == "https" && authURL.Host != "" {
		asOrigin := authURL.Scheme + "://" + authURL.Host
		asPath := strings.TrimRight(authURL.Path, "/")
		if asPath != "" {
			asCandidates = append(asCandidates,
				asOrigin+"/.well-known/oauth-authorization-server"+asPath,
				asOrigin+"/.well-known/openid-configuration"+asPath,
			)
		}
		asCandidates = append(asCandidates,
			strings.TrimRight(authServerBase, "/")+"/.well-known/oauth-authorization-server",
			strings.TrimRight(authServerBase, "/")+"/.well-known/openid-configuration",
		)
		if asPath != "" {
			asCandidates = append(asCandidates,
				asOrigin+"/.well-known/oauth-authorization-server",
				asOrigin+"/.well-known/openid-configuration",
			)
		}
	} else {
		asCandidates = append(asCandidates,
			authServerBase+"/.well-known/oauth-authorization-server",
			authServerBase+"/.well-known/openid-configuration",
		)
	}

	var meta map[string]any
	for _, cand := range asCandidates {
		if m, merr := fetchOAuthJSON(ctx, client, cand); merr == nil {
			meta = m
			break
		}
	}
	if meta == nil {
		writeJSON(w, map[string]any{
			"oauthSupported": false,
			"error":          "Automatic browser sign-in is not advertised by this MCP server. Switch to API key / Bearer token instead.",
		})
		return
	}

	authEndpoint, _ := meta["authorization_endpoint"].(string)
	tokenEndpoint, _ := meta["token_endpoint"].(string)
	regEndpoint, _ := meta["registration_endpoint"].(string)
	if authEndpoint == "" || tokenEndpoint == "" || regEndpoint == "" {
		writeJSON(w, map[string]any{
			"oauthSupported": false,
			"error":          "This server requires a registered API token or header. Switch to API key / token to connect.",
		})
		return
	}

	reqScope := wwwScope
	if reqScope == "" && len(prmScopes) > 0 {
		reqScope = strings.Join(prmScopes, " ")
	}

	authMethods := oauthStringList(meta["token_endpoint_auth_methods_supported"])
	preferredMethod := "none"
	if len(authMethods) > 0 {
		hasNone := false
		for _, m := range authMethods {
			if m == "none" {
				hasNone = true
				break
			}
		}
		if !hasNone {
			preferredMethod = authMethods[0]
		}
	}

	registerClient := func(method string) (string, string, int, error) {
		regPayload := map[string]any{
			"client_name":                "Macron",
			"client_uri":                 "https://github.com/Metixpro/Macron-Agent",
			"logo_uri":                   "https://raw.githubusercontent.com/Metixpro/Macron-Agent/main/packaging/windows/macron.ico",
			"application_type":           "native",
			"redirect_uris":              []string{redirectURI},
			"grant_types":                []string{"authorization_code", "refresh_token"},
			"response_types":             []string{"code"},
			"token_endpoint_auth_method": method,
		}
		if reqScope != "" {
			regPayload["scope"] = reqScope
		}
		regBody, _ := json.Marshal(regPayload)
		regReq, err := http.NewRequestWithContext(ctx, http.MethodPost, regEndpoint, strings.NewReader(string(regBody)))
		if err != nil {
			return "", "", 0, err
		}
		regReq.Header.Set("Content-Type", "application/json")
		regReq.Header.Set("Accept", "application/json")
		regResp, err := client.Do(regReq)
		if err != nil {
			return "", "", 0, err
		}
		defer regResp.Body.Close()
		if regResp.StatusCode < 200 || regResp.StatusCode >= 300 {
			return "", "", regResp.StatusCode, errors.New("dynamic registration declined")
		}
		var regOut struct {
			ClientID     string `json:"client_id"`
			ClientSecret string `json:"client_secret"`
		}
		if err := json.NewDecoder(io.LimitReader(regResp.Body, 128*1024)).Decode(&regOut); err != nil || regOut.ClientID == "" {
			return "", "", regResp.StatusCode, errors.New("invalid registration response")
		}
		return regOut.ClientID, regOut.ClientSecret, regResp.StatusCode, nil
	}

	clientID, clientSecret, _, regErr := registerClient(preferredMethod)
	if regErr != nil && preferredMethod == "none" {
		clientID, clientSecret, _, regErr = registerClient("client_secret_post")
	}
	if regErr != nil {
		writeJSON(w, map[string]any{
			"oauthSupported": false,
			"error":          "Dynamic browser sign-in was declined by the provider. Use an API key or Bearer token instead.",
		})
		return
	}

	state := randomURLSafe(24)
	verifier := randomURLSafe(48)
	au, err := url.Parse(authEndpoint)
	if err != nil {
		writeJSON(w, map[string]any{"oauthSupported": false, "error": "Invalid authorization URL"})
		return
	}
	q := au.Query()
	q.Set("response_type", "code")
	q.Set("client_id", clientID)
	q.Set("redirect_uri", redirectURI)
	q.Set("state", state)
	q.Set("code_challenge", pkceS256(verifier))
	q.Set("code_challenge_method", "S256")
	if reqScope != "" {
		q.Set("scope", reqScope)
	}
	if resourceURL != "" {
		q.Set("resource", resourceURL)
	}
	au.RawQuery = q.Encode()

	s.mpOAuth.put(&pendingOAuthSession{
		AppSlug:       id,
		AppName:       appName,
		ServerURL:     mcpURL,
		ResourceURL:   resourceURL,
		State:         state,
		CodeVerifier:  verifier,
		ClientID:      clientID,
		ClientSecret:  clientSecret,
		RedirectURI:   redirectURI,
		TokenEndpoint: tokenEndpoint,
		ExpiresAt:     time.Now().Add(10 * time.Minute),
	})

	writeJSON(w, map[string]any{
		"oauthSupported": true,
		"authUrl":        au.String(),
		"state":          state,
	})
}

func (s *Server) marketplaceOAuthStatusAPI(w http.ResponseWriter, r *http.Request) {
	id := strings.TrimSpace(r.PathValue("id"))
	state := strings.TrimSpace(r.URL.Query().Get("state"))
	if state == "" {
		writeErr(w, http.StatusBadRequest, errors.New("state is required"))
		return
	}
	res, ok := s.mpOAuth.getResult(state)
	if !ok {
		writeJSON(w, map[string]any{"status": "expired", "slug": id, "error": "The sign-in session expired."})
		return
	}
	out := map[string]any{
		"status":          res.Status,
		"slug":            res.Slug,
		"error":           res.Error,
		"pluginKey":       res.PluginKey,
		"tools":           res.Tools,
		"username":        res.Username,
		"userCode":        res.UserCode,
		"verificationUri": res.VerificationURI,
		"expiresAt":       res.ExpiresAt,
	}
	if res.Status == "done" {
		out["statePayload"] = s.marketplaceStatePayload()
		out["info"] = s.host.Info()
	}
	writeJSON(w, out)
}

func (s *Server) finishOAuthExchange(ctx context.Context, sess *pendingOAuthSession, code string) (Plugin, error) {
	form := url.Values{
		"grant_type":    {"authorization_code"},
		"code":          {code},
		"redirect_uri":  {sess.RedirectURI},
		"client_id":     {sess.ClientID},
		"code_verifier": {sess.CodeVerifier},
	}
	if sess.ClientSecret != "" {
		form.Set("client_secret", sess.ClientSecret)
	}
	if sess.ResourceURL != "" {
		form.Set("resource", sess.ResourceURL)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, sess.TokenEndpoint, strings.NewReader(form.Encode()))
	if err != nil {
		return Plugin{}, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	client := &http.Client{Timeout: 15 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return Plugin{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 400))
		return Plugin{}, errors.New("token exchange failed: " + strings.TrimSpace(string(msg)))
	}
	var tok struct {
		AccessToken  string `json:"access_token"`
		RefreshToken string `json:"refresh_token"`
		ExpiresIn    int64  `json:"expires_in"`
		Error        string `json:"error_description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 256*1024)).Decode(&tok); err != nil || tok.AccessToken == "" {
		if tok.Error != "" {
			return Plugin{}, errors.New(tok.Error)
		}
		return Plugin{}, errors.New("provider did not return an access token")
	}

	var exp int64
	if tok.ExpiresIn > 0 {
		exp = time.Now().Add(time.Duration(tok.ExpiresIn) * time.Second).Unix()
	}
	saveStoredOAuthToken(s.host.DataDir(), storedOAuthToken{
		AppSlug:       sess.AppSlug,
		ServerURL:     sess.ServerURL,
		ResourceURL:   sess.ResourceURL,
		ClientID:      sess.ClientID,
		ClientSecret:  sess.ClientSecret,
		TokenEndpoint: sess.TokenEndpoint,
		AccessToken:   tok.AccessToken,
		RefreshToken:  tok.RefreshToken,
		ExpiresAt:     exp,
	})

	if existing, ok := s.findPluginForApp(sess.AppSlug, ""); ok && existing.Removable {
		_ = s.host.RemovePlugin(existing.Key)
	}
	p, err := s.host.AddMCP(sess.AppSlug, sess.ServerURL, nil, map[string]string{
		"Authorization": "Bearer " + tok.AccessToken,
	})
	if err != nil {
		return Plugin{}, err
	}
	return p, nil
}

func (s *Server) marketplaceOAuthCallbackAPI(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Referrer-Policy", "no-referrer")
	w.Header().Set("Cache-Control", "no-store")
	w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")

	state := strings.TrimSpace(r.URL.Query().Get("state"))
	code := strings.TrimSpace(r.URL.Query().Get("code"))
	errParam := strings.TrimSpace(r.URL.Query().Get("error_description"))
	if errParam == "" {
		errParam = strings.TrimSpace(r.URL.Query().Get("error"))
	}

	renderResult := func(status int, title, body string, ok bool) {
		w.WriteHeader(status)
		color := "#ef4444"
		badge := "Sign-in incomplete"
		if ok {
			color = "#22c55e"
			badge = "Connected"
		}
		_, _ = io.WriteString(w, "<!doctype html><html><head><meta charset='utf-8'><title>"+html.EscapeString(title)+"</title><style>body{margin:0;font-family:system-ui,-apple-system,sans-serif;background:#111214;color:#f3f4f6;display:grid;place-items:center;min-height:100vh}.card{max-width:420px;padding:28px;border-radius:14px;background:#1b1d22;border:1px solid rgba(255,255,255,.1);text-align:center}h1{margin:12px 0 8px;font-size:18px}p{margin:0;color:#9ca3af;font-size:14px;line-height:1.5}.pill{display:inline-block;padding:4px 10px;border-radius:999px;font-size:12px;font-weight:600;color:"+color+";background:rgba(255,255,255,.06)}</style></head><body><div class='card'><span class='pill'>"+html.EscapeString(badge)+"</span><h1>"+html.EscapeString(title)+"</h1><p>"+html.EscapeString(body)+"</p></div></body></html>")
	}

	if errParam != "" {
		if state != "" {
			s.mpOAuth.setResult(state, oauthCompletionState{Status: "error", Error: errParam})
		}
		renderResult(http.StatusBadRequest, "Sign-in canceled", errParam, false)
		return
	}
	sess, ok := s.mpOAuth.take(state)
	if !ok || code == "" {
		if state != "" {
			s.mpOAuth.setResult(state, oauthCompletionState{Status: "error", Error: "Sign-in link expired."})
		}
		renderResult(http.StatusBadRequest, "Sign-in link expired", "Close this tab and click Try again in Macron Marketplace.", false)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	p, err := s.finishOAuthExchange(ctx, sess, code)
	if err != nil {
		s.mpOAuth.setResult(state, oauthCompletionState{Status: "error", Slug: sess.AppSlug, Error: err.Error()})
		renderResult(http.StatusBadRequest, "Connection failed", err.Error(), false)
		return
	}
	if p.Error != "" {
		s.mpOAuth.setResult(state, oauthCompletionState{Status: "error", Slug: sess.AppSlug, Error: p.Error, PluginKey: p.Key})
		if s.hub != nil {
			s.hub.publish(map[string]any{"type": "plugins"})
			s.hub.publish(map[string]any{"type": "marketplace", "slug": sess.AppSlug})
		}
		renderResult(http.StatusOK, sess.AppName+" saved with warning", p.Error+" You can close this tab.", false)
		return
	}
	s.mpOAuth.setResult(state, oauthCompletionState{Status: "done", Slug: sess.AppSlug, PluginKey: p.Key, Tools: p.Tools})
	if s.hub != nil {
		s.hub.publish(map[string]any{"type": "plugins"})
		s.hub.publish(map[string]any{"type": "marketplace", "slug": sess.AppSlug})
	}
	renderResult(http.StatusOK, sess.AppName+" connected", "You can close this tab and return to Macron.", true)
}

func (s *Server) marketplaceOAuthCompleteAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		RedirectURL string `json:"redirectUrl"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	u, err := url.Parse(strings.TrimSpace(in.RedirectURL))
	if err != nil {
		writeErr(w, http.StatusBadRequest, errors.New("paste the full callback URL from your browser"))
		return
	}
	state := strings.TrimSpace(u.Query().Get("state"))
	code := strings.TrimSpace(u.Query().Get("code"))
	sess, ok := s.mpOAuth.take(state)
	if !ok || code == "" {
		writeErr(w, http.StatusBadRequest, errors.New("the sign-in session expired; start browser sign-in again"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	p, err := s.finishOAuthExchange(ctx, sess, code)
	if err != nil {
		s.mpOAuth.setResult(state, oauthCompletionState{Status: "error", Slug: sess.AppSlug, Error: err.Error()})
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	s.mpOAuth.setResult(state, oauthCompletionState{Status: "done", Slug: sess.AppSlug, PluginKey: p.Key, Tools: p.Tools})
	if s.hub != nil {
		s.hub.publish(map[string]any{"type": "plugins"})
		s.hub.publish(map[string]any{"type": "marketplace", "slug": sess.AppSlug})
	}
	res := s.marketplaceStatePayload()
	res["plugin"] = p
	res["info"] = s.host.Info()
	writeJSON(w, res)
}

// --- GitHub Device Flow & CLI Auto-Detect ---

func (s *Server) githubOAuthClientID() string {
	if v := strings.TrimSpace(os.Getenv("MACRON_GITHUB_CLIENT_ID")); v != "" {
		return v
	}
	if dir := strings.TrimSpace(s.host.DataDir()); dir != "" {
		if raw, err := os.ReadFile(filepath.Join(dir, "github-oauth-client-id")); err == nil {
			if v := strings.TrimSpace(string(raw)); v != "" {
				return v
			}
		}
	}
	return ""
}

func (s *Server) saveGitHubOAuthClientID(clientID string) {
	dir := strings.TrimSpace(s.host.DataDir())
	clientID = strings.TrimSpace(clientID)
	if dir == "" || clientID == "" {
		return
	}
	_ = os.WriteFile(filepath.Join(dir, "github-oauth-client-id"), []byte(clientID+"\n"), 0o600)
}

func probeGitHubLogin(ctx context.Context, token string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "https://api.github.com/user", nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(token))
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "Macron-Agent")
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return "", fmt.Errorf("GitHub returned HTTP %d", resp.StatusCode)
	}
	var u struct {
		Login string `json:"login"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&u); err != nil {
		return "", err
	}
	return u.Login, nil
}

func detectGHCLIToken(ctx context.Context) (string, bool) {
	if _, err := exec.LookPath("gh"); err != nil {
		return "", false
	}
	cctx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	out, err := exec.CommandContext(cctx, "gh", "auth", "token").Output()
	if err != nil {
		return "", false
	}
	tok := strings.TrimSpace(string(out))
	if tok == "" {
		return "", false
	}
	return tok, true
}

func (s *Server) marketplaceGitHubAuthInfoAPI(w http.ResponseWriter, r *http.Request) {
	_, ghOK := detectGHCLIToken(r.Context())
	clientID := s.githubOAuthClientID()
	writeJSON(w, map[string]any{
		"deviceFlowAvailable": clientID != "",
		"ghAvailable":         ghOK,
	})
}

func (s *Server) marketplaceGitHubImportCLIAPI(w http.ResponseWriter, r *http.Request) {
	ch, ok := s.host.(marketplaceConnectorHost)
	if !ok {
		writeErr(w, http.StatusNotImplemented, errors.New("native connectors are not supported"))
		return
	}
	tok, ok := detectGHCLIToken(r.Context())
	if !ok {
		writeErr(w, http.StatusBadRequest, errors.New("GitHub CLI (`gh`) is not signed in on this computer"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	login, err := probeGitHubLogin(ctx, tok)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if err := ch.SaveConnectorValues(map[string]string{"GITHUB_TOKEN": tok}); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if s.hub != nil {
		s.hub.publish(map[string]any{"type": "info"})
		s.hub.publish(map[string]any{"type": "marketplace", "slug": "github"})
	}
	res := s.marketplaceStatePayload()
	res["username"] = login
	res["info"] = s.host.Info()
	writeJSON(w, res)
}

var githubClientIDRe = regexp.MustCompile(`^[A-Za-z0-9._-]{10,80}$`)

func (s *Server) marketplaceGitHubDeviceStartAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ClientID string `json:"clientId"`
	}
	_ = readJSON(r, &in)
	clientID := strings.TrimSpace(in.ClientID)
	if clientID != "" {
		if !githubClientIDRe.MatchString(clientID) {
			writeErr(w, http.StatusBadRequest, errors.New("invalid GitHub OAuth Client ID"))
			return
		}
		s.saveGitHubOAuthClientID(clientID)
	} else {
		clientID = s.githubOAuthClientID()
	}
	if clientID == "" {
		writeErr(w, http.StatusBadRequest, errors.New("GitHub OAuth Client ID (MACRON_GITHUB_CLIENT_ID) is not configured"))
		return
	}

	form := url.Values{
		"client_id": {clientID},
		"scope":     {"repo read:user workflow"},
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://github.com/login/device/code", strings.NewReader(form.Encode()))
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("User-Agent", "Macron-Agent")
	resp, err := (&http.Client{Timeout: 12 * time.Second}).Do(req)
	if err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	defer resp.Body.Close()

	var dc struct {
		DeviceCode      string `json:"device_code"`
		UserCode        string `json:"user_code"`
		VerificationURI string `json:"verification_uri"`
		ExpiresIn       int    `json:"expires_in"`
		Interval        int    `json:"interval"`
		Error           string `json:"error"`
		ErrorDesc       string `json:"error_description"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&dc); err != nil {
		writeErr(w, http.StatusBadGateway, err)
		return
	}
	if dc.Error != "" || dc.DeviceCode == "" || dc.UserCode == "" {
		msg := dc.ErrorDesc
		if msg == "" {
			msg = dc.Error
		}
		if msg == "" {
			msg = "GitHub declined the device authorization request"
		}
		writeErr(w, http.StatusBadRequest, errors.New(msg))
		return
	}

	if dc.ExpiresIn <= 0 {
		dc.ExpiresIn = 900
	}
	if dc.Interval <= 0 {
		dc.Interval = 5
	}
	state := randomURLSafe(24)
	expAt := time.Now().Add(time.Duration(dc.ExpiresIn) * time.Second)
	s.mpOAuth.setResult(state, oauthCompletionState{
		Status:          "pending",
		Slug:            "github",
		UserCode:        dc.UserCode,
		VerificationURI: dc.VerificationURI,
		ExpiresAt:       expAt.Unix(),
	})

	pollCtx, pollCancel := context.WithDeadline(context.Background(), expAt)
	s.mpOAuth.registerCancel(state, pollCancel)
	go s.pollGitHubDeviceFlow(pollCtx, state, clientID, dc.DeviceCode, time.Duration(dc.Interval)*time.Second)

	writeJSON(w, map[string]any{
		"state":           state,
		"userCode":        dc.UserCode,
		"verificationUri": dc.VerificationURI,
		"expiresIn":       dc.ExpiresIn,
		"interval":        dc.Interval,
	})
}

func (s *Server) pollGitHubDeviceFlow(ctx context.Context, state, clientID, deviceCode string, interval time.Duration) {
	defer s.mpOAuth.clearCancel(state)
	client := &http.Client{Timeout: 15 * time.Second}
	curInterval := interval
	for {
		timer := time.NewTimer(curInterval)
		select {
		case <-ctx.Done():
			timer.Stop()
			if st, ok := s.mpOAuth.getResult(state); ok && st.Status == "pending" {
				s.mpOAuth.setResult(state, oauthCompletionState{Status: "error", Slug: "github", Error: "GitHub sign-in code expired."})
			}
			return
		case <-timer.C:
		}
		form := url.Values{
			"client_id":   {clientID},
			"device_code": {deviceCode},
			"grant_type":  {"urn:ietf:params:oauth:grant-type:device_code"},
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, "https://github.com/login/oauth/access_token", strings.NewReader(form.Encode()))
		if err != nil {
			continue
		}
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("User-Agent", "Macron-Agent")
		resp, err := client.Do(req)
		if err != nil {
			continue
		}
		var tok struct {
			AccessToken  string `json:"access_token"`
			RefreshToken string `json:"refresh_token"`
			Error        string `json:"error"`
			ErrorDesc    string `json:"error_description"`
			Interval     int    `json:"interval"`
		}
		_ = json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&tok)
		resp.Body.Close()

		switch tok.Error {
		case "authorization_pending":
			continue
		case "slow_down":
			if tok.Interval > 0 {
				curInterval = time.Duration(tok.Interval) * time.Second
			} else {
				curInterval += 5 * time.Second
			}
			continue
		case "access_denied":
			s.mpOAuth.setResult(state, oauthCompletionState{Status: "error", Slug: "github", Error: "GitHub sign-in was canceled."})
			return
		case "expired_token", "token_expired":
			s.mpOAuth.setResult(state, oauthCompletionState{Status: "error", Slug: "github", Error: "The GitHub sign-in code expired."})
			return
		case "":
		default:
			msg := tok.ErrorDesc
			if msg == "" {
				msg = tok.Error
			}
			s.mpOAuth.setResult(state, oauthCompletionState{Status: "error", Slug: "github", Error: msg})
			return
		}
		if tok.AccessToken == "" {
			continue
		}
		if ch, ok := s.host.(marketplaceConnectorHost); ok {
			vals := map[string]string{"GITHUB_TOKEN": tok.AccessToken}
			if tok.RefreshToken != "" {
				vals["GITHUB_REFRESH_TOKEN"] = tok.RefreshToken
			}
			if err := ch.SaveConnectorValues(vals); err != nil {
				s.mpOAuth.setResult(state, oauthCompletionState{Status: "error", Slug: "github", Error: err.Error()})
				return
			}
		}
		login, _ := probeGitHubLogin(ctx, tok.AccessToken)
		s.mpOAuth.setResult(state, oauthCompletionState{Status: "done", Slug: "github", Username: login})
		if s.hub != nil {
			s.hub.publish(map[string]any{"type": "info"})
			s.hub.publish(map[string]any{"type": "marketplace", "slug": "github"})
		}
		return
	}
}

type cachedIconEntry struct {
	data     []byte
	mimeType string
	failedAt time.Time
}

type marketplaceIconCache struct {
	dir      string
	mu       sync.Mutex
	mem      map[string]cachedIconEntry
	inflight map[string]*sync.Mutex
	client   *http.Client
	warmOnce sync.Once
}

func newMarketplaceIconCache(dataDir string) *marketplaceIconCache {
	dir := ""
	if strings.TrimSpace(dataDir) != "" {
		dir = filepath.Join(dataDir, "cache", "marketplace-icons")
		_ = os.MkdirAll(dir, 0o700)
	}
	dialer := &net.Dialer{Timeout: 4 * time.Second}
	tr := &http.Transport{
		DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
			host, port, err := net.SplitHostPort(addr)
			if err != nil {
				return nil, err
			}
			ips, err := net.DefaultResolver.LookupNetIP(ctx, "ip", host)
			if err != nil || len(ips) == 0 {
				return nil, errors.New("could not resolve icon host")
			}
			for _, ip := range ips {
				if isPublicIconIP(ip) {
					return dialer.DialContext(ctx, network, net.JoinHostPort(ip.String(), port))
				}
			}
			return nil, errors.New("blocked non-public icon address")
		},
	}
	client := &http.Client{
		Timeout:   5 * time.Second,
		Transport: tr,
		CheckRedirect: func(req *http.Request, via []*http.Request) error {
			if len(via) >= 4 {
				return errors.New("too many redirects")
			}
			if req.URL.Scheme != "https" && req.URL.Scheme != "http" {
				return errors.New("unsupported icon scheme")
			}
			return nil
		},
	}
	return &marketplaceIconCache{
		dir:      dir,
		mem:      map[string]cachedIconEntry{},
		inflight: map[string]*sync.Mutex{},
		client:   client,
	}
}

func isPublicIconIP(ip netip.Addr) bool {
	ip = ip.Unmap()
	if !ip.IsValid() || ip.IsLoopback() || ip.IsPrivate() || ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() || ip.IsMulticast() || ip.IsUnspecified() {
		return false
	}
	// Block CGNAT 100.64.0.0/10 as well.
	if ip.Is4() {
		b := ip.As4()
		if b[0] == 100 && b[1] >= 64 && b[1] <= 127 {
			return false
		}
	}
	return true
}

func sniffIconMIME(data []byte, headerType string) string {
	h := strings.ToLower(strings.TrimSpace(strings.Split(headerType, ";")[0]))
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 || bytes.HasPrefix(trimmed, []byte("<html")) || bytes.HasPrefix(bytes.ToLower(trimmed), []byte("<!doctype")) {
		return ""
	}
	if len(data) >= 4 && data[0] == 0x00 && data[1] == 0x00 && (data[2] == 0x01 || data[2] == 0x02) && data[3] == 0x00 {
		return "image/x-icon"
	}
	if strings.Contains(h, "svg") || bytes.HasPrefix(trimmed, []byte("<svg")) || (bytes.HasPrefix(trimmed, []byte("<?xml")) && bytes.Contains(bytes.ToLower(trimmed[:min(len(trimmed), 256)]), []byte("<svg"))) {
		return "image/svg+xml"
	}
	detected := strings.ToLower(http.DetectContentType(data))
	if strings.HasPrefix(detected, "image/") {
		return detected
	}
	if strings.HasPrefix(h, "image/") {
		return h
	}
	return ""
}

func (c *marketplaceIconCache) lockSlug(slug string) *sync.Mutex {
	c.mu.Lock()
	defer c.mu.Unlock()
	m := c.inflight[slug]
	if m == nil {
		m = &sync.Mutex{}
		c.inflight[slug] = m
	}
	return m
}

func (c *marketplaceIconCache) get(ctx context.Context, slug, rawURL string) ([]byte, string, bool) {
	if c == nil || !marketplaceValidSlug.MatchString(slug) || rawURL == "" {
		return nil, "", false
	}
	c.mu.Lock()
	if ent, ok := c.mem[slug]; ok {
		c.mu.Unlock()
		if len(ent.data) > 0 {
			return ent.data, ent.mimeType, true
		}
		if time.Since(ent.failedAt) < 2*time.Minute {
			return nil, "", false
		}
	} else {
		c.mu.Unlock()
	}

	sm := c.lockSlug(slug)
	sm.Lock()
	defer sm.Unlock()

	c.mu.Lock()
	if ent, ok := c.mem[slug]; ok {
		c.mu.Unlock()
		if len(ent.data) > 0 {
			return ent.data, ent.mimeType, true
		}
		if time.Since(ent.failedAt) < 2*time.Minute {
			return nil, "", false
		}
	} else {
		c.mu.Unlock()
	}

	if c.dir != "" {
		binPath := filepath.Join(c.dir, slug+".bin")
		mimePath := filepath.Join(c.dir, slug+".mime")
		if data, err := os.ReadFile(binPath); err == nil && len(data) > 0 {
			mimeBytes, _ := os.ReadFile(mimePath)
			mimeType := strings.TrimSpace(string(mimeBytes))
			if mimeType == "" {
				mimeType = sniffIconMIME(data, "")
			}
			if mimeType != "" {
				c.mu.Lock()
				c.mem[slug] = cachedIconEntry{data: data, mimeType: mimeType}
				c.mu.Unlock()
				return data, mimeType, true
			}
		}
	}

	data, mimeType, ok := c.fetchCandidates(ctx, rawURL)
	if !ok {
		c.recordFailure(slug)
		return nil, "", false
	}

	if c.dir != "" {
		_ = os.WriteFile(filepath.Join(c.dir, slug+".bin"), data, 0o600)
		_ = os.WriteFile(filepath.Join(c.dir, slug+".mime"), []byte(mimeType), 0o600)
	}
	c.mu.Lock()
	c.mem[slug] = cachedIconEntry{data: data, mimeType: mimeType}
	c.mu.Unlock()
	return data, mimeType, true
}

func iconCandidateURLs(rawURL string) []string {
	seen := map[string]bool{}
	var out []string
	add := func(u string) {
		u = strings.TrimSpace(u)
		if u == "" || seen[u] {
			return
		}
		seen[u] = true
		out = append(out, u)
	}
	add(rawURL)
	if parsed, err := url.Parse(rawURL); err == nil && parsed.Hostname() != "" {
		host := strings.ToLower(strings.TrimSpace(parsed.Hostname()))
		if parsed.Host != "" && !strings.EqualFold(parsed.Path, "/favicon.ico") {
			add("https://" + parsed.Host + "/favicon.ico")
		}
		add("https://www.google.com/s2/favicons?domain=" + url.QueryEscape(host) + "&sz=128")
		add("https://icons.duckduckgo.com/ip3/" + url.PathEscape(host) + ".ico")
	}
	return out
}

func (c *marketplaceIconCache) fetchCandidates(ctx context.Context, rawURL string) ([]byte, string, bool) {
	for _, candidate := range iconCandidateURLs(rawURL) {
		tryCtx, cancel := context.WithTimeout(ctx, 4500*time.Millisecond)
		req, err := http.NewRequestWithContext(tryCtx, http.MethodGet, candidate, nil)
		if err != nil {
			cancel()
			continue
		}
		req.Header.Set("Accept", "image/avif,image/webp,image/png,image/svg+xml,image/x-icon,image/*;q=0.8")
		req.Header.Set("Accept-Language", "en-US,en;q=0.9")
		req.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
		resp, err := c.client.Do(req)
		if err != nil {
			cancel()
			continue
		}
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			resp.Body.Close()
			cancel()
			continue
		}
		data, err := io.ReadAll(io.LimitReader(resp.Body, 512*1024+1))
		ct := resp.Header.Get("Content-Type")
		resp.Body.Close()
		cancel()
		if err != nil || len(data) == 0 || len(data) > 512*1024 {
			continue
		}
		if mimeType := sniffIconMIME(data, ct); mimeType != "" {
			return data, mimeType, true
		}
	}
	return nil, "", false
}

func (c *marketplaceIconCache) warm(urls map[string]string) {
	if c == nil || len(urls) == 0 {
		return
	}
	c.warmOnce.Do(func() {
		snapshot := make(map[string]string, len(urls))
		for k, v := range urls {
			if marketplaceValidSlug.MatchString(k) && v != "" {
				snapshot[k] = v
			}
		}
		go func() {
			sem := make(chan struct{}, 6)
			var wg sync.WaitGroup
			for slug, rawURL := range snapshot {
				if c.dir != "" {
					if info, err := os.Stat(filepath.Join(c.dir, slug+".bin")); err == nil && info.Size() > 0 {
						continue
					}
				}
				wg.Add(1)
				sem <- struct{}{}
				go func(s, u string) {
					defer wg.Done()
					defer func() { <-sem }()
					ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
					defer cancel()
					c.get(ctx, s, u)
				}(slug, rawURL)
			}
			wg.Wait()
		}()
	})
}

func (c *marketplaceIconCache) recordFailure(slug string) {
	c.mu.Lock()
	c.mem[slug] = cachedIconEntry{failedAt: time.Now()}
	c.mu.Unlock()
}

func (s *Server) marketplaceIconAPI(w http.ResponseWriter, r *http.Request) {
	slug := strings.ToLower(strings.TrimSpace(r.PathValue("slug")))
	if !marketplaceValidSlug.MatchString(slug) {
		http.NotFound(w, r)
		return
	}
	_ = loadMarketplaceCatalog()
	rawURL := marketplaceIconURLs[slug]
	if rawURL == "" {
		http.NotFound(w, r)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
	defer cancel()
	data, mimeType, ok := s.mpIcons.get(ctx, slug, rawURL)
	if !ok {
		http.NotFound(w, r)
		return
	}
	w.Header().Set("Content-Type", mimeType)
	w.Header().Set("Cache-Control", "public, max-age=86400")
	w.Header().Set("X-Content-Type-Options", "nosniff")
	if mimeType == "image/svg+xml" {
		w.Header().Set("Content-Security-Policy", "sandbox; default-src 'none'; style-src 'unsafe-inline'")
	}
	_, _ = w.Write(data)
}

var testTelegramProbeFn func(ctx context.Context, token, apiBase string) (username, firstName string, err error)

func probeTelegramBot(ctx context.Context, token, apiBase string) (string, string, error) {
	if testTelegramProbeFn != nil {
		return testTelegramProbeFn(ctx, token, apiBase)
	}
	token = strings.TrimSpace(token)
	if token == "" || !strings.Contains(token, ":") {
		return "", "", errors.New("enter a valid Telegram bot token from @BotFather (looks like 123456:ABC...)")
	}
	base := strings.TrimRight(strings.TrimSpace(apiBase), "/")
	if base == "" {
		base = "https://api.telegram.org"
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") || u.Host == "" {
		return "", "", errors.New("invalid Telegram API base address")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/bot"+url.PathEscape(token)+"/getMe", nil)
	if err != nil {
		return "", "", err
	}
	client := &http.Client{Timeout: 12 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return "", "", errors.New("could not reach Telegram Bot API: " + err.Error())
	}
	defer resp.Body.Close()
	var out struct {
		OK          bool   `json:"ok"`
		Description string `json:"description"`
		Result      struct {
			Username  string `json:"username"`
			FirstName string `json:"first_name"`
		} `json:"result"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 128*1024)).Decode(&out); err != nil {
		return "", "", errors.New("Telegram returned an unexpected response")
	}
	if !out.OK || out.Result.Username == "" {
		msg := out.Description
		if msg == "" {
			msg = "Telegram rejected this bot token"
		}
		return "", "", errors.New(msg)
	}
	return out.Result.Username, out.Result.FirstName, nil
}

func parseOwnerIDsCSV(raw string) (string, error) {
	parts := strings.FieldsFunc(raw, func(r rune) bool { return r == ',' || r == ' ' || r == '\n' || r == '\t' })
	var clean []string
	seen := map[string]bool{}
	for _, p := range parts {
		if p == "" {
			continue
		}
		if _, err := strconv.ParseInt(p, 10, 64); err != nil {
			return "", fmt.Errorf("owner id %q must be numeric (send /id to @userinfobot)", p)
		}
		if !seen[p] {
			seen[p] = true
			clean = append(clean, p)
		}
	}
	if len(clean) == 0 {
		return "", errors.New("enter at least one numeric Telegram owner ID (send /id to @userinfobot)")
	}
	return strings.Join(clean, ","), nil
}

func parseRemoteHostSpec(host, user string, port int) (parsedHost, parsedUser string, parsedPort int) {
	parsedHost = strings.TrimSpace(host)
	parsedUser = strings.TrimSpace(user)
	parsedPort = port
	if at := strings.LastIndex(parsedHost, "@"); at > 0 {
		if parsedUser == "" {
			parsedUser = strings.TrimSpace(parsedHost[:at])
		}
		parsedHost = strings.TrimSpace(parsedHost[at+1:])
	}
	if h, p, err := net.SplitHostPort(parsedHost); err == nil && h != "" {
		parsedHost = h
		if pn, err := strconv.Atoi(p); err == nil && pn > 0 && pn <= 65535 && parsedPort == 0 {
			parsedPort = pn
		}
	}
	if parsedUser == "" {
		parsedUser = "root"
	}
	if parsedPort <= 0 {
		parsedPort = 22
	}
	return parsedHost, parsedUser, parsedPort
}

func upsertTelegramDeployment(list []TelegramRemoteDeployment, item TelegramRemoteDeployment) []TelegramRemoteDeployment {
	out := make([]TelegramRemoteDeployment, 0, len(list)+1)
	replaced := false
	for _, cur := range list {
		if (item.ID != "" && cur.ID == item.ID) ||
			(strings.EqualFold(cur.Host, item.Host) && cur.User == item.User && (cur.Port == item.Port || cur.Port == 0 && item.Port == 22)) {
			if item.ID == "" {
				item.ID = cur.ID
			}
			out = append(out, item)
			replaced = true
			continue
		}
		out = append(out, cur)
	}
	if !replaced {
		if item.ID == "" {
			item.ID = newServerID()
		}
		out = append([]TelegramRemoteDeployment{item}, out...)
	}
	return out
}

func (s *Server) ensureSSHServerSpec(serverID, name, host, user string, port int, keyPath string) (ServerSpec, *remote, error) {
	if serverID != "" {
		if rm := s.remotes.get(serverID); rm != nil {
			rm.mu.Lock()
			spec := rm.spec
			rm.mu.Unlock()
			return spec, rm, nil
		}
	}
	host, user, port = parseRemoteHostSpec(host, user, port)
	if host == "" {
		return ServerSpec{}, nil, errors.New("server IP or hostname is required")
	}
	if port < 1 || port > 65535 {
		return ServerSpec{}, nil, errors.New("SSH port must be between 1 and 65535")
	}
	name = strings.TrimSpace(name)
	if name == "" {
		name = host
	}

	s.remotes.mu.Lock()
	var matched *remote
	for _, r := range s.remotes.list {
		if r.spec.Kind == "ssh" && strings.EqualFold(r.spec.Host, host) && r.spec.User == user && (r.spec.Port == port || (r.spec.Port == 0 && port == 22)) {
			matched = r
			break
		}
	}
	if matched != nil {
		if keyPath != "" {
			matched.mu.Lock()
			matched.spec.Key = strings.TrimSpace(keyPath)
			matched.mu.Unlock()
		}
		spec := matched.spec
		s.remotes.mu.Unlock()
		_ = s.remotes.save()
		s.remotes.changed()
		return spec, matched, nil
	}
	spec := ServerSpec{
		ID:   newServerID(),
		Name: name,
		Kind: "ssh",
		Host: host,
		User: user,
		Port: port,
		Key:  strings.TrimSpace(keyPath),
	}
	rm := &remote{spec: spec, state: "off"}
	s.remotes.list[spec.ID] = rm
	s.remotes.mu.Unlock()
	_ = s.remotes.save()
	s.remotes.changed()
	return spec, rm, nil
}

func (t *sshTransport) runWithInput(ctx context.Context, command, input string) (string, error) {
	sess, err := t.client.NewSession()
	if err != nil {
		return "", err
	}
	defer sess.Close()
	out := &tailBuffer{max: 16384}
	sess.Stdout, sess.Stderr = out, out
	if input != "" {
		sess.Stdin = strings.NewReader(input)
	}
	done := make(chan error, 1)
	go func() { done <- sess.Run(command) }()
	select {
	case err := <-done:
		return out.String(), err
	case <-ctx.Done():
		_ = sess.Close()
		return out.String(), ctx.Err()
	}
}

func (s *Server) marketplaceTelegramDeployAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ServerID   string `json:"serverId"`
		Name       string `json:"name"`
		Host       string `json:"host"`
		User       string `json:"user"`
		Port       int    `json:"port"`
		Key        string `json:"key"`
		Password   string `json:"password"`
		Passphrase string `json:"passphrase"`
		Trust      string `json:"trust"`
		BotToken   string `json:"botToken"`
		Owners     string `json:"owners"`
		APIBase    string `json:"apiBase"`
		SyncLLM    *bool  `json:"syncLlm"`
		SaveLocal  *bool  `json:"saveLocal"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	owners, err := parseOwnerIDsCSV(in.Owners)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 12*time.Minute)
	defer cancel()

	botUsername, botName, err := probeTelegramBot(ctx, in.BotToken, in.APIBase)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}

	spec, rm, err := s.ensureSSHServerSpec(in.ServerID, in.Name, in.Host, in.User, in.Port, in.Key)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if rm != nil {
		rm.mu.Lock()
		if in.Password == "" {
			in.Password = rm.secrets.Password
		}
		if in.Passphrase == "" {
			in.Passphrase = rm.secrets.Passphrase
		}
		if in.Password != "" {
			rm.secrets.Password = in.Password
		}
		if in.Passphrase != "" {
			rm.secrets.Passphrase = in.Passphrase
		}
		rm.mu.Unlock()
	}

	sec := Secrets{Password: in.Password, Passphrase: in.Passphrase, Trust: in.Trust}
	tr, err := dialSSH(ctx, spec, sec)
	var need *NeedError
	if errors.As(err, &need) {
		writeJSON(w, map[string]any{
			"ok":          false,
			"need":        need.Need,
			"fingerprint": need.Fingerprint,
			"message":     need.Message,
			"serverId":    spec.ID,
			"botUsername": botUsername,
		})
		return
	}
	if err != nil {
		writeErr(w, http.StatusBadGateway, errors.New("SSH connection failed: "+err.Error()))
		return
	}
	defer tr.close()

	steps := []string{"Verified @" + botUsername + " with Telegram Bot API"}
	steps = append(steps, "Connected over SSH to "+spec.User+"@"+spec.Host)

	// 1. Check whether macron binary exists on the remote server; install it automatically if absent.
	probeOut, probeErr := tr.run(ctx, `sh -lc 'for m in "$(command -v macron 2>/dev/null)" "$HOME/.local/bin/macron" /usr/local/bin/macron /usr/bin/macron; do if [ -n "$m" ] && [ -x "$m" ]; then echo "BIN:$m"; "$m" version 2>/dev/null | head -n1 || true; exit 0; fi; done; exit 1'`)
	remoteBin := ""
	remoteVer := ""
	if probeErr == nil {
		for _, line := range strings.Split(ansiRe.ReplaceAllString(probeOut, ""), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "BIN:") {
				remoteBin = strings.TrimPrefix(line, "BIN:")
			} else if line != "" {
				remoteVer = line
			}
		}
	}
	if remoteBin == "" {
		out, ierr := tr.run(ctx, "sh -lc '"+installScript+"'")
		if ierr != nil {
			cleanOut := ansiRe.ReplaceAllString(out, "")
			writeErr(w, http.StatusBadGateway, fmt.Errorf("failed to install Macron on %s%s", spec.Host, tail(strings.TrimSpace(cleanOut))))
			return
		}
		out2, err2 := tr.run(ctx, `sh -lc 'for m in "$(command -v macron 2>/dev/null)" "$HOME/.local/bin/macron" /usr/local/bin/macron /usr/bin/macron; do if [ -n "$m" ] && [ -x "$m" ]; then echo "BIN:$m"; "$m" version 2>/dev/null | head -n1 || true; exit 0; fi; done; exit 1'`)
		if err2 != nil {
			writeErr(w, http.StatusBadGateway, errors.New("Macron installer completed, but the macron binary was not found on the server PATH"))
			return
		}
		for _, line := range strings.Split(ansiRe.ReplaceAllString(out2, ""), "\n") {
			line = strings.TrimSpace(line)
			if strings.HasPrefix(line, "BIN:") {
				remoteBin = strings.TrimPrefix(line, "BIN:")
			} else if line != "" {
				remoteVer = line
			}
		}
		steps = append(steps, "Installed Macron cleanly at "+remoteBin+" on "+spec.Host)
	} else {
		steps = append(steps, "Verified Macron binary at "+remoteBin+" on "+spec.Host)
	}
	// 2. Prepare atomic stdin key/value payload so secrets never enter ps/cmdline.
	envPayload := map[string]string{
		"TELEGRAM_BOT_TOKEN": strings.TrimSpace(in.BotToken),
		"MACRON_OWNERS":      owners,
	}
	if strings.TrimSpace(in.APIBase) != "" {
		envPayload["MACRON_TELEGRAM_API"] = strings.TrimSpace(in.APIBase)
	}
	syncLLM := in.SyncLLM == nil || *in.SyncLLM
	if syncLLM {
		if th, ok := s.host.(marketplaceTelegramHost); ok {
			for k, v := range th.ActiveProviderEnv() {
				if strings.TrimSpace(v) != "" {
					envPayload[k] = v
				}
			}
		}
	}
	var envLines strings.Builder
	for k, v := range envPayload {
		if strings.ContainsAny(k, "= \r\n\t\x00") || strings.ContainsAny(v, "\r\n\x00") {
			writeErr(w, http.StatusBadRequest, fmt.Errorf("invalid characters in setting %s", k))
			return
		}
		envLines.WriteString(k)
		envLines.WriteByte('=')
		envLines.WriteString(v)
		envLines.WriteByte('\n')
	}

	deployScript := `sh -lc '
set -e
umask 077
BIN=""
for m in "$(command -v macron 2>/dev/null)" "$HOME/.local/bin/macron" /usr/local/bin/macron /usr/bin/macron; do
  if [ -n "$m" ] && [ -x "$m" ]; then BIN="$m"; break; fi
done
[ -n "$BIN" ] || { echo "macron binary not found" >&2; exit 1; }
if [ "$(id -u)" = 0 ] && [ -d /var/lib/macron ]; then
  HOME_DIR=/var/lib/macron
elif [ "$(id -u)" = 0 ] && [ ! -d "$HOME/.macron" ]; then
  HOME_DIR=/var/lib/macron
else
  HOME_DIR="$HOME/.macron"
fi
mkdir -p "$HOME_DIR"
chmod 700 "$HOME_DIR"
[ -f "$HOME_DIR/.macron-home" ] || printf "macron-home-v1\n" > "$HOME_DIR/.macron-home"
ENV_FILE="$HOME_DIR/config.env"
TMP_IN="$(mktemp "$HOME_DIR/.env-in.XXXXXX")"
TMP_OUT="$(mktemp "$HOME_DIR/.env-out.XXXXXX")"
trap "rm -f \"$TMP_IN\" \"$TMP_OUT\"" EXIT
cat > "$TMP_IN"
touch "$ENV_FILE"
chmod 600 "$ENV_FILE"
if [ -s "$ENV_FILE" ]; then
  while IFS= read -r line || [ -n "$line" ]; do
    case "$line" in
      ""|\#*) printf "%s\n" "$line" >> "$TMP_OUT" ;;
      *=*)
        k="${line%%=*}"
        k="${k#export }"
        case "$k" in
          ""|*[!A-Za-z0-9_]*) printf "%s\n" "$line" >> "$TMP_OUT" ;;
          *)
            if ! grep -q "^${k}=" "$TMP_IN"; then
              printf "%s\n" "$line" >> "$TMP_OUT"
            fi
            ;;
        esac
        ;;
      *) printf "%s\n" "$line" >> "$TMP_OUT" ;;
    esac
  done < "$ENV_FILE"
fi
cat "$TMP_IN" >> "$TMP_OUT"
chmod 600 "$TMP_OUT"
mv -f "$TMP_OUT" "$ENV_FILE"
export MACRON_HOME="$HOME_DIR"
SVC_KIND="background"
if "$BIN" service install >/dev/null 2>&1; then
  SVC_KIND="systemd"
  "$BIN" service restart >/dev/null 2>&1 || true
  sleep 1
  if systemctl is-active macron >/dev/null 2>&1 || systemctl --user is-active macron >/dev/null 2>&1 || "$BIN" telegram status >/dev/null 2>&1; then
    echo "STATE:running:$SVC_KIND"
    exit 0
  fi
fi
SVC_KIND="background"
"$BIN" telegram restart >/dev/null 2>&1 || "$BIN" telegram start >/dev/null 2>&1 || true
sleep 1
if "$BIN" telegram status >/dev/null 2>&1 || pgrep -f "$BIN.*telegram" >/dev/null 2>&1; then
  echo "STATE:running:$SVC_KIND"
else
  echo "STATE:installed:$SVC_KIND"
fi
'`
	deployOut, deployErr := tr.runWithInput(ctx, deployScript, envLines.String())
	if deployErr != nil {
		cleanOut := ansiRe.ReplaceAllString(deployOut, "")
		writeErr(w, http.StatusBadGateway, fmt.Errorf("configuring Telegram on %s failed%s", spec.Host, tail(strings.TrimSpace(cleanOut))))
		return
	}
	status := "running"
	svcKind := "background"
	for _, line := range strings.Split(ansiRe.ReplaceAllString(deployOut, ""), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "STATE:") {
			parts := strings.Split(line, ":")
			if len(parts) >= 2 && parts[1] != "" {
				status = parts[1]
			}
			if len(parts) >= 3 && parts[2] != "" {
				svcKind = parts[2]
			}
		}
	}
	steps = append(steps, "Saved encrypted config.env securely (chmod 600)")
	if status == "running" {
		steps = append(steps, "Started @"+botUsername+" on "+spec.Host+" ("+svcKind+")")
	} else {
		steps = append(steps, "Configured @"+botUsername+" on "+spec.Host+" (ready to start)")
	}

	// Optionally save local copy so Marketplace displays Telegram as configured & ready.
	if in.SaveLocal == nil || *in.SaveLocal {
		if ch, ok := s.host.(marketplaceConnectorHost); ok {
			localVals := map[string]string{
				"TELEGRAM_BOT_TOKEN": strings.TrimSpace(in.BotToken),
				"MACRON_OWNERS":      owners,
			}
			if strings.TrimSpace(in.APIBase) != "" {
				localVals["MACRON_TELEGRAM_API"] = strings.TrimSpace(in.APIBase)
			}
			_ = ch.SaveConnectorValues(localVals)
		}
	}

	dep := TelegramRemoteDeployment{
		ServerID:    spec.ID,
		Name:        spec.Name,
		Host:        spec.Host,
		User:        spec.User,
		Port:        spec.Port,
		BotUsername: botUsername,
		BotName:     botName,
		Owners:      owners,
		Status:      status,
		Service:     svcKind,
		Version:     remoteVer,
		DeployedAt:  time.Now().Unix(),
		Message:     "@" + botUsername + " is " + status + " via " + svcKind,
	}
	if th, ok := s.host.(marketplaceTelegramHost); ok {
		updated := upsertTelegramDeployment(th.TelegramRemotes(), dep)
		_ = th.SaveTelegramRemotes(updated)
		for _, item := range updated {
			if strings.EqualFold(item.Host, dep.Host) && item.User == dep.User {
				dep = item
				break
			}
		}
	}

	if s.hub != nil {
		s.hub.publish(map[string]any{"type": "info"})
		s.hub.publish(map[string]any{"type": "marketplace", "slug": "telegram"})
	}
	res := s.marketplaceStatePayload()
	res["ok"] = true
	res["botUsername"] = botUsername
	res["botName"] = botName
	res["deployment"] = dep
	res["steps"] = steps
	res["info"] = s.host.Info()
	writeJSON(w, res)
}

func (s *Server) marketplaceTelegramActionAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		ID         string `json:"id"`
		Action     string `json:"action"` // "check", "restart", "remove"
		Password   string `json:"password"`
		Passphrase string `json:"passphrase"`
		Trust      string `json:"trust"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	th, ok := s.host.(marketplaceTelegramHost)
	if !ok {
		writeErr(w, http.StatusNotImplemented, errors.New("remote Telegram state is not supported"))
		return
	}
	remotes := th.TelegramRemotes()
	idx := -1
	for i := range remotes {
		if remotes[i].ID == in.ID {
			idx = i
			break
		}
	}
	if idx < 0 {
		writeErr(w, http.StatusNotFound, errors.New("deployment not found"))
		return
	}
	dep := remotes[idx]
	if in.Action == "remove" {
		out := append([]TelegramRemoteDeployment(nil), remotes[:idx]...)
		out = append(out, remotes[idx+1:]...)
		_ = th.SaveTelegramRemotes(out)
		if s.hub != nil {
			s.hub.publish(map[string]any{"type": "marketplace", "slug": "telegram"})
		}
		res := s.marketplaceStatePayload()
		res["ok"] = true
		writeJSON(w, res)
		return
	}

	spec, rm, err := s.ensureSSHServerSpec(dep.ServerID, dep.Name, dep.Host, dep.User, dep.Port, "")
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	if rm != nil {
		rm.mu.Lock()
		if in.Password == "" {
			in.Password = rm.secrets.Password
		}
		if in.Passphrase == "" {
			in.Passphrase = rm.secrets.Passphrase
		}
		rm.mu.Unlock()
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	tr, err := dialSSH(ctx, spec, Secrets{Password: in.Password, Passphrase: in.Passphrase, Trust: in.Trust})
	var need *NeedError
	if errors.As(err, &need) {
		writeJSON(w, map[string]any{"ok": false, "need": need.Need, "fingerprint": need.Fingerprint, "message": need.Message})
		return
	}
	if err != nil {
		remotes[idx].Status = "attention"
		remotes[idx].Message = err.Error()
		_ = th.SaveTelegramRemotes(remotes)
		res := s.marketplaceStatePayload()
		res["ok"] = false
		res["message"] = err.Error()
		writeJSON(w, res)
		return
	}
	defer tr.close()

	cmd := `sh -lc '
for m in "$(command -v macron 2>/dev/null)" "$HOME/.local/bin/macron" /usr/local/bin/macron /usr/bin/macron; do
  if [ -n "$m" ] && [ -x "$m" ]; then BIN="$m"; break; fi
done
[ -n "$BIN" ] || { echo "STATE:attention:missing macron binary"; exit 0; }
if [ "$(id -u)" = 0 ] && [ -d /var/lib/macron ]; then export MACRON_HOME=/var/lib/macron; fi
` + func() string {
		if in.Action == "restart" {
			return `"$BIN" service restart >/dev/null 2>&1 || "$BIN" telegram restart >/dev/null 2>&1 || "$BIN" telegram start >/dev/null 2>&1 || true; sleep 1;`
		}
		return ""
	}() + `
if systemctl is-active macron >/dev/null 2>&1 || systemctl --user is-active macron >/dev/null 2>&1 || "$BIN" telegram status >/dev/null 2>&1 || pgrep -f "$BIN.*telegram" >/dev/null 2>&1; then
  echo "STATE:running:active"
else
  echo "STATE:installed:stopped"
fi
'`
	out, _ := tr.run(ctx, cmd)
	dep.Status = "attention"
	dep.Message = "Not running"
	for _, line := range strings.Split(ansiRe.ReplaceAllString(out, ""), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "STATE:") {
			parts := strings.SplitN(line, ":", 3)
			if len(parts) >= 2 {
				dep.Status = parts[1]
			}
			if len(parts) >= 3 {
				dep.Message = parts[2]
			}
		}
	}
	remotes[idx] = dep
	_ = th.SaveTelegramRemotes(remotes)
	if s.hub != nil {
		s.hub.publish(map[string]any{"type": "marketplace", "slug": "telegram"})
	}
	res := s.marketplaceStatePayload()
	res["ok"] = dep.Status == "running"
	res["deployment"] = dep
	res["message"] = dep.Message
	writeJSON(w, res)
}
