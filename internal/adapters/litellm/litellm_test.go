package litellm

import (
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"cobranch.dev/internal/adapters/models"
	"cobranch.dev/internal/services/modelcatalog"
)

// file is a piece of LiteLLM's file, with an entry for each case Parse keeps or leaves out.
const file = `{
  "sample_spec": {"litellm_provider": "one of the providers", "mode": "one of the modes", "input_cost_per_token": 0},
  "claude-opus-5-5": {"litellm_provider": "anthropic", "mode": "chat", "input_cost_per_token": 5e-06, "output_cost_per_token": 2.5e-05,
    "cache_read_input_token_cost": 5e-07, "cache_creation_input_token_cost": 6.25e-06, "input_cost_per_token_above_200k_tokens": 1e-05,
    "max_input_tokens": 1000000, "max_output_tokens": 128000, "deprecation_date": "2027-06-01", "supports_vision": true},
  "gemini/gemini-3-pro": {"litellm_provider": "gemini", "mode": "chat", "input_cost_per_token": 2e-06, "output_cost_per_token": 1.2e-05},
  "gemini-3-pro": {"litellm_provider": "gemini", "mode": "chat", "input_cost_per_token": 0, "output_cost_per_token": 0},
  "deepseek/deepseek-v4": {"litellm_provider": "deepseek", "mode": "chat", "input_cost_per_token": 2.7e-07, "output_cost_per_token": 1.1e-06,
    "output_cost_per_reasoning_token": 1.1e-06, "max_input_tokens": "unlimited",
    "off_peak_pricing": {"windows": [{"start": "16:30", "end": "00:30", "input_cost_per_token": 1.35e-07}]}},
  "deepseek/deepseek-v4-lite": {"litellm_provider": "deepseek", "mode": "chat", "input_cost_per_token": 1e-07, "output_cost_per_token": 2e-07,
    "off_peak_pricing": {"enabled": true}},
  "gpt-5": {"litellm_provider": "openai", "mode": "chat", "input_cost_per_token": 5e-13, "output_cost_per_token": 1.4e-13,
    "cache_read_input_token_cost": -1, "deprecation_date": "soon"},
  "ft:gpt-5": {"litellm_provider": "openai", "mode": "chat", "input_cost_per_token": 1e-06, "output_cost_per_token": 1e-06},
  "text-embedding-4": {"litellm_provider": "openai", "mode": "embedding", "input_cost_per_token": 1e-07, "output_cost_per_token": 0},
  "xai/grok 5": {"litellm_provider": "xai", "mode": "chat", "input_cost_per_token": 1e-06, "output_cost_per_token": 1e-06},
  "xai/grok-5-free": {"litellm_provider": "xai", "mode": "chat", "input_cost_per_token": 1e-06},
  "xai/grok-5-dear": {"litellm_provider": "xai", "mode": "chat", "input_cost_per_token": 1e-06, "output_cost_per_token": 0.02},
  "mistral/mistral-large": {"litellm_provider": "mistral", "mode": "chat", "input_cost_per_token": 1e-06, "output_cost_per_token": 1e-06}
}`

func wantModels() []modelcatalog.Model {
	return []modelcatalog.Model{
		{Provider: "anthropic", Model: "claude-opus-5-5", InputPrice: 5_000_000, OutputPrice: 25_000_000, MaxInputTokens: 1_000_000, MaxOutputTokens: 128_000,
			DeprecationDate: time.Date(2027, 6, 1, 0, 0, 0, 0, time.UTC), Listed: true,
			Prices: json.RawMessage(`{"cache_creation_input_token_cost":6.25e-06,"cache_read_input_token_cost":5e-07,"input_cost_per_token":5e-06,"input_cost_per_token_above_200k_tokens":1e-05,"output_cost_per_token":2.5e-05}`)},
		{Provider: "deepseek", Model: "deepseek-v4", InputPrice: 270_000, OutputPrice: 1_100_000, Listed: true,
			Prices: json.RawMessage(`{"input_cost_per_token":2.7e-07,"off_peak_pricing":{"windows":[{"start":"16:30","end":"00:30","input_cost_per_token":1.35e-07}]},"output_cost_per_reasoning_token":1.1e-06,"output_cost_per_token":1.1e-06}`)},
		{Provider: "deepseek", Model: "deepseek-v4-lite", InputPrice: 100_000, OutputPrice: 200_000, Listed: true,
			Prices: json.RawMessage(`{"input_cost_per_token":1e-07,"output_cost_per_token":2e-07}`)},
		{Provider: "google", Model: "gemini-3-pro", InputPrice: 2_000_000, OutputPrice: 12_000_000, Listed: true,
			Prices: json.RawMessage(`{"input_cost_per_token":2e-06,"output_cost_per_token":1.2e-05}`)},
		{Provider: "openai", Model: "gpt-5", InputPrice: 1, OutputPrice: 0, Listed: true,
			Prices: json.RawMessage(`{"input_cost_per_token":5e-13,"output_cost_per_token":1.4e-13}`)},
	}
}

func TestParse(t *testing.T) {
	got, err := Parse([]byte(file))
	if err != nil {
		t.Fatalf("Parse() = %v", err)
	}
	if want := wantModels(); !reflect.DeepEqual(got, want) {
		t.Errorf("Parse() =\n%s\nwant\n%s", describe(got), describe(want))
	}
	for _, broken := range []string{"", "[]", `{"claude": `} {
		if _, err := Parse([]byte(broken)); err == nil {
			t.Errorf("Parse(%q) read a catalog, want an error", broken)
		}
	}
}

func TestTrim(t *testing.T) {
	trimmed, err := Trim([]byte(file))
	if err != nil {
		t.Fatalf("Trim() = %v", err)
	}
	if strings.Contains(string(trimmed), "supports_vision") || strings.Contains(string(trimmed), "ft:gpt-5") || strings.Contains(string(trimmed), `"gemini-3-pro"`) {
		t.Errorf("Trim() kept what Parse doesn't read:\n%s", trimmed)
	}
	got, err := Parse(trimmed)
	if err != nil || !reflect.DeepEqual(got, wantModels()) {
		t.Errorf("Parse(Trim()) =\n%s, %v\nwant what Parse reads of the whole file", describe(got), err)
	}
}

func TestBundled(t *testing.T) {
	snapshot, err := Bundled()
	if err != nil {
		t.Fatalf("Bundled() = %v", err)
	}
	if len(snapshot.LiteLLMCommit) != 40 || snapshot.TakenAt.IsZero() || len(snapshot.Models) < 100 {
		t.Errorf("Bundled() is commit %q, taken at %v, with %d models; want a commit, a time and LiteLLM's models",
			snapshot.LiteLLMCommit, snapshot.TakenAt, len(snapshot.Models))
	}
	providers := map[string]bool{}
	for _, m := range snapshot.Models {
		providers[m.Provider] = true
	}
	if len(providers) != len(Providers()) {
		t.Errorf("the snapshot has models of %v, want of each of %v", providers, Providers())
	}
}

func TestProviders(t *testing.T) {
	if got, want := Providers(), slices.Sorted(slices.Values(models.Providers())); !slices.Equal(got, want) {
		t.Errorf("Providers() = %v, want the adapters' %v", got, want)
	}
}

// describe writes models one a line, for a failure to show.
func describe(models []modelcatalog.Model) string {
	lines := make([]string, 0, len(models))
	for _, m := range models {
		lines = append(lines, fmt.Sprintf("%+v prices %s", m, m.Prices))
	}
	return strings.Join(lines, "\n")
}
