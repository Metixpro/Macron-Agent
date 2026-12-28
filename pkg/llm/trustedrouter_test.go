package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"slices"
	"strings"
	"testing"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// answering returns a client whose requests are recorded and answered here, not sent.
func answering(base, model, body string, seen *[]*http.Request) *Client {
	c := NewClient(base, "test-key", model)
	c.NoStream, c.MaxRetries = true, 0
	c.HTTPClient = &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		*seen = append(*seen, r)
		return &http.Response{StatusCode: 200, Header: http.Header{}, Body: io.NopCloser(strings.NewReader(body)), Request: r}, nil
	})}
	return c
}

func TestTrustedRouterListsChatModelsWithoutTheKey(t *testing.T) {
	const list = `{"data":[{"id":"openai/gpt-6-sol","architecture":null},{"id":"anthropic/claude-opus-5.5"},{"name":"no id"}]}`
	var seen []*http.Request
	ids, err := answering("https://api.trustedrouter.com/v1", "", list, &seen).Models(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if want := []string{"anthropic/claude-opus-5.5", "openai/gpt-6-sol"}; !slices.Equal(ids, want) {
		t.Fatalf("models = %v, want %v", ids, want)
	}
	if got := seen[0].URL.String(); got != "https://api.trustedrouter.com/v1/models?output_modalities=text&view=compact" {
		t.Fatalf("list address = %s", got)
	}
	if got := seen[0].Header.Get("Authorization"); got != "" {
		t.Fatalf("the public list got the key: %q", got)
	}

	seen = nil
	if _, err := answering("https://openrouter.ai/api/v1", "", list, &seen).Models(context.Background()); err != nil {
		t.Fatal(err)
	}
	if got := seen[0].URL.String(); got != "https://openrouter.ai/api/v1/models" {
		t.Fatalf("another provider's list address = %s", got)
	}
	if got := seen[0].Header.Get("Authorization"); got != "Bearer test-key" {
		t.Fatalf("another provider's list authorization = %q", got)
	}
}

func TestTrustedRouterChatRequest(t *testing.T) {
	const reply = `{"choices":[{"message":{"role":"assistant","content":"ok"},"finish_reason":"stop"}]}`
	for _, tc := range []struct {
		base, model, url, title string
		cached                  bool
	}{
		{"https://api.trustedrouter.com/v1", "anthropic/claude-opus-5.5", "https://api.trustedrouter.com/v1/chat/completions", "Macron Agent", true},
		{"https://api.trustedrouter.com/v1", "openai/gpt-6-sol", "https://api.trustedrouter.com/v1/chat/completions", "Macron Agent", false},
		{"https://openrouter.ai/api/v1", "anthropic/claude-opus-5.5", "https://openrouter.ai/api/v1/chat/completions", "", true},
		{"https://nottrustedrouter.com/v1", "anthropic/claude-opus-5.5", "https://nottrustedrouter.com/v1/chat/completions", "", false},
	} {
		var seen []*http.Request
		c := answering(tc.base, tc.model, reply, &seen)
		if _, err := c.Complete(context.Background(), Request{Messages: []Message{{Role: "system", Content: "rules"}, {Role: "user", Content: "hi"}}}); err != nil {
			t.Fatalf("%s: %v", tc.base, err)
		}
		r := seen[0]
		if r.URL.String() != tc.url || r.Header.Get("Authorization") != "Bearer test-key" || r.Header.Get("X-Title") != tc.title {
			t.Errorf("%s: address %s, authorization %q, title %q", tc.base, r.URL, r.Header.Get("Authorization"), r.Header.Get("X-Title"))
		}
		var body struct {
			Model string `json:"model"`
		}
		raw, _ := io.ReadAll(r.Body)
		if err := json.Unmarshal(raw, &body); err != nil || body.Model != tc.model {
			t.Errorf("%s: model %q, %v", tc.base, body.Model, err)
		}
		if got := strings.Contains(string(raw), "cache_control"); got != tc.cached {
			t.Errorf("%s with %s: cache markers = %v, want %v", tc.base, tc.model, got, tc.cached)
		}
	}
}
