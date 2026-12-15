// Package litellm reads LiteLLM's catalog of models and prices, model_prices_and_context_window.json in
// https://github.com/BerriAI/litellm, into the installation's model catalog: from a URL, as maintenance and the Admin
// server sync it (Source), and from the snapshot each release carries (Bundled). The file is someone else's data: it
// is read within the catalog's bounds, and whatever falls outside them is left out.
package litellm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"cobranch.dev/internal/services/modelcatalog"
)

// providerNames maps LiteLLM's litellm_provider to Cobranch's name for it, for each provider Cobranch has adapters for.
var providerNames = map[string]string{"anthropic": "anthropic", "deepseek": "deepseek", "gemini": "google", "openai": "openai", "xai": "xai"}

// Providers lists Cobranch's names of the providers whose models the catalog reads.
func Providers() []string {
	names := make([]string, 0, len(providerNames))
	for _, name := range providerNames {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// The fields of an entry the catalog reads beside its prices, and the bounds of what it keeps.
const (
	fieldProvider        = "litellm_provider"
	fieldMode            = "mode"
	fieldInputPrice      = "input_cost_per_token"
	fieldOutputPrice     = "output_cost_per_token"
	fieldMaxInputTokens  = "max_input_tokens"
	fieldMaxOutputTokens = "max_output_tokens"
	fieldDeprecationDate = "deprecation_date"
	fieldOffPeak         = "off_peak_pricing"
	// maxTokens is the largest token limit kept, far beyond any model's.
	maxTokens = 1 << 40
	// maxOffPeak is the largest off-peak pricing kept, in bytes of compact JSON, and maxDepth how deep it nests.
	maxOffPeak = 4 << 10
	maxDepth   = 4
	// maxText is the longest string kept within off-peak pricing, and maxNumber its largest number.
	maxText   = 100
	maxNumber = 1_000_000
)

// perMillion converts LiteLLM's dollars per token into Cobranch's millionths of a dollar per million tokens.
var perMillion = big.NewRat(1_000_000_000_000, 1)

// maxTokenPrice is modelcatalog.MaxPrice in dollars per token, the highest a price field may hold.
var maxTokenPrice = new(big.Rat).Quo(big.NewRat(modelcatalog.MaxPrice, 1), perMillion)

// entry is one of the file's entries, its fields as the file writes them.
type entry map[string]json.RawMessage

// picked is an entry the catalog keeps, by its key in the file, with the fields it reads and the model they make.
type picked struct {
	key    string
	fields entry
	model  modelcatalog.Model
	// prefixed is whether its key carries LiteLLM's prefix for its provider, such as gemini/.
	prefixed bool
}

// Parse reads LiteLLM's file into the catalog's models, sorted by provider and name: the entries of the providers
// Cobranch has adapters for whose mode is chat and that price input and output tokens, fine-tunes (ft:) left out, and
// LiteLLM's provider prefix dropped from their names. A model listed with and without the prefix counts once, as the
// prefixed entry, which LiteLLM itself reads first for a provider's model. An entry outside the catalog's bounds is
// left out; a price field outside them is left out of its prices.
func Parse(file []byte) ([]modelcatalog.Model, error) {
	kept, err := pick(file)
	if err != nil {
		return nil, err
	}
	models := make([]modelcatalog.Model, 0, len(kept))
	for _, p := range kept {
		models = append(models, p.model)
	}
	return models, nil
}

// Trim writes the entries of LiteLLM's file that Parse keeps, each with only the fields it reads, as one JSON object:
// a file Parse reads into the same models, for the snapshot a release carries.
func Trim(file []byte) (json.RawMessage, error) {
	kept, err := pick(file)
	if err != nil {
		return nil, err
	}
	entries := make(map[string]entry, len(kept))
	for _, p := range kept {
		entries[p.key] = p.fields
	}
	trimmed, err := json.MarshalIndent(entries, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("writing the trimmed file: %w", err)
	}
	return trimmed, nil
}

// pick reads the entries the catalog keeps, one per provider's model, sorted by provider and name.
func pick(file []byte) ([]picked, error) {
	var entries map[string]json.RawMessage
	if err := json.Unmarshal(file, &entries); err != nil {
		return nil, fmt.Errorf("reading LiteLLM's file: %w", err)
	}
	byModel := map[[2]string]picked{}
	for key, raw := range entries {
		var fields entry
		if json.Unmarshal(raw, &fields) != nil {
			continue // not an entry, such as a comment
		}
		p, ok := read(key, fields)
		if !ok {
			continue
		}
		id := [2]string{p.model.Provider, p.model.Model}
		if held, ok := byModel[id]; ok && held.prefixed {
			continue
		}
		byModel[id] = p
	}
	kept := make([]picked, 0, len(byModel))
	for _, p := range byModel {
		kept = append(kept, p)
	}
	slices.SortFunc(kept, func(a, b picked) int {
		return strings.Compare(a.model.Provider+"\x00"+a.model.Model, b.model.Provider+"\x00"+b.model.Model)
	})
	return kept, nil
}

// read reads the entry at key into a model, with the fields it read, or reports that the catalog doesn't keep it.
func read(key string, fields entry) (picked, bool) {
	litellmProvider, mode := text(fields[fieldProvider]), text(fields[fieldMode])
	provider, ok := providerNames[litellmProvider]
	if !ok || mode != "chat" || strings.HasPrefix(key, "ft:") {
		return picked{}, false
	}
	name, prefixed := strings.CutPrefix(key, litellmProvider+"/")
	if !modelcatalog.ValidName(name) {
		return picked{}, false
	}
	kept := entry{fieldProvider: fields[fieldProvider], fieldMode: fields[fieldMode]}
	prices := entry{}
	for field, raw := range fields {
		if strings.Contains(field, "cost") && strings.Contains(field, "token") && price(raw) != nil {
			prices[field] = compact(raw)
		}
	}
	input, output := price(prices[fieldInputPrice]), price(prices[fieldOutputPrice])
	if input == nil || output == nil {
		return picked{}, false
	}
	if raw, ok := fields[fieldOffPeak]; ok && plain(raw, 0) && len(compact(raw)) <= maxOffPeak {
		prices[fieldOffPeak] = compact(raw)
	}
	m := modelcatalog.Model{Provider: provider, Model: name, InputPrice: millionths(input), OutputPrice: millionths(output), Listed: true}
	var err error
	if m.Prices, err = json.Marshal(prices); err != nil {
		return picked{}, false
	}
	for field, raw := range prices {
		kept[field] = raw
	}
	m.MaxInputTokens = tokens(fields[fieldMaxInputTokens], kept, fieldMaxInputTokens)
	m.MaxOutputTokens = tokens(fields[fieldMaxOutputTokens], kept, fieldMaxOutputTokens)
	if day, err := time.Parse(time.DateOnly, text(fields[fieldDeprecationDate])); err == nil {
		m.DeprecationDate = day
		kept[fieldDeprecationDate] = fields[fieldDeprecationDate]
	}
	return picked{key: key, fields: kept, model: m, prefixed: prefixed}, true
}

// text is raw's string, or "" for anything else.
func text(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) != nil {
		return ""
	}
	return s
}

// price is raw's price in dollars per token, exactly as written, or nil unless it is a number within the catalog's
// bounds.
func price(raw json.RawMessage) *big.Rat {
	var n json.Number
	if len(raw) == 0 || json.Unmarshal(raw, &n) != nil {
		return nil
	}
	r, ok := new(big.Rat).SetString(n.String())
	if !ok || r.Sign() < 0 || r.Cmp(maxTokenPrice) > 0 {
		return nil
	}
	return r
}

// millionths converts a price in dollars per token into millionths of a dollar per million tokens, rounded to the
// nearest.
func millionths(perToken *big.Rat) int64 {
	scaled := new(big.Rat).Mul(perToken, perMillion)
	scaled.Add(scaled, big.NewRat(1, 2))
	return new(big.Int).Quo(scaled.Num(), scaled.Denom()).Int64()
}

// tokens is raw's token limit, which it adds to kept as field, or 0 unless it is a whole number from 1 to maxTokens.
func tokens(raw json.RawMessage, kept entry, field string) int64 {
	var n int64
	if len(raw) == 0 || json.Unmarshal(raw, &n) != nil || n < 1 || n > maxTokens {
		return 0
	}
	kept[field] = raw
	return n
}

// plain reports whether raw, at depth, is plain data: objects and arrays nested at most maxDepth deep, of strings of at
// most maxText characters and numbers from 0 to maxNumber, and of prices within the catalog's bounds under a field
// whose name holds "cost".
func plain(raw json.RawMessage, depth int) bool {
	raw = bytes.TrimSpace(raw)
	if len(raw) == 0 || depth > maxDepth {
		return false
	}
	switch raw[0] {
	case '{':
		return plainObject(raw, depth)
	case '[':
		return plainArray(raw, depth)
	case '"':
		var s string
		return json.Unmarshal(raw, &s) == nil && utf8.RuneCountInString(s) <= maxText
	}
	var n json.Number
	if json.Unmarshal(raw, &n) != nil {
		return false
	}
	f, err := n.Float64()
	return err == nil && f >= 0 && f <= maxNumber
}

// plainObject reports whether raw, an object at depth, holds plain data, and a price within bounds under each field
// whose name holds "cost".
func plainObject(raw json.RawMessage, depth int) bool {
	var object map[string]json.RawMessage
	if json.Unmarshal(raw, &object) != nil {
		return false
	}
	for field, v := range object {
		if strings.Contains(field, "cost") && price(v) == nil || !plain(v, depth+1) {
			return false
		}
	}
	return true
}

// plainArray reports whether raw, an array at depth, holds plain data.
func plainArray(raw json.RawMessage, depth int) bool {
	var array []json.RawMessage
	if json.Unmarshal(raw, &array) != nil {
		return false
	}
	for _, v := range array {
		if !plain(v, depth+1) {
			return false
		}
	}
	return true
}

// compact is raw without insignificant spaces, as the catalog keeps it.
func compact(raw json.RawMessage) json.RawMessage {
	var b bytes.Buffer
	if json.Compact(&b, raw) != nil {
		return raw
	}
	return b.Bytes()
}
