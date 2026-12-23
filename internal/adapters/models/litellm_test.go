package models

import (
	"encoding/json"
	"math/big"
	"os"
	"testing"
	"time"

	"cobranch.dev/internal/services/agents"
)

// TestLiteLLMCosts prices sample answers of each provider as Cobranch does, reading each answer as the provider's
// adapter does, and checks the cost against what LiteLLM's calculator says, rounded up to the millionth of a dollar as
// Cobranch rounds it. testdata/litellm/costs.py writes the samples, and names the version of LiteLLM that priced them.
func TestLiteLLMCosts(t *testing.T) {
	raw, err := os.ReadFile("testdata/litellm/costs.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		LiteLLM string `json:"litellm"`
		Samples []struct {
			Name     string          `json:"name"`
			Provider string          `json:"provider"`
			At       time.Time       `json:"at"`
			Answer   json.RawMessage `json:"answer"`
			Prices   json.RawMessage `json:"prices"`
			Cost     string          `json:"cost"`
		} `json:"samples"`
	}
	if err := json.Unmarshal(raw, &file); err != nil {
		t.Fatal(err)
	}
	if len(file.Samples) == 0 {
		t.Fatal("no samples")
	}
	for _, s := range file.Samples {
		u, err := usage(s.Provider, s.Answer)
		if err != nil {
			t.Errorf("%s: %v", s.Name, err)
			continue
		}
		prices, err := agents.ParsePrices(s.Prices)
		if err != nil {
			t.Errorf("%s: %v", s.Name, err)
			continue
		}
		want, err := roundedUpMicros(s.Cost)
		if err != nil {
			t.Errorf("%s: %v", s.Name, err)
			continue
		}
		if got := prices.Cost(s.Provider, u, s.At); got != want {
			t.Errorf("%s: Cost = %d millionths of a dollar, LiteLLM %s says %d (%s)", s.Name, got, file.LiteLLM, want, s.Cost)
		}
	}
}

// roundedUpMicros is dollars, as LiteLLM's calculator writes a cost, in millionths rounded up, past the error its
// floating point leaves in the last of its digits.
func roundedUpMicros(dollars string) (agents.USD, error) {
	micros, ok := new(big.Rat).SetString(dollars)
	if !ok {
		return 0, &json.UnsupportedValueError{Str: dollars}
	}
	micros.Mul(micros, big.NewRat(1_000_000, 1))
	micros.Sub(micros, big.NewRat(1, 1_000_000))
	whole, rest := new(big.Int).QuoRem(micros.Num(), micros.Denom(), new(big.Int))
	if rest.Sign() > 0 {
		whole.Add(whole, big.NewInt(1))
	}
	return agents.USD(whole.Int64()), nil
}
