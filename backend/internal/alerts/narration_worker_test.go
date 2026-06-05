package alerts

import (
	"context"
	"errors"
	"strings"
	"testing"

	"novotron/backend/internal/ai"
)

func TestBuildAlertNarrationFallsBackWhenProviderErrors(t *testing.T) {
	row := alertNarrationRow{
		RuleKey:  "discount_exception",
		Severity: "high",
		Evidence: map[string]any{
			"rule_key": "discount_exception",
			"counts": map[string]any{
				"discount_minor": 30000,
				"gross_minor":    100000,
			},
			"baseline": map[string]any{
				"peer_median_rate": 0.05,
			},
		},
	}

	summary, evidence, err := buildAlertNarration(context.Background(), failingNarrator{}, row)
	if err != nil {
		t.Fatalf("build alert narration: %v", err)
	}
	if summary == "" {
		t.Fatal("summary is empty")
	}
	if strings.Contains(summary, "provider generated text") {
		t.Fatalf("summary = %q, want template fallback", summary)
	}
	if !strings.Contains(summary, "discount exception produced a high finding") {
		t.Fatalf("summary = %q, want deterministic template", summary)
	}

	narration := evidence["narration"].(map[string]any)
	if narration["provider"] != ai.ProviderTemplate {
		t.Fatalf("provider = %#v, want template", narration["provider"])
	}
	if narration["fallback"] != true {
		t.Fatalf("fallback = %#v, want true", narration["fallback"])
	}
	if narration["fallback_reason"] != "provider_error" {
		t.Fatalf("fallback_reason = %#v, want provider_error", narration["fallback_reason"])
	}
}

func TestBuildAlertNarrationKeepsValidProviderText(t *testing.T) {
	expected := "The finding includes discount_minor 30000.00, gross_minor 100000.00, and peer_median_rate 0.05."
	row := alertNarrationRow{
		RuleKey:  "discount_exception",
		Severity: "high",
		Evidence: map[string]any{
			"counts": map[string]any{
				"discount_minor": 30000.0,
				"gross_minor":    100000.0,
			},
			"baseline": map[string]any{
				"peer_median_rate": 0.05,
			},
		},
	}

	summary, evidence, err := buildAlertNarration(context.Background(), validNarrator{text: expected}, row)
	if err != nil {
		t.Fatalf("build alert narration: %v", err)
	}
	if summary != expected {
		t.Fatalf("summary = %q, want provider text %q", summary, expected)
	}

	narration := evidence["narration"].(map[string]any)
	if narration["fallback"] != false {
		t.Fatalf("fallback = %#v, want false", narration["fallback"])
	}
	if narration["provider"] != "valid-test" {
		t.Fatalf("provider = %#v, want valid-test", narration["provider"])
	}
}

func TestNormalizeNarrationLimitBounds(t *testing.T) {
	if got := normalizeNarrationLimit(0); got != defaultNarrationLimit {
		t.Fatalf("limit 0 = %d, want default %d", got, defaultNarrationLimit)
	}
	if got := normalizeNarrationLimit(maxNarrationLimit + 1); got != maxNarrationLimit {
		t.Fatalf("limit over max = %d, want %d", got, maxNarrationLimit)
	}
	if got := normalizeNarrationLimit(7); got != 7 {
		t.Fatalf("limit 7 = %d, want 7", got)
	}
}

type failingNarrator struct{}

func (failingNarrator) Narrate(context.Context, ai.Finding) (ai.Narration, error) {
	return ai.Narration{}, errors.New("provider unavailable")
}

type validNarrator struct {
	text string
}

func (n validNarrator) Narrate(context.Context, ai.Finding) (ai.Narration, error) {
	return ai.Narration{
		Text:     n.text,
		Provider: "valid-test",
		Model:    "valid-model",
	}, nil
}
