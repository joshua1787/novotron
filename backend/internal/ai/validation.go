package ai

import (
	"context"
	"fmt"
	"math"
	"regexp"
	"sort"
	"strconv"
	"strings"
)

const fallbackModel = "deterministic-template-v1"

var numberPattern = regexp.MustCompile(`[-+]?\d+(?:\.\d+)?%?`)

// NarrateValidated returns provider text only when it uses allowed numbers and no banned words.
func NarrateValidated(ctx context.Context, narrator Narrator, finding Finding) Narration {
	fallback := TemplateNarration(finding, "")
	if narrator == nil {
		return fallback
	}

	narration, err := narrator.Narrate(ctx, finding)
	if err != nil {
		return TemplateNarration(finding, "provider_error")
	}
	narration.Text = strings.TrimSpace(narration.Text)
	if err := Validate(narration.Text, finding); err != nil {
		return TemplateNarration(finding, err.Error())
	}

	return narration
}

// TemplateNarration returns the deterministic fallback narration with audit metadata.
func TemplateNarration(finding Finding, reason string) Narration {
	return Narration{
		Text:           Template(finding),
		Provider:       ProviderTemplate,
		Model:          fallbackModel,
		Fallback:       true,
		FallbackReason: strings.TrimSpace(reason),
	}
}

// Validate rejects accusation language and numbers outside the structured finding.
func Validate(text string, finding Finding) error {
	text = strings.TrimSpace(text)
	if text == "" {
		return fmt.Errorf("empty_narration")
	}
	if word := bannedWord(text); word != "" {
		return fmt.Errorf("banned_word:%s", word)
	}

	allowed := allowedNumbers(finding)
	for _, token := range numberPattern.FindAllString(text, -1) {
		parsed, err := strconv.ParseFloat(strings.TrimSuffix(token, "%"), 64)
		if err != nil {
			return fmt.Errorf("invalid_number:%s", token)
		}
		if !numberAllowed(parsed, allowed) {
			return fmt.Errorf("number_not_in_finding:%s", token)
		}
	}

	return nil
}

func bannedWord(text string) string {
	lower := strings.ToLower(text)
	for _, word := range []string{"theft", "fraud", "steal", "guilty"} {
		if strings.Contains(lower, word) {
			return word
		}
	}

	return ""
}

func allowedNumbers(finding Finding) []float64 {
	values := make([]float64, 0, len(finding.Counts)+len(finding.Baseline))
	for _, value := range finding.Counts {
		values = append(values, value)
	}
	for _, value := range finding.Baseline {
		values = append(values, value)
	}
	sort.Float64s(values)

	return values
}

func numberAllowed(value float64, allowed []float64) bool {
	const tolerance = 0.005
	for _, candidate := range allowed {
		if math.Abs(value-candidate) <= tolerance {
			return true
		}
	}

	return false
}
