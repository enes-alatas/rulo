package claude

import (
	"math"
	"testing"
)

// publishedPrices is Anthropic's pricing page (platform.claude.com/docs/
// en/about-claude/pricing), read 2026-12-22: input, output and cache-read
// dollars per million tokens. A row added to Prices needs its row here.
var publishedPrices = map[string]Price{
	"claude-fable-5-2":  {Input: 8, Output: 40, CacheRead: 0.20},
	"claude-mythos-5-2": {Input: 8, Output: 40, CacheRead: 0.20},
	"claude-fable-5-1":  {Input: 10, Output: 50, CacheRead: 0.25},
	"claude-mythos-5-1": {Input: 10, Output: 50, CacheRead: 0.25},
	"claude-fable-5":    {Input: 10, Output: 50, CacheRead: 1},
	"claude-mythos-5":   {Input: 10, Output: 50, CacheRead: 1},
	"claude-opus-5-6":   {Input: 4, Output: 20, CacheRead: 0.20},
	"claude-opus-5-5":   {Input: 4, Output: 20, CacheRead: 0.20},
	"claude-opus-5":     {Input: 5, Output: 25, CacheRead: 0.50},
	"claude-opus-4-8":   {Input: 5, Output: 25, CacheRead: 0.50},
	"claude-opus-4-7":   {Input: 5, Output: 25, CacheRead: 0.50},
	"claude-opus-4-6":   {Input: 5, Output: 25, CacheRead: 0.50},
	"claude-sonnet-5-6": {Input: 2, Output: 10, CacheRead: 0.10},
	"claude-sonnet-5-5": {Input: 2, Output: 10, CacheRead: 0.10},
	"claude-sonnet-5":   {Input: 2, Output: 10, CacheRead: 0.20},
	"claude-sonnet-4-6": {Input: 3, Output: 15, CacheRead: 0.30},
	"claude-haiku-5-5":  {Input: 0.10, Output: 0.50, CacheRead: 0.01},
	"claude-haiku-4-5":  {Input: 1, Output: 5, CacheRead: 0.10},
}

// TestEveryModelIsPricedAsPublished prices a call of each kind of token
// on every model, kept under longPromptTokens so the base card applies,
// and wants the published rate for each.
func TestEveryModelIsPricedAsPublished(t *testing.T) {
	const tokens = 100_000
	for model, published := range publishedPrices {
		for _, kind := range []struct {
			name  string
			usage Usage
			rate  float64
		}{
			{"input", Usage{InputTokens: tokens}, published.Input},
			{"output", Usage{OutputTokens: tokens}, published.Output},
			{"cache read", Usage{CacheReadTokens: tokens}, published.CacheRead},
			{"cache write", Usage{CacheCreationTokens: tokens}, published.Input * 1.25},
		} {
			got, priced := EstimateCost(model, kind.usage)
			if want := kind.rate * tokens / 1e6; !priced || math.Abs(got-want) > 1e-12 {
				t.Errorf("%d %s tokens on %s cost %v (priced %v), want %v", tokens, kind.name, model, got, priced, want)
			}
		}
	}
	for model := range Prices {
		if _, listed := publishedPrices[model]; !listed {
			t.Errorf("%s has a price but no published row to check it against", model)
		}
	}
}

// TestHaikuLongPromptIsPricedAsPublished checks claude-haiku-5-5's
// long-prompt card, which prices a call whose prompt is over
// longPromptTokens at $0.50 input, $2.50 output and $0.05 cache reads.
func TestHaikuLongPromptIsPricedAsPublished(t *testing.T) {
	usage := Usage{InputTokens: 100_000, CacheReadTokens: 100_000, OutputTokens: 1_000}
	got, priced := EstimateCost("claude-haiku-5-5", usage)
	if want := (100_000*0.50 + 100_000*0.05 + 1_000*2.50) / 1e6; !priced || math.Abs(got-want) > 1e-12 {
		t.Errorf("a long claude-haiku-5-5 call costs %v (priced %v), want %v", got, priced, want)
	}
}
