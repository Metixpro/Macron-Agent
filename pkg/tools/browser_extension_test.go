package tools

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Metixpro/macron-agent/pkg/machine"
)

type stubExtCaller struct {
	connected bool
	calls     []string
}

func (s *stubExtCaller) ExtensionConnected() bool { return s.connected }

func (s *stubExtCaller) CallExtension(_ context.Context, cmd string, params map[string]any) (json.RawMessage, error) {
	s.calls = append(s.calls, cmd)
	payload := map[string]any{
		"title": "Example Page",
		"url":   "https://example.com/home",
		"text":  "Hello from Chrome",
		"items": []map[string]any{
			{"ref": "ext:1", "tag": "button", "role": "button", "text": "Continue", "sel": "[data-macron-ref=\"ext:1\"]"},
		},
	}
	if cmd == "eval" {
		payload["value"] = "evaluated-ok"
	}
	b, _ := json.Marshal(payload)
	return b, nil
}

func TestBrowserExtensionBridgeIntegration(t *testing.T) {
	m, err := machine.New(machine.Config{BaseDir: t.TempDir()})
	if err != nil {
		t.Fatalf("machine.New: %v", err)
	}
	reg := NewRegistry(m, nil, nil, Options{})
	ext := &stubExtCaller{connected: true}
	reg.SetExtensionCaller(ext)
	if !reg.Has(ToolBrowser) {
		t.Fatal("expected ToolBrowser to be registered when ExtensionCaller is wired")
	}
	out, err := reg.Browse(context.Background(), "s-ext", map[string]any{
		"profile": "chrome",
		"url":     "https://example.com",
		"actions": []any{
			map[string]any{"action": "click", "selector": "ext:1"},
			map[string]any{"action": "fill", "selector": "#email", "text": "a@b.c"},
		},
	})
	if err != nil {
		t.Fatalf("Browse via extension failed: %v", err)
	}
	if !strings.Contains(out, "Example Page") || !strings.Contains(out, "Hello from Chrome") || !strings.Contains(out, "ext:1") {
		t.Fatalf("unexpected extension browser output:\n%s", out)
	}
	if len(ext.calls) != 3 || ext.calls[0] != "navigate" || ext.calls[1] != "click" || ext.calls[2] != "fill" {
		t.Fatalf("unexpected extension calls: %v", ext.calls)
	}
}
