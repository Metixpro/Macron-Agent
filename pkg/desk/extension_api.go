package desk

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	browserext "github.com/Metixpro/macron-agent/apps/browser-extension"
	"golang.org/x/net/websocket"
)

// ExtensionTab mirrors a browser tab inside the Chrome Extension.
type ExtensionTab struct {
	ID     int    `json:"id"`
	URL    string `json:"url"`
	Title  string `json:"title"`
	Active bool   `json:"active"`
}

// ExtensionStatus is returned to the Desktop UI so the user can pair and monitor
// the Macron Chrome Extension (Manifest V3).
type ExtensionStatus struct {
	Connected       bool           `json:"connected"`
	BrowserName     string         `json:"browserName,omitempty"`
	ExtensionVer    string         `json:"extensionVersion,omitempty"`
	AutoShareAll    bool           `json:"autoShareAll,omitempty"`
	ApprovedOrigins []string       `json:"approvedOrigins,omitempty"`
	Tabs            []ExtensionTab `json:"tabs,omitempty"`
	PairingToken    string         `json:"pairingToken"`
	Endpoint        string         `json:"endpoint"`
	ExtensionPath   string         `json:"extensionPath,omitempty"`
	ConnectedAt     int64          `json:"connectedAt,omitempty"`
}

type extensionWireMsg struct {
	ID              int64           `json:"id,omitempty"`
	Type            string          `json:"type"`
	OK              bool            `json:"ok,omitempty"`
	Error           string          `json:"error,omitempty"`
	Result          json.RawMessage `json:"result,omitempty"`
	BrowserName     string          `json:"browserName,omitempty"`
	ExtensionVer    string          `json:"extensionVersion,omitempty"`
	AutoShareAll    *bool           `json:"autoShareAll,omitempty"`
	ApprovedOrigins []string        `json:"approvedOrigins,omitempty"`
	Tabs            []ExtensionTab  `json:"tabs,omitempty"`
}

type extensionBridge struct {
	mu              sync.Mutex
	dataDir         string
	token           string
	conn            *websocket.Conn
	connectedAt     int64
	browserName     string
	extensionVer    string
	autoShareAll    bool
	approvedOrigins []string
	tabs            []ExtensionTab
	pending         map[int64]chan extensionWireMsg
	nextID          atomic.Int64
	bundleOnce      sync.Once
	lastAutoEP      string
	lastAutoTok     string
}

func randomExtToken() string {
	var raw [24]byte
	_, _ = rand.Read(raw[:])
	return hex.EncodeToString(raw[:])
}

func newExtensionBridge(dataDir string) *extensionBridge {
	tok := ""
	if dir := strings.TrimSpace(dataDir); dir != "" {
		if raw, err := os.ReadFile(filepath.Join(dir, "browser-extension-token")); err == nil {
			cand := strings.TrimSpace(string(raw))
			if len(cand) >= 16 {
				tok = cand
			}
		}
	}
	if tok == "" {
		tok = randomExtToken()
		if dir := strings.TrimSpace(dataDir); dir != "" {
			_ = os.MkdirAll(dir, 0o700)
			_ = os.WriteFile(filepath.Join(dir, "browser-extension-token"), []byte(tok+"\n"), 0o600)
		}
	}
	return &extensionBridge{
		dataDir:      strings.TrimSpace(dataDir),
		token:        tok,
		autoShareAll: true,
		pending:      map[int64]chan extensionWireMsg{},
	}
}

func (s *Server) extBridge() *extensionBridge {
	s.extOnce.Do(func() {
		dataDir := ""
		if s.host != nil {
			dataDir = s.host.DataDir()
		}
		s.ext = newExtensionBridge(dataDir)
	})
	return s.ext
}

func (b *extensionBridge) validToken(candidate string) bool {
	c := strings.TrimSpace(candidate)
	if c == "" {
		return false
	}
	b.mu.Lock()
	tok := b.token
	b.mu.Unlock()
	return len(c) == len(tok) && subtle.ConstantTimeCompare([]byte(c), []byte(tok)) == 1
}

func (b *extensionBridge) rotateToken() string {
	next := randomExtToken()
	b.mu.Lock()
	b.token = next
	old := b.conn
	b.conn = nil
	dataDir := b.dataDir
	b.mu.Unlock()
	if dataDir != "" {
		_ = os.MkdirAll(dataDir, 0o700)
		_ = os.WriteFile(filepath.Join(dataDir, "browser-extension-token"), []byte(next+"\n"), 0o600)
	}
	if old != nil {
		_ = old.Close()
	}
	return next
}

func extensionEndpoint(serverAddr string) string {
	if serverAddr != "" {
		return "ws://" + serverAddr + "/api/browser/extension/ws"
	}
	return "ws://127.0.0.1/api/browser/extension/ws"
}

// ensureMaterialized writes the unpacked Chrome Extension into <DataDir>/browser-extension
// alongside an up-to-date autoconfig.json so Load unpacked auto-pairs immediately without manual steps.
func (b *extensionBridge) ensureMaterialized(serverAddr string, forceFiles bool) (string, error) {
	b.mu.Lock()
	dataDir := b.dataDir
	tok := b.token
	b.mu.Unlock()
	if dataDir == "" {
		return "", errors.New("data directory is not configured")
	}
	extDir := filepath.Join(dataDir, "browser-extension")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		return "", err
	}
	writeFiles := func() error {
		return fs.WalkDir(browserext.Files, ".", func(path string, d fs.DirEntry, err error) error {
			if err != nil || path == "." {
				return err
			}
			rel := filepath.FromSlash(path)
			dest := filepath.Join(extDir, rel)
			if d.IsDir() {
				return os.MkdirAll(dest, 0o755)
			}
			raw, rerr := browserext.Files.ReadFile(path)
			if rerr != nil {
				return rerr
			}
			return os.WriteFile(dest, raw, 0o644)
		})
	}
	if forceFiles {
		if err := writeFiles(); err != nil {
			return "", err
		}
	} else {
		var walkErr error
		b.bundleOnce.Do(func() {
			walkErr = writeFiles()
		})
		if walkErr != nil {
			return "", walkErr
		}
	}

	ep := extensionEndpoint(serverAddr)
	b.mu.Lock()
	needAuto := serverAddr != "" && (forceFiles || b.lastAutoEP != ep || b.lastAutoTok != tok)
	b.mu.Unlock()
	if needAuto {
		cfgBytes, _ := json.MarshalIndent(map[string]string{
			"endpoint":     ep,
			"pairingToken": tok,
		}, "", "  ")
		if err := os.WriteFile(filepath.Join(extDir, "autoconfig.json"), cfgBytes, 0o600); err != nil {
			return "", err
		}
		b.mu.Lock()
		b.lastAutoEP = ep
		b.lastAutoTok = tok
		b.mu.Unlock()
	}
	return extDir, nil
}

func (b *extensionBridge) status(serverAddr string) ExtensionStatus {
	extDir, _ := b.ensureMaterialized(serverAddr, false)
	b.mu.Lock()
	defer b.mu.Unlock()
	return ExtensionStatus{
		Connected:       b.conn != nil,
		BrowserName:     b.browserName,
		ExtensionVer:    b.extensionVer,
		AutoShareAll:    b.autoShareAll,
		ApprovedOrigins: append([]string(nil), b.approvedOrigins...),
		Tabs:            append([]ExtensionTab(nil), b.tabs...),
		PairingToken:    b.token,
		Endpoint:        extensionEndpoint(serverAddr),
		ExtensionPath:   extDir,
		ConnectedAt:     b.connectedAt,
	}
}

func (b *extensionBridge) Connected() bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.conn != nil
}

// Call sends an RPC command to the connected Chrome Extension and awaits reply.
func (b *extensionBridge) Call(ctx context.Context, cmd string, params map[string]any) (json.RawMessage, error) {
	b.mu.Lock()
	conn := b.conn
	if conn == nil {
		b.mu.Unlock()
		return nil, errors.New("Macron Chrome Extension is not connected")
	}
	id := b.nextID.Add(1)
	ch := make(chan extensionWireMsg, 1)
	b.pending[id] = ch
	b.mu.Unlock()

	defer func() {
		b.mu.Lock()
		delete(b.pending, id)
		b.mu.Unlock()
	}()

	req := map[string]any{"id": id, "type": "command", "command": cmd, "params": params}
	if err := websocket.JSON.Send(conn, req); err != nil {
		return nil, err
	}
	select {
	case rep := <-ch:
		if !rep.OK {
			if rep.Error != "" {
				return nil, errors.New(rep.Error)
			}
			return nil, errors.New("extension command failed")
		}
		return rep.Result, nil
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// ExtensionConnected implements tools.ExtensionCaller for the agent runtime.
func (s *Server) ExtensionConnected() bool {
	return s.extBridge().Connected()
}

// CallExtension implements tools.ExtensionCaller so agent browser actions drive Chrome directly.
func (s *Server) CallExtension(ctx context.Context, cmd string, params map[string]any) (json.RawMessage, error) {
	return s.extBridge().Call(ctx, cmd, params)
}

func (s *Server) extensionStatusAPI(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, s.extBridge().status(s.addr))
}

func (s *Server) extensionRotateTokenAPI(w http.ResponseWriter, _ *http.Request) {
	b := s.extBridge()
	b.rotateToken()
	_, _ = b.ensureMaterialized(s.addr, true)
	if s.hub != nil {
		s.hub.publish(map[string]any{"type": "extension", "extension": b.status(s.addr)})
	}
	writeJSON(w, b.status(s.addr))
}

func (s *Server) extensionOpenFolderAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		OpenChrome bool `json:"openChrome"`
	}
	_ = readJSON(r, &in)
	b := s.extBridge()
	extDir, err := b.ensureMaterialized(s.addr, true)
	if err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	if err := openDirectory(extDir); err != nil {
		writeErr(w, http.StatusInternalServerError, err)
		return
	}
	chromeOpened := false
	chromeErr := ""
	if in.OpenChrome {
		if err := openExternalBrowser("chrome://extensions", true); err != nil {
			chromeErr = err.Error()
		} else {
			chromeOpened = true
		}
	}
	writeJSON(w, map[string]any{
		"ok":            true,
		"extensionPath": extDir,
		"chromeOpened":  chromeOpened,
		"chromeError":   chromeErr,
	})
}

func (s *Server) extensionCommandAPI(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Command string         `json:"command"`
		Params  map[string]any `json:"params"`
	}
	if err := readJSON(r, &in); err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	cmd := strings.TrimSpace(in.Command)
	if cmd == "" {
		writeErr(w, http.StatusBadRequest, errors.New("command is required"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 30*time.Second)
	defer cancel()
	res, err := s.extBridge().Call(ctx, cmd, in.Params)
	if err != nil {
		writeErr(w, http.StatusBadRequest, err)
		return
	}
	var decoded any
	if len(res) > 0 {
		_ = json.Unmarshal(res, &decoded)
	}
	writeJSON(w, map[string]any{"ok": true, "result": decoded})
}

// extensionWSAPI accepts authenticated WebSocket connections from the local
// Macron Chrome Extension (Manifest V3) using the pairing token (`?ext_token=...`).
func (s *Server) extensionWSAPI(w http.ResponseWriter, r *http.Request) {
	b := s.extBridge()
	tok := r.URL.Query().Get("ext_token")
	if tok == "" {
		tok = strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
	}
	if !b.validToken(tok) {
		http.Error(w, "invalid extension pairing token", http.StatusUnauthorized)
		return
	}

	wsSrv := websocket.Server{
		Handshake: func(cfg *websocket.Config, req *http.Request) error {
			// Allow chrome-extension:// or loopback origins once paired with token.
			origin := strings.ToLower(req.Header.Get("Origin"))
			if origin != "" && !strings.HasPrefix(origin, "chrome-extension://") &&
				!strings.HasPrefix(origin, "moz-extension://") &&
				!strings.HasPrefix(origin, "http://127.0.0.1") &&
				!strings.HasPrefix(origin, "http://localhost") {
				return errors.New("disallowed extension origin")
			}
			return nil
		},
		Handler: func(ws *websocket.Conn) {
			b.mu.Lock()
			if b.conn != nil {
				_ = b.conn.Close()
			}
			b.conn = ws
			b.connectedAt = time.Now().UnixMilli()
			b.mu.Unlock()

			defer func() {
				b.mu.Lock()
				if b.conn == ws {
					b.conn = nil
					b.tabs = nil
					b.connectedAt = 0
					for id, ch := range b.pending {
						select {
						case ch <- extensionWireMsg{ID: id, OK: false, Error: "extension disconnected"}:
						default:
						}
						delete(b.pending, id)
					}
				}
				b.mu.Unlock()
				if s.hub != nil {
					s.hub.publish(map[string]any{"type": "extension", "extension": b.status(s.addr)})
				}
			}()

			if s.hub != nil {
				s.hub.publish(map[string]any{"type": "extension", "extension": b.status(s.addr)})
			}

			for {
				var msg extensionWireMsg
				if err := websocket.JSON.Receive(ws, &msg); err != nil {
					return
				}
				switch msg.Type {
				case "hello", "state":
					b.mu.Lock()
					if msg.BrowserName != "" {
						b.browserName = msg.BrowserName
					}
					if msg.ExtensionVer != "" {
						b.extensionVer = msg.ExtensionVer
					}
					if msg.AutoShareAll != nil {
						b.autoShareAll = *msg.AutoShareAll
					}
					if msg.ApprovedOrigins != nil {
						b.approvedOrigins = msg.ApprovedOrigins
					}
					if msg.Tabs != nil {
						b.tabs = msg.Tabs
					}
					b.mu.Unlock()
					if s.hub != nil {
						s.hub.publish(map[string]any{"type": "extension", "extension": b.status(s.addr)})
					}
				case "reply":
					b.mu.Lock()
					ch := b.pending[msg.ID]
					delete(b.pending, msg.ID)
					b.mu.Unlock()
					if ch != nil {
						select {
						case ch <- msg:
						default:
						}
					}
				case "ping":
					_ = websocket.JSON.Send(ws, map[string]any{"type": "pong", "at": time.Now().UnixMilli()})
				}
			}
		},
	}
	wsSrv.ServeHTTP(w, r)
}
