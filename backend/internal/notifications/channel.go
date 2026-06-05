// Package notifications owns delivery channels and durable notification jobs.
package notifications

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/smtp"
	"net/url"
	"path"
	"strings"
	"time"
)

const (
	ChannelNtfy     = "NTFY"
	ChannelEmail    = "EMAIL"
	ChannelWhatsApp = "WHATSAPP"

	KindAlert  = "ALERT"
	KindDigest = "DIGEST"

	DeliverJobKind = "notifications.deliver"
)

// Message is the channel-neutral delivery payload.
type Message struct {
	Target  string
	Subject string
	Body    string
	Headers map[string]string
	Payload map[string]any
}

// Channel sends one notification message.
type Channel interface {
	Send(context.Context, Message) error
}

// ChannelFunc adapts a function into a Channel.
type ChannelFunc func(context.Context, Message) error

// Send implements Channel.
func (fn ChannelFunc) Send(ctx context.Context, message Message) error {
	if fn == nil {
		return fmt.Errorf("notification channel is not configured")
	}
	return fn(ctx, message)
}

// WhatsAppChannel sends critical alerts through a WhatsApp Business API provider.
type WhatsAppChannel struct {
	Endpoint   string
	Token      string
	HTTPClient *http.Client
}

// Send emits a provider-neutral WhatsApp text payload. Tests use a stub server.
func (c WhatsAppChannel) Send(ctx context.Context, message Message) error {
	endpoint := strings.TrimSpace(c.Endpoint)
	if endpoint == "" {
		return fmt.Errorf("whatsapp endpoint is required")
	}
	token := strings.TrimSpace(c.Token)
	if token == "" {
		return fmt.Errorf("whatsapp token is required")
	}
	target := strings.TrimSpace(message.Target)
	if target == "" {
		return fmt.Errorf("whatsapp target is required")
	}

	body, err := json.Marshal(map[string]any{
		"to":       target,
		"type":     "text",
		"subject":  message.Subject,
		"text":     map[string]string{"body": message.Body},
		"metadata": message.Payload,
	})
	if err != nil {
		return fmt.Errorf("marshal whatsapp payload: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return fmt.Errorf("build whatsapp request: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	for key, value := range message.Headers {
		if strings.TrimSpace(key) != "" && strings.TrimSpace(value) != "" {
			req.Header.Set(key, value)
		}
	}

	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("send whatsapp message: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		limited, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("whatsapp provider returned %s: %s", resp.Status, strings.TrimSpace(string(limited)))
	}

	return nil
}

// NtfyChannel publishes messages to a self-hosted ntfy topic.
type NtfyChannel struct {
	BaseURL    string
	Topic      string
	HTTPClient *http.Client
}

// Send posts the message body to /<topic>, using ntfy headers for metadata.
func (c NtfyChannel) Send(ctx context.Context, message Message) error {
	baseURL := strings.TrimSpace(c.BaseURL)
	if baseURL == "" {
		return fmt.Errorf("ntfy base URL is required")
	}
	topic := firstNonEmpty(message.Target, c.Topic)
	if topic == "" {
		return fmt.Errorf("ntfy topic is required")
	}
	endpoint, err := ntfyEndpoint(baseURL, topic)
	if err != nil {
		return err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, strings.NewReader(message.Body))
	if err != nil {
		return fmt.Errorf("build ntfy request: %w", err)
	}
	req.Header.Set("Title", message.Subject)
	req.Header.Set("Content-Type", "text/plain; charset=utf-8")
	for key, value := range message.Headers {
		if strings.TrimSpace(key) != "" && strings.TrimSpace(value) != "" {
			req.Header.Set(key, value)
		}
	}

	client := c.HTTPClient
	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("send ntfy message: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		limited, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return fmt.Errorf("ntfy returned %s: %s", resp.Status, strings.TrimSpace(string(limited)))
	}

	return nil
}

func ntfyEndpoint(baseURL string, topic string) (string, error) {
	parsed, err := url.Parse(baseURL)
	if err != nil {
		return "", fmt.Errorf("parse ntfy base URL: %w", err)
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("ntfy base URL must include scheme and host")
	}
	parsed.Path = path.Join(parsed.Path, strings.Trim(topic, "/"))
	parsed.RawQuery = ""
	parsed.Fragment = ""
	return parsed.String(), nil
}

// SMTPChannel sends digest emails through a plain SMTP server such as MailHog.
type SMTPChannel struct {
	Host     string
	Port     string
	From     string
	SendMail func(addr string, auth smtp.Auth, from string, to []string, msg []byte) error
}

// Send emits an RFC 5322-ish text email. Dev uses MailHog on port 1025.
func (c SMTPChannel) Send(ctx context.Context, message Message) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
	}

	target := strings.TrimSpace(message.Target)
	if target == "" {
		return fmt.Errorf("email target is required")
	}
	from := strings.TrimSpace(c.From)
	if from == "" {
		return fmt.Errorf("email sender is required")
	}
	addr := strings.TrimSpace(c.Host)
	if addr == "" {
		return fmt.Errorf("smtp host is required")
	}
	port := strings.TrimSpace(c.Port)
	if port == "" {
		return fmt.Errorf("smtp port is required")
	}
	addr = addr + ":" + port

	sender := c.SendMail
	if sender == nil {
		sender = smtp.SendMail
	}
	msg := smtpMessage(from, target, message.Subject, message.Body)
	if err := sender(addr, nil, from, []string{target}, msg); err != nil {
		return fmt.Errorf("send email notification: %w", err)
	}
	return nil
}

func smtpMessage(from string, to string, subject string, body string) []byte {
	var b bytes.Buffer
	headers := []struct {
		key   string
		value string
	}{
		{"From", from},
		{"To", to},
		{"Subject", subject},
		{"MIME-Version", "1.0"},
		{"Content-Type", "text/plain; charset=UTF-8"},
	}
	for _, header := range headers {
		b.WriteString(header.key)
		b.WriteString(": ")
		b.WriteString(sanitizeHeader(header.value))
		b.WriteString("\r\n")
	}
	b.WriteString("\r\n")
	b.WriteString(body)
	b.WriteString("\r\n")
	return b.Bytes()
}

func sanitizeHeader(value string) string {
	value = strings.ReplaceAll(value, "\r", " ")
	value = strings.ReplaceAll(value, "\n", " ")
	return strings.TrimSpace(value)
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value != "" {
			return value
		}
	}
	return ""
}
