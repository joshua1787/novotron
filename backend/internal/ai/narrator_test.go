package ai

import (
	"context"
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
