package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// ExtensionCaller bridges agent browser tool actions to a paired local Chrome Extension.
type ExtensionCaller interface {
	ExtensionConnected() bool
	CallExtension(ctx context.Context, cmd string, params map[string]any) (json.RawMessage, error)
}

// SetExtensionCaller registers a Chrome Extension bridge and exposes the browser tool
// even if standalone Playwright Chromium isn't installed on the machine.
func (r *Registry) SetExtensionCaller(ec ExtensionCaller) {
	if r == nil {
		return
	}
	r.extCaller = ec
	if ec != nil {
		r.addBrowserTool()
	}
}

func (r *Registry) browseViaExtension(ctx context.Context, sessionID string, cfg map[string]any, scriptCode string) (string, error) {
	if r.extCaller == nil || !r.extCaller.ExtensionConnected() {
		return "error: Chrome Extension is not connected. Open Settings → Browser → Setup Chrome Extension to connect Chrome.", nil
	}
	out := browserToolOutput{}
	parsePage := func(raw json.RawMessage) {
		if len(raw) == 0 {
			return
		}
		var wrapped struct {
			Page  *browserPage `json:"page"`
			URL   string       `json:"url"`
			Title string       `json:"title"`
			Text  string       `json:"text"`
			Items []struct {
				Ref   string `json:"ref"`
				Tag   string `json:"tag"`
				Role  string `json:"role"`
				Text  string `json:"text"`
				Type  string `json:"type"`
				Value string `json:"value"`
				Href  string `json:"href"`
				Sel   string `json:"sel"`
			} `json:"items"`
		}
		if json.Unmarshal(raw, &wrapped) != nil {
			return
		}
		if wrapped.Page != nil {
			out.Page = *wrapped.Page
			return
		}
		if wrapped.URL != "" || wrapped.Title != "" || wrapped.Text != "" || len(wrapped.Items) > 0 {
			out.Page.URL = wrapped.URL
			out.Page.Title = wrapped.Title
			out.Page.Text = wrapped.Text
			out.Page.Items = make([]browserPageItem, 0, len(wrapped.Items))
			for _, it := range wrapped.Items {
				out.Page.Items = append(out.Page.Items, browserPageItem{
					Ref:   it.Ref,
					Tag:   it.Tag,
					Role:  it.Role,
					Text:  it.Text,
					Type:  it.Type,
					Value: it.Value,
					Href:  it.Href,
					Sel:   it.Sel,
				})
			}
		}
	}

	if u, _ := cfg["url"].(string); strings.TrimSpace(u) != "" {
		raw, err := r.extCaller.CallExtension(ctx, "navigate", map[string]any{"url": u})
		if err != nil {
			return "error: " + err.Error(), nil
		}
		parsePage(raw)
	}

	if acts, ok := cfg["actions"].([]any); ok {
		for idx, item := range acts {
			m, ok := item.(map[string]any)
			if !ok {
				continue
			}
			verb := strings.ToLower(strings.TrimSpace(fmt.Sprint(m["action"])))
			var (
				raw json.RawMessage
				err error
			)
			switch verb {
			case "goto":
				raw, err = r.extCaller.CallExtension(ctx, "navigate", map[string]any{"url": m["url"]})
			case "new_tab":
				raw, err = r.extCaller.CallExtension(ctx, "open_tab", map[string]any{"url": m["url"]})
			case "tabs":
				raw, err = r.extCaller.CallExtension(ctx, "list_tabs", nil)
			case "switch_tab":
				raw, err = r.extCaller.CallExtension(ctx, "switch_tab", map[string]any{"index": m["index"], "tabId": m["tabId"]})
			case "close_tab", "close":
				raw, err = r.extCaller.CallExtension(ctx, "close_tab", map[string]any{"index": m["index"], "tabId": m["tabId"]})
			case "back", "forward", "reload":
				raw, err = r.extCaller.CallExtension(ctx, "navigate", map[string]any{"action": verb})
			case "click":
				raw, err = r.extCaller.CallExtension(ctx, "click", map[string]any{"selector": m["selector"]})
			case "click_at":
				raw, err = r.extCaller.CallExtension(ctx, "click", map[string]any{"x": m["x"], "y": m["y"]})
			case "fill", "type":
				raw, err = r.extCaller.CallExtension(ctx, verb, map[string]any{
					"selector": m["selector"],
					"text":     m["text"],
					"submit":   m["submit"],
				})
			case "fill_fields":
				if fields, ok := m["fields"].([]any); ok {
					for _, fi := range fields {
						if fm, ok := fi.(map[string]any); ok {
							raw, err = r.extCaller.CallExtension(ctx, "fill", map[string]any{
								"selector": fm["selector"],
								"text":     fm["value"],
							})
							if err != nil {
								break
							}
						}
					}
				}
			case "press":
				raw, err = r.extCaller.CallExtension(ctx, "press", map[string]any{"key": m["key"]})
			case "scroll":
				raw, err = r.extCaller.CallExtension(ctx, "scroll", map[string]any{
					"to":       m["to"],
					"deltaY":   m["y"],
					"selector": m["selector"],
				})
			case "wait":
				raw, err = r.extCaller.CallExtension(ctx, "wait", map[string]any{"ms": m["ms"]})
			case "eval":
				raw, err = r.extCaller.CallExtension(ctx, "eval", map[string]any{"script": m["script"]})
			case "screenshot":
				raw, err = r.extCaller.CallExtension(ctx, "screenshot", nil)
			default:
				err = errors.New("unsupported action in Chrome extension mode: " + verb)
			}
			stepOK := err == nil
			detail := ""
			if err != nil {
				detail = err.Error()
				out.Errors = append(out.Errors, detail)
			}
			out.Log = append(out.Log, struct {
				Step   int    `json:"step"`
				What   string `json:"what"`
				OK     bool   `json:"ok"`
				Detail string `json:"detail"`
			}{Step: idx + 1, What: verb, OK: stepOK, Detail: detail})
			if err != nil {
				return "error: " + err.Error(), nil
			}
			parsePage(raw)
		}
	}

	if scriptCode != "" {
		raw, err := r.extCaller.CallExtension(ctx, "eval", map[string]any{"script": scriptCode})
		if err != nil {
			return "error: " + err.Error(), nil
		}
		parsePage(raw)
	}

	if out.Page.URL == "" {
		if raw, err := r.extCaller.CallExtension(ctx, "snapshot", nil); err == nil {
			parsePage(raw)
		}
	}

	var siteNotes []SiteMemory
	if out.Page.URL != "" {
		siteNotes = r.siteMem().claimForTurn(browserSessionKey(sessionID), out.Page.URL)
	}
	return formatBrowserToolOutput(cfg, &out, siteNotes), nil
}
