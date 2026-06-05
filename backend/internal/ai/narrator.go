// Package ai owns alert narration provider selection.
package ai

import (
	"context"
	"fmt"
	"sort"
	"strings"
)

const (
	// ProviderFake selects the deterministic offline narrator.
	ProviderFake = "fake"
	// ProviderAnthropic selects the Claude Messages API narrator.
	ProviderAnthropic = "anthropic"
	// ProviderTemplate marks deterministic fallback narration.
	ProviderTemplate = "template"

	// DefaultAnthropicModel is the default Claude Haiku model used for narration.
	DefaultAnthropicModel = "claude-3-5-haiku-latest"
)

// Config selects the concrete narrator implementation.
type Config struct {
	Provider        string
	Model           string
	AnthropicAPIKey string
}

// Finding is the numeric, structured input available to a narrator.
type Finding struct {
	RuleKey  string             `json:"rule_key"`
	Severity string             `json:"severity"`
	Counts   map[string]float64 `json:"counts"`
	Baseline map[string]float64 `json:"baseline"`
}

// Narration is provider output plus metadata useful for audit and tests.
type Narration struct {
	Text           string
	Provider       string
	Model          string
	Fallback       bool
	FallbackReason string
}

// Narrator turns one structured finding into plain language.
type Narrator interface {
	Narrate(context.Context, Finding) (Narration, error)
}

// NewNarrator selects a narration provider from config.
func NewNarrator(cfg Config) (Narrator, error) {
	provider := strings.ToLower(strings.TrimSpace(cfg.Provider))
	if provider == "" {
		provider = ProviderFake
	}
	model := strings.TrimSpace(cfg.Model)
	if model == "" {
		model = DefaultAnthropicModel
	}

	switch provider {
	case ProviderFake:
		return FakeNarrator{ModelName: "fake-narrator-v1"}, nil
	case ProviderAnthropic:
		if strings.TrimSpace(cfg.AnthropicAPIKey) == "" {
			return nil, fmt.Errorf("anthropic narrator requires an API key")
		}
		return NewAnthropicNarrator(AnthropicConfig{
			APIKey: cfg.AnthropicAPIKey,
			Model:  model,
		}), nil
	default:
		return nil, fmt.Errorf("unsupported narrator provider %q", cfg.Provider)
	}
}

// FakeNarrator is deterministic and offline for tests and local development.
type FakeNarrator struct {
	ModelName string
}

// Narrate returns a stable template and never calls the network.
func (n FakeNarrator) Narrate(ctx context.Context, finding Finding) (Narration, error) {
	if err := ctx.Err(); err != nil {
		return Narration{}, err
	}
	model := strings.TrimSpace(n.ModelName)
	if model == "" {
		model = "fake-narrator-v1"
	}

	return Narration{
		Text:     Template(finding),
		Provider: ProviderFake,
		Model:    model,
	}, nil
}

// Template renders a deterministic, non-accusatory fallback narration.
func Template(finding Finding) string {
	parts := []string{
		fmt.Sprintf("%s produced a %s finding", strings.ReplaceAll(strings.TrimSpace(finding.RuleKey), "_", " "), strings.TrimSpace(finding.Severity)),
	}
	if len(finding.Counts) > 0 {
		parts = append(parts, "counts "+joinNumbers(finding.Counts))
	}
	if len(finding.Baseline) > 0 {
		parts = append(parts, "baseline "+joinNumbers(finding.Baseline))
	}

	return strings.Join(parts, "; ") + "."
}

func joinNumbers(values map[string]float64) string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)

	parts := make([]string, 0, len(keys))
	for _, key := range keys {
		parts = append(parts, fmt.Sprintf("%s=%.2f", key, values[key]))
	}

	return strings.Join(parts, ", ")
}
