package agents_test

import (
	"testing"
	"time"

	"cobranch.dev/internal/services/agents"
)

// parsed are the prices raw holds, failing the test when they don't parse.
func parsed(t *testing.T, raw string) agents.Prices {
	t.Helper()
	p, err := agents.ParsePrices([]byte(raw))
	if err != nil {
		t.Fatalf("ParsePrices(%s): %v", raw, err)
	}
	return p
}

// everyKind prices each kind of token apart: $3 a million fresh, $0.30 read from the cache, $3.75 written to it, $6 for
// an hour, $15 written out and $20 thought.
const everyKind = `{"input_cost_per_token": 3e-06, "cache_read_input_token_cost": 3e-07, "cache_creation_input_token_cost": 3.75e-06,
	"cache_creation_input_token_cost_above_1hr": 6e-06, "output_cost_per_token": 1.5e-05, "output_cost_per_reasoning_token": 2e-05}`

// catalogEntry is an entry of LiteLLM's catalog as it writes it: $3 a million tokens read, beside what the model is,
// and costs per search, per image and per video clip, some of them objects.
const catalogEntry = `{"litellm_provider": "anthropic", "mode": "chat", "max_input_tokens": 200000, "supports_vision": true,
	"input_cost_per_token": 3e-06, "output_cost_per_token": 1.5e-05, "input_cost_per_image": 0.0048,
	"search_context_cost_per_query": {"search_context_size_low": 0.01, "search_context_size_medium": 0.01},
	"output_cost_per_video_clip": {"720p": 0.1}, "guardrail_cost_per_unit": {"text": 0.0001}}`

// mixed reads a million tokens, 200000 from the cache and 300000 to it, 100000 of those for an hour, and writes 100000,
// 40000 of them thought.
var mixed = agents.Usage{InputTokens: 1_000_000, CacheReadTokens: 200_000, CacheWriteTokens: 300_000, CacheWrite1hTokens: 100_000,
	OutputTokens: 100_000, ReasoningTokens: 40_000}

func TestPricesCost(t *testing.T) {
	t.Parallel()
	tuesday := time.Date(2026, 12, 15, 9, 0, 0, 0, time.UTC)
	cost := agents.USD(123_456)
	tests := []struct {
		name, prices, provider string
		usage                  agents.Usage
		at                     time.Time
		want                   agents.USD
	}{
		{name: "each kind at its own price", prices: everyKind, usage: mixed,
			want: 1_500_000 + 60_000 + 750_000 + 600_000 + 900_000 + 800_000},
		{name: "without prices of their own, cached input costs what fresh input does, and thinking what output does",
			prices: `{"input_cost_per_token": 3e-06, "output_cost_per_token": 1.5e-05}`, usage: mixed, want: 3_000_000 + 1_500_000},
		{name: "an hour's cache writes without a price of their own cost what writes do",
			prices: `{"input_cost_per_token": 3e-06, "cache_creation_input_token_cost": 3.75e-06, "output_cost_per_token": 1.5e-05}`,
			usage:  agents.Usage{InputTokens: 300_000, CacheWriteTokens: 300_000, CacheWrite1hTokens: 100_000}, want: 1_125_000},
		{name: "a price of 0 holds", prices: `{"input_cost_per_token": 3e-06, "cache_creation_input_token_cost": 0, "output_cost_per_token": 0}`,
			usage: agents.Usage{InputTokens: 1_000_000, CacheWriteTokens: 1_000_000}, want: 0},
		{name: "a part of a millionth rounds up", prices: `{"input_cost_per_token": 1e-09, "output_cost_per_token": 0}`,
			usage: agents.Usage{InputTokens: 1}, want: 1},
		{name: "what the provider's answer says it cost", prices: everyKind,
			usage: agents.Usage{InputTokens: 1_000_000, ProviderCost: &cost}, want: cost},
		{name: "prices of other ways of calling are left out",
			prices: `{"input_cost_per_token": 3e-06, "input_cost_per_token_flex": 1e-06, "input_cost_per_token_above_200k_tokens_batches": 1e-07,
				"output_cost_per_token": 0}`,
			usage: agents.Usage{InputTokens: 1_000_000}, want: 3_000_000},
		{name: "costs other than per token are left out", prices: catalogEntry, usage: agents.Usage{InputTokens: 1_000_000}, want: 3_000_000},
	}
	for _, tt := range tests {
		at := tt.at
		if at.IsZero() {
			at = tuesday
		}
		if got := parsed(t, tt.prices).Cost(tt.provider, tt.usage, at); got != tt.want {
			t.Errorf("%s: Cost = %d, want %d", tt.name, got, tt.want)
		}
	}
}

// tiers price a long call apart: from 100000 tokens of input, and more from 200000, with a cache write of an hour
// priced apart and a tier of its own.
const tiers = `{"input_cost_per_token": 1e-06, "input_cost_per_token_above_100k_tokens": 2e-06, "input_cost_per_token_above_200k_tokens": 4e-06,
	"output_cost_per_token": 1e-05, "output_cost_per_token_above_200k_tokens": 2e-05,
	"cache_read_input_token_cost": 1e-07,
	"cache_creation_input_token_cost": 1.25e-06, "cache_creation_input_token_cost_above_1hr": 2e-06,
	"cache_creation_input_token_cost_above_1hr_above_150000_tokens": 3e-06}`

func TestPricesCostTiers(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, provider string
		usage          agents.Usage
		want           agents.USD
	}{
		{name: "below every tier", usage: agents.Usage{InputTokens: 100_000, OutputTokens: 1_000}, want: 100_000 + 10_000},
		{name: "a tier holds past its tokens", usage: agents.Usage{InputTokens: 100_001, OutputTokens: 1_000}, want: 200_002 + 10_000},
		{name: "the highest tier passed holds, for each price", usage: agents.Usage{InputTokens: 200_001, OutputTokens: 1_000},
			want: 800_004 + 20_000},
		{name: "xAI's tiers hold from their tokens on", provider: "xai", usage: agents.Usage{InputTokens: 200_000, OutputTokens: 1_000},
			want: 800_000 + 20_000},
		{name: "a price without tiers stays", usage: agents.Usage{InputTokens: 300_000, CacheReadTokens: 300_000}, want: 30_000},
		{name: "a cache write's tier is its own", usage: agents.Usage{InputTokens: 160_000, CacheWriteTokens: 160_000, CacheWrite1hTokens: 60_000},
			want: 125_000 + 180_000},
	}
	for _, tt := range tests {
		if got := parsed(t, tiers).Cost(tt.provider, tt.usage, time.Time{}); got != tt.want {
			t.Errorf("%s: Cost = %d, want %d", tt.name, got, tt.want)
		}
	}
}

// offPeak halves input, output and cache reads on weekdays before 01:00, 04:00 to 06:00 and from 10:00, all weekend
// long, and at 22:00 to 02:00 on Mondays.
const offPeak = `{"input_cost_per_token": 2e-06, "output_cost_per_token": 4e-06, "cache_read_input_token_cost": 2e-07,
	"input_cost_per_token_above_200k_tokens": 8e-06,
	"off_peak_pricing": {"input_cost_per_token": 1e-06, "output_cost_per_token": 2e-06,
		"windows": [{"hours_utc": ["00:00-01:00", "04:00-06:00", "10:00-00:00"], "weekdays": [1, 2, 3, 4, 5]},
			{"hours_utc": "00:00-00:00", "weekdays": [6, 7]}]}}`

func TestPricesCostOffPeak(t *testing.T) {
	t.Parallel()
	call := agents.Usage{InputTokens: 1_000_000, OutputTokens: 1_000_000}
	offPeakCost := agents.USD(3_000_000)
	tests := []struct {
		name   string
		prices string
		usage  agents.Usage
		at     time.Time
		want   agents.USD
	}{
		{name: "at peak", prices: offPeak, usage: call, at: time.Date(2026, 12, 15, 9, 59, 0, 0, time.UTC), want: 8_000_000 + 4_000_000},
		{name: "off-peak, from a span's start", prices: offPeak, usage: call, at: time.Date(2026, 12, 15, 4, 0, 0, 0, time.UTC), want: offPeakCost},
		{name: "at peak, from a span's end", prices: offPeak, usage: agents.Usage{InputTokens: 100_000}, at: time.Date(2026, 12, 15, 6, 0, 0, 0, time.UTC),
			want: 200_000},
		{name: "off-peak until midnight", prices: offPeak, usage: call, at: time.Date(2026, 12, 15, 23, 59, 0, 0, time.UTC), want: offPeakCost},
		{name: "off-peak all day long", prices: offPeak, usage: call, at: time.Date(2026, 12, 19, 9, 0, 0, 0, time.UTC), want: offPeakCost},
		{name: "off-peak in another zone's hours", prices: offPeak, usage: call,
			at: time.Date(2026, 12, 15, 12, 0, 0, 0, time.FixedZone("UTC+3", 3*60*60)), want: 8_000_000 + 4_000_000},
		{name: "a price without an off-peak one stays", prices: offPeak, usage: agents.Usage{InputTokens: 100_000, CacheReadTokens: 100_000},
			at: time.Date(2026, 12, 15, 10, 0, 0, 0, time.UTC), want: 20_000},
		{name: "a price that falls back to input's falls back to the off-peak one", prices: pastMidnight,
			usage: agents.Usage{InputTokens: 100_000, CacheReadTokens: 100_000}, at: time.Date(2026, 12, 14, 23, 0, 0, 0, time.UTC), want: 100_000},
		{name: "hours it can't read are at peak", prices: unreadableHours, usage: agents.Usage{InputTokens: 100_000},
			at: time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC), want: 200_000},
		{name: "a span past midnight, before it", prices: pastMidnight, usage: agents.Usage{InputTokens: 100_000},
			at: time.Date(2026, 12, 14, 21, 59, 0, 0, time.UTC), want: 200_000},
		{name: "a span past midnight, in its day's end", prices: pastMidnight, usage: agents.Usage{InputTokens: 100_000},
			at: time.Date(2026, 12, 14, 23, 0, 0, 0, time.UTC), want: 100_000},
		{name: "a span past midnight, in its day's beginning", prices: pastMidnight, usage: agents.Usage{InputTokens: 100_000},
			at: time.Date(2026, 12, 14, 1, 0, 0, 0, time.UTC), want: 100_000},
		{name: "a span past midnight, not the next day", prices: pastMidnight, usage: agents.Usage{InputTokens: 100_000},
			at: time.Date(2026, 12, 15, 1, 0, 0, 0, time.UTC), want: 200_000},
	}
	for _, tt := range tests {
		if got := parsed(t, tt.prices).Cost("deepseek", tt.usage, tt.at); got != tt.want {
			t.Errorf("%s: Cost = %d, want %d", tt.name, got, tt.want)
		}
	}
}

// pastMidnight halves input from 22:00 to 02:00 on Mondays.
const pastMidnight = `{"input_cost_per_token": 2e-06, "output_cost_per_token": 4e-06,
	"off_peak_pricing": {"input_cost_per_token": 1e-06, "windows": [{"hours_utc": ["22:00-02:00"], "weekdays": [1]}]}}`

// unreadableHours have off-peak windows that hold no hours: a weekday past 7, hours that aren't a span and one past
// the day's.
const unreadableHours = `{"input_cost_per_token": 2e-06, "output_cost_per_token": 4e-06,
	"off_peak_pricing": {"input_cost_per_token": 1e-06, "windows": [{"hours_utc": "00:00-00:00", "weekdays": [8]},
		{"hours_utc": "nights", "weekdays": [1]}, {"hours_utc": ["25:00-02:00"], "weekdays": [1]}, "always"]}}`

func TestParsePrices(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, raw string
		valid     bool
	}{
		{name: "prices", raw: everyKind, valid: true},
		{name: "off-peak prices", raw: offPeak, valid: true},
		{name: "what else an entry holds", raw: `{"input_cost_per_token": 1e-06, "litellm_provider": "anthropic", "off_peak_pricing": null}`,
			valid: true},
		{name: "costs other than per token, some of them objects", raw: catalogEntry, valid: true},
		{name: "not JSON", raw: `{`},
		{name: "a price that isn't a number", raw: `{"input_cost_per_token": "cheap"}`},
		{name: "a price below 0", raw: `{"input_cost_per_token": -1e-06}`},
		{name: "an off-peak price below 0", raw: `{"off_peak_pricing": {"input_cost_per_token": -1, "windows": []}}`},
		{name: "off-peak hours it can't read", raw: unreadableHours, valid: true},
		{name: "off-peak prices that aren't an object", raw: `{"off_peak_pricing": []}`},
	}
	for _, tt := range tests {
		if _, err := agents.ParsePrices([]byte(tt.raw)); (err == nil) != tt.valid {
			t.Errorf("%s: ParsePrices(%s) = %v, want valid %t", tt.name, tt.raw, err, tt.valid)
		}
	}
}

func TestPricesList(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name   string
		prices agents.Prices
		want   agents.ListPrices
	}{
		{name: "each kind its own", prices: parsed(t, everyKind),
			want: agents.ListPrices{Input: 3_000_000, CacheRead: 300_000, CacheWrite: 3_750_000, Output: 15_000_000}},
		{name: "a cache's at fresh input's", prices: parsed(t, catalogEntry),
			want: agents.ListPrices{Input: 3_000_000, CacheRead: 3_000_000, CacheWrite: 3_000_000, Output: 15_000_000}},
		{name: "short of every tier", prices: parsed(t, tiers), want: agents.ListPrices{Input: 1_000_000, CacheRead: 100_000,
			CacheWrite: 1_250_000, Output: 10_000_000}},
		{name: "at peak", prices: parsed(t, offPeak), want: agents.ListPrices{Input: 2_000_000, CacheRead: 200_000, CacheWrite: 2_000_000,
			Output: 4_000_000}},
		{name: "a part of a millionth rounds up", prices: parsed(t, `{"input_cost_per_token": 1e-13, "output_cost_per_token": 0}`),
			want: agents.ListPrices{Input: 1, CacheRead: 1, CacheWrite: 1}},
		{name: "as listed", prices: agents.PricesPerMillion(agents.ListPrices{Input: 2, CacheWrite: 5, Output: 9}),
			want: agents.ListPrices{Input: 2, CacheRead: 2, CacheWrite: 5, Output: 9}},
		{name: "none", want: agents.ListPrices{}},
	}
	for _, tt := range tests {
		if got := tt.prices.List("anthropic"); got != tt.want {
			t.Errorf("%s: List() = %+v, want %+v", tt.name, got, tt.want)
		}
	}
}
