package ai

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

const anthropicMessagesURL = "https://api.anthropic.com/v1/messages"

// AnthropicConfig contains Claude Messages API settings.
type AnthropicConfig struct {
	APIKey string
	Model  string
	Client *http.Client
}

// AnthropicNarrator calls the Claude Messages API.
type AnthropicNarrator struct {
	apiKey string
	model  string
	client *http.Client
	url    string
}

// NewAnthropicNarrator creates a Claude-backed narrator.
func NewAnthropicNarrator(cfg AnthropicConfig) *AnthropicNarrator {
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = DefaultAnthropicModel
	}
	client := cfg.Client
	if client == nil {
		client = &http.Client{Timeout: 20 * time.Second}
	}

	return &AnthropicNarrator{
		apiKey: strings.TrimSpace(cfg.APIKey),
		model:  model,
		client: client,
		url:    anthropicMessagesURL,
	}
}

// Narrate sends the structured finding to Claude and returns the first text block.
func (n *AnthropicNarrator) Narrate(ctx context.Context, finding Finding) (Narration, error) {
	if n == nil {
		return Narration{}, fmt.Errorf("anthropic narrator is nil")
	}
	if n.apiKey == "" {
		return Narration{}, fmt.Errorf("anthropic narrator requires an API key")
	}
	body, err := json.Marshal(anthropicRequest{
		Model:     n.model,
		MaxTokens: 180,
		System:    "You narrate restaurant operations findings. Restate only the provided numbers in plain language. Do not make verdicts, accusations, or conclusions.",
		Messages: []anthropicMessage{{
			Role: "user",
			Content: []anthropicContent{{
				Type: "text",
				Text: buildPrompt(finding),
			}},
		}},
	})
	if err != nil {
		return Narration{}, fmt.Errorf("encode anthropic request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.url, bytes.NewReader(body))
	if err != nil {
		return Narration{}, fmt.Errorf("create anthropic request: %w", err)
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("x-api-key", n.apiKey)

	resp, err := n.client.Do(req)
	if err != nil {
		return Narration{}, fmt.Errorf("call anthropic messages api: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	respBody, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return Narration{}, fmt.Errorf("read anthropic response: %w", err)
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return Narration{}, fmt.Errorf("anthropic messages api returned %s: %s", resp.Status, strings.TrimSpace(string(respBody)))
	}

	var decoded anthropicResponse
	if err := json.Unmarshal(respBody, &decoded); err != nil {
		return Narration{}, fmt.Errorf("decode anthropic response: %w", err)
	}
	text := strings.TrimSpace(decoded.firstText())
	if text == "" {
		return Narration{}, fmt.Errorf("anthropic response did not include text")
	}

	return Narration{
		Text:     text,
		Provider: ProviderAnthropic,
		Model:    n.model,
	}, nil
}

func buildPrompt(finding Finding) string {
	body, err := json.Marshal(finding)
	if err != nil {
		return "{}"
	}

	return "Narrate this structured finding using only the numbers present in the JSON. Return one short paragraph.\n" + string(body)
}

type anthropicRequest struct {
	Model     string             `json:"model"`
	MaxTokens int                `json:"max_tokens"`
	System    string             `json:"system"`
	Messages  []anthropicMessage `json:"messages"`
}

type anthropicMessage struct {
	Role    string             `json:"role"`
	Content []anthropicContent `json:"content"`
}

type anthropicContent struct {
	Type string `json:"type"`
	Text string `json:"text"`
}

type anthropicResponse struct {
	Content []anthropicContent `json:"content"`
}

func (r anthropicResponse) firstText() string {
	for _, content := range r.Content {
		if content.Type == "text" {
			return content.Text
		}
	}

	return ""
}
