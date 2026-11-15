// Package desktop drives a running pigo desktop app through its loopback
// control endpoint.
//
// The desktop app owns its conversations in host-core (SQLite metadata plus
// JSONL transcripts) and resolves provider, plugin and project context inside
// its Rust shell. A separate `pigo im serve` process therefore cannot open
// those sessions the way it opens local ones — but it does not need to: the app
// publishes a small control catalog (session/create, agent/prompt,
// agent/status …) that only needs a session id and a message body. This package
// is the client for that catalog, and it implements im.SessionHost so the
// channel layer drives desktop sessions exactly like local ones. The payoff is
// that a conversation started from Feishu is the same conversation the user
// sees in the app's sidebar.
package desktop

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

// descriptorName is the file the app writes on startup, next to its data.
const descriptorName = "control.json"

// Descriptor is that file's contents.
type Descriptor struct {
	Port    int    `json:"port"`
	Token   string `json:"token"`
	PID     int    `json:"pid"`
	Version string `json:"version"`
}

// Client talks to one running desktop app.
type Client struct {
	// Endpoint is the base URL in force, e.g. http://127.0.0.1:51234.
	Endpoint string
	// Token is the per-launch bearer token from the descriptor.
	Token string
	// HTTP is the transport. Never nil after NewClient.
	HTTP *http.Client

	// mu guards Endpoint and Token across a refresh: the app publishes a random
	// port on every launch, so a client that outlives the app has to be able to
	// move to the new one mid-conversation.
	mu sync.RWMutex
	// refresh re-reads the descriptor. Nil when the client was built from an
	// explicit endpoint (tests), which is also why such a client never
	// self-heals: there is nothing to re-read.
	refresh func() (*Client, error)
}

// Error is a typed failure from the app. Code mirrors the app's own envelope
// codes, so callers can branch without matching on strings baked into messages.
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string {
	if e.Code == "" {
		return e.Message
	}
	return e.Code + ": " + e.Message
}

// Discover locates a running app through its descriptor file.
//
// PIGO_DESKTOP_CONTROL wins when set (an explicit path, useful for tests and for
// a non-default install). Otherwise the app's data directory is probed, which is
// `~/.pi-agent-go-desktop` unless PI_DESKTOP_DATA_DIR moved it — the same rule
// the app itself uses (boot::resolve_data_dir).
func Discover() (*Client, error) {
	if path := strings.TrimSpace(os.Getenv("PIGO_DESKTOP_CONTROL")); path != "" {
		return newFromPath(path)
	}
	var candidates []string
	if dir := strings.TrimSpace(os.Getenv("PI_DESKTOP_DATA_DIR")); dir != "" {
		candidates = append(candidates, filepath.Join(dir, descriptorName))
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		candidates = append(candidates, filepath.Join(home, ".pi-agent-go-desktop", descriptorName))
	}
	var lastErr error
	for _, path := range candidates {
		c, err := newFromPath(path)
		if err == nil {
			return c, nil
		}
		lastErr = err
	}
	if lastErr == nil {
		lastErr = fmt.Errorf("no home directory")
	}
	return nil, fmt.Errorf("desktop control endpoint not found (is the app running?): %w", lastErr)
}

// newFromPath is Discover's per-candidate step: it also remembers *which* file
// the client came from, so a restart of the app can be picked up later.
func newFromPath(path string) (*Client, error) {
	c, err := NewFromFile(path)
	if err != nil {
		return nil, err
	}
	c.refresh = func() (*Client, error) { return NewFromFile(path) }
	return c, nil
}

// NewFromFile builds a client from an explicit descriptor path.
func NewFromFile(path string) (*Client, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var desc Descriptor
	if err := json.Unmarshal(data, &desc); err != nil {
		return nil, fmt.Errorf("parse %s: %w", path, err)
	}
	if desc.Port <= 0 || desc.Token == "" {
		return nil, fmt.Errorf("%s has no port/token (app still starting?)", path)
	}
	return NewClient(fmt.Sprintf("http://127.0.0.1:%d", desc.Port), desc.Token), nil
}

// NewClient builds a client against an explicit endpoint.
func NewClient(endpoint, token string) *Client {
	return &Client{
		Endpoint: strings.TrimRight(endpoint, "/"),
		Token:    token,
		HTTP:     &http.Client{Timeout: 30 * time.Second},
	}
}

// envelope is the app's reply shape.
type envelope struct {
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error *Error          `json:"error"`
}

// Invoke calls one catalog operation and returns its data payload.
//
// A refused connection is retried once against a re-read descriptor. The app
// publishes a *random* loopback port on every launch, and this process outlives
// it easily — started by the app, then left running across a restart, crash or
// update. Without the retry the channel keeps dialling a port nobody listens on
// and answers every message with "启动失败: … connectex". The retry is limited
// to failures where the request never left this machine (a dial error), so a
// prompt is never submitted twice.
func (c *Client) Invoke(ctx context.Context, op string, args map[string]any) (json.RawMessage, error) {
	data, err := c.invoke(ctx, op, args)
	if err == nil || !neverDelivered(err) {
		return data, err
	}
	moved := c.refreshEndpoint()
	if moved == "" {
		return nil, fmt.Errorf(
			"桌面端控制端点 %s 拒绝连接：pigo-desktop 可能已退出或正在重启，这个通道跟不上它了。"+
				"请在桌面端设置页点一次「停止通道」再「启动通道」", c.liveEndpoint(),
		)
	}
	if data, retryErr := c.invoke(ctx, op, args); retryErr == nil {
		return data, nil
	} else if neverDelivered(retryErr) {
		return nil, fmt.Errorf(
			"桌面端控制端点已切到 %s，但仍然连不上：pigo-desktop 可能已经退出。请先打开它再重启通道", moved,
		)
	}
	return nil, err
}

func (c *Client) invoke(ctx context.Context, op string, args map[string]any) (json.RawMessage, error) {
	if args == nil {
		args = map[string]any{}
	}
	body, err := json.Marshal(map[string]any{"op": op, "args": args})
	if err != nil {
		return nil, err
	}
	endpoint, token := c.live()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint+"/invoke", bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Authorization", "Bearer "+token)

	resp, err := c.HTTP.Do(req)
	if err != nil {
		return nil, fmt.Errorf("desktop control %s: %w", op, err)
	}
	defer resp.Body.Close()
	payload, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, fmt.Errorf("desktop control %s: read reply: %w", op, err)
	}
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return nil, &Error{Code: "UNAUTHORIZED", Message: "control token rejected (restart the app to refresh it)"}
	}
	var env envelope
	if err := json.Unmarshal(payload, &env); err != nil {
		return nil, fmt.Errorf("desktop control %s: bad reply (%d): %s", op, resp.StatusCode, truncate(string(payload), 200))
	}
	if !env.OK {
		if env.Error != nil {
			return nil, env.Error
		}
		return nil, &Error{Code: "UNKNOWN", Message: "control call failed without a reason"}
	}
	return env.Data, nil
}

// live returns the endpoint and token in force right now.
func (c *Client) live() (string, string) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.Endpoint, c.Token
}

func (c *Client) liveEndpoint() string {
	endpoint, _ := c.live()
	return endpoint
}

// refreshEndpoint re-reads the descriptor and adopts a new endpoint/token. It
// returns the new endpoint when it changed, and "" when the descriptor still
// names the endpoint we are already failing against (the app is simply gone).
func (c *Client) refreshEndpoint() string {
	if c.refresh == nil {
		return ""
	}
	next, err := c.refresh()
	if err != nil || next == nil {
		return ""
	}
	endpoint, token := c.live()
	if next.Endpoint == endpoint && next.Token == token {
		return ""
	}
	c.mu.Lock()
	c.Endpoint, c.Token = next.Endpoint, next.Token
	c.mu.Unlock()
	return next.Endpoint
}

// neverDelivered reports whether the request certainly did not reach the app.
// Only these are safe to repeat: a prompt that did arrive must not be sent
// twice, so timeouts and resets are left alone.
func neverDelivered(err error) bool {
	var opErr *net.OpError
	if errors.As(err, &opErr) {
		return opErr.Op == "dial"
	}
	return false
}

func truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	return s[:n] + "…"
}
