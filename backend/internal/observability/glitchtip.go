// Package observability contains low-dependency runtime hooks for operators.
package observability

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"runtime/debug"
	"strings"
	"time"
)

const sentryVersion = "7"

// Client captures process errors in GlitchTip through the Sentry ingest API.
type Client struct {
	endpoint    string
	enabled     bool
	environment string
	release     string
	client      *http.Client
}

// Config controls the GlitchTip-compatible error sink.
type Config struct {
	DSN         string
	Environment string
	Release     string
	HTTPClient  *http.Client
}

// Event records the minimum context needed to diagnose a backend failure.
type Event struct {
	Message string
	Error   any
	Stack   []byte
	Tags    map[string]string
}

// NewClient creates a disabled no-op client when DSN is empty.
func NewClient(cfg Config) (*Client, error) {
	dsn := strings.TrimSpace(cfg.DSN)
	if dsn == "" {
		return &Client{enabled: false}, nil
	}

	endpoint, err := storeEndpoint(dsn)
	if err != nil {
		return nil, err
	}

	httpClient := cfg.HTTPClient
	if httpClient == nil {
		httpClient = &http.Client{Timeout: 3 * time.Second}
	}

	return &Client{
		endpoint:    endpoint,
		enabled:     true,
		environment: strings.TrimSpace(cfg.Environment),
		release:     strings.TrimSpace(cfg.Release),
		client:      httpClient,
	}, nil
}

// Enabled reports whether captures will be sent to GlitchTip.
func (c *Client) Enabled() bool {
	return c != nil && c.enabled
}

// Capture posts one error event. Disabled clients return nil.
func (c *Client) Capture(ctx context.Context, event Event) error {
	if c == nil || !c.enabled {
		return nil
	}
	message := strings.TrimSpace(event.Message)
	if message == "" {
		message = "backend error"
	}
	body, err := c.eventBody(eventID(), message, event)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, c.endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("create glitchtip request: %w", err)
	}
	req.Header.Set("Content-Type", "application/json")

	resp, err := c.client.Do(req)
	if err != nil {
		return fmt.Errorf("send glitchtip event: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("glitchtip returned status %d", resp.StatusCode)
	}

	return nil
}

func (c *Client) eventBody(id string, message string, event Event) ([]byte, error) {
	exceptionType := "error"
	exceptionValue := message
	if event.Error != nil {
		exceptionType = fmt.Sprintf("%T", event.Error)
		exceptionValue = fmt.Sprint(event.Error)
	}
	if exceptionValue == "" {
		exceptionValue = message
	}

	payload := map[string]any{
		"event_id":  id,
		"timestamp": time.Now().UTC().Format(time.RFC3339Nano),
		"platform":  "go",
		"level":     "error",
		"message":   message,
		"exception": map[string]any{
			"values": []map[string]any{
				{
					"type":  exceptionType,
					"value": exceptionValue,
				},
			},
		},
		"tags": event.Tags,
	}
	if c.environment != "" {
		payload["environment"] = c.environment
	}
	if c.release != "" {
		payload["release"] = c.release
	}
	if len(event.Stack) > 0 {
		payload["extra"] = map[string]any{
			"stack": string(event.Stack),
		}
	}

	return json.Marshal(payload)
}

func storeEndpoint(dsn string) (string, error) {
	parsed, err := url.Parse(dsn)
	if err != nil {
		return "", fmt.Errorf("parse GLITCHTIP_DSN: %w", err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("parse GLITCHTIP_DSN: scheme and host are required")
	}
	projectID := strings.Trim(strings.TrimSpace(parsed.Path), "/")
	if projectID == "" {
		return "", fmt.Errorf("parse GLITCHTIP_DSN: project id path is required")
	}
	publicKey := parsed.User.Username()
	if publicKey == "" {
		return "", fmt.Errorf("parse GLITCHTIP_DSN: public key is required")
	}

	parsed.User = nil
	parsed.Path = "/api/" + projectID + "/store/"
	query := parsed.Query()
	query.Set("sentry_key", publicKey)
	query.Set("sentry_version", sentryVersion)
	parsed.RawQuery = query.Encode()

	return parsed.String(), nil
}

func eventID() string {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return strings.Repeat("0", 32)
	}

	return hex.EncodeToString(raw[:])
}

// Stack returns the current goroutine stack for panic evidence.
func Stack() []byte {
	return debug.Stack()
}
