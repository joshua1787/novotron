package ai

import (
	"context"
	"errors"
	"strings"
	"testing"
)

func TestFakeNarratorIsDeterministicAndOffline(t *testing.T) {
	finding := Finding{
		RuleKey:  "discount_exception",
		Severity: "high",
		Counts: map[string]float64{
			"gross_minor":    100000,
			"discount_minor": 30000,
		},
		Baseline: map[string]float64{
			"peer_median_rate": 0.05,
		},
	}

	narrator := FakeNarrator{}
	first, err := narrator.Narrate(context.Background(), finding)
	if err != nil {
		t.Fatalf("fake narrator first call: %v", err)
	}
	second, err := narrator.Narrate(context.Background(), finding)
	if err != nil {
		t.Fatalf("fake narrator second call: %v", err)
	}

	if first != second {
		t.Fatalf("fake narration changed:\nfirst:  %#v\nsecond: %#v", first, second)
	}
	if first.Provider != ProviderFake {
		t.Fatalf("provider = %q, want %q", first.Provider, ProviderFake)
	}
	if !strings.Contains(first.Text, "discount_minor=30000.00") {
		t.Fatalf("text %q does not contain source number", first.Text)
	}
}

func TestNewNarratorSelectsFakeByDefault(t *testing.T) {
	narrator, err := NewNarrator(Config{})
	if err != nil {
		t.Fatalf("new default narrator: %v", err)
	}

	if _, ok := narrator.(FakeNarrator); !ok {
		t.Fatalf("narrator type = %T, want FakeNarrator", narrator)
	}
}

func TestNewNarratorRejectsAnthropicWithoutAPIKey(t *testing.T) {
	_, err := NewNarrator(Config{Provider: ProviderAnthropic})
	if err == nil {
		t.Fatal("NewNarrator accepted anthropic provider without API key")
	}
	if !strings.Contains(err.Error(), "API key") {
		t.Fatalf("error = %q, want API key", err)
	}
}

func TestNewNarratorSelectsAnthropicWithModel(t *testing.T) {
	narrator, err := NewNarrator(Config{
		Provider:        ProviderAnthropic,
		Model:           "claude-test",
		AnthropicAPIKey: "test-key",
	})
	if err != nil {
		t.Fatalf("new anthropic narrator: %v", err)
	}

	anthropic, ok := narrator.(*AnthropicNarrator)
	if !ok {
		t.Fatalf("narrator type = %T, want *AnthropicNarrator", narrator)
	}
	if anthropic.model != "claude-test" {
		t.Fatalf("model = %q, want claude-test", anthropic.model)
	}
}

func TestNarrateValidatedFallsBackOnHallucinatedNumber(t *testing.T) {
	finding := sampleFinding()
	narration := NarrateValidated(context.Background(), fixedNarrator{
		text: "Discount value was 30000.00 against a peer rate of 0.05, with a new 999.00 figure.",
	}, finding)

	if !narration.Fallback {
		t.Fatal("narration did not fall back")
	}
	if !strings.Contains(narration.FallbackReason, "number_not_in_finding") {
		t.Fatalf("fallback reason = %q, want number_not_in_finding", narration.FallbackReason)
	}
	if strings.Contains(narration.Text, "999") {
		t.Fatalf("fallback text retained hallucinated number: %q", narration.Text)
	}
}

func TestNarrateValidatedFallsBackOnBannedWord(t *testing.T) {
	finding := sampleFinding()
	narration := NarrateValidated(context.Background(), fixedNarrator{
		text: "This is fraud because discount_minor was 30000.00.",
	}, finding)

	if !narration.Fallback {
		t.Fatal("narration did not fall back")
	}
	if !strings.Contains(narration.FallbackReason, "banned_word:fraud") {
		t.Fatalf("fallback reason = %q, want banned word", narration.FallbackReason)
	}
	if strings.Contains(strings.ToLower(narration.Text), "fraud") {
		t.Fatalf("fallback text retained banned word: %q", narration.Text)
	}
}

func TestNarrateValidatedPassesValidNarration(t *testing.T) {
	finding := sampleFinding()
	narration := NarrateValidated(context.Background(), fixedNarrator{
		text: "The finding includes discount_minor 30000.00, gross_minor 100000.00, and peer_median_rate 0.05.",
	}, finding)

	if narration.Fallback {
		t.Fatalf("valid narration fell back: %s", narration.FallbackReason)
	}
	if narration.Text == Template(finding) {
		t.Fatal("valid narration was replaced by the deterministic template")
	}
}

func TestNarrateValidatedFallsBackOnProviderError(t *testing.T) {
	finding := sampleFinding()
	narration := NarrateValidated(context.Background(), fixedNarrator{
		err: errors.New("provider down"),
	}, finding)

	if !narration.Fallback {
		t.Fatal("provider error did not fall back")
	}
	if narration.FallbackReason != "provider_error" {
		t.Fatalf("fallback reason = %q, want provider_error", narration.FallbackReason)
	}
}

func sampleFinding() Finding {
	return Finding{
		RuleKey:  "discount_exception",
		Severity: "high",
		Counts: map[string]float64{
			"discount_minor": 30000,
			"gross_minor":    100000,
		},
		Baseline: map[string]float64{
			"peer_median_rate": 0.05,
		},
	}
}

type fixedNarrator struct {
	text string
	err  error
}

func (n fixedNarrator) Narrate(context.Context, Finding) (Narration, error) {
	if n.err != nil {
		return Narration{}, n.err
	}

	return Narration{
		Text:     n.text,
		Provider: "fixed",
		Model:    "fixed-test",
	}, nil
}
