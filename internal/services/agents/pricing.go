package agents

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"math/big"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// The prices of each kind of token, as LiteLLM's catalog of models names them, in dollars per token.
const (
	priceInput      = "input_cost_per_token"
	priceOutput     = "output_cost_per_token"
	priceReasoning  = "output_cost_per_reasoning_token"
	priceCacheRead  = "cache_read_input_token_cost"
	priceCacheWrite = "cache_creation_input_token_cost"
	// priceCacheWrite1h is what writing a token to the cache costs when it stays there an hour rather than the
	// provider's default few minutes.
	priceCacheWrite1h = "cache_creation_input_token_cost_above_1hr"
	// offPeakPricing holds the prices a provider charges in its off-peak hours, and those hours.
	offPeakPricing = "off_peak_pricing"
)

// Prices are what each kind of token of a model costs, as LiteLLM's catalog of models prices it
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/agents.mdx, "Spend and caps"): its
// prices by their names, each in dollars per token and exact, and the prices its provider charges in its off-peak
// hours, with those hours. A price of a long call, one whose input passes a number of tokens, is named after the
// plain one: input_cost_per_token_above_200k_tokens. The zero Prices price every token at nothing.
type Prices struct {
	perToken map[string]*big.Rat
	offPeak  offPeak
}

// offPeak is what a provider charges in its off-peak hours: the prices that differ then, and the hours.
type offPeak struct {
	perToken map[string]*big.Rat
	windows  []offPeakWindow
}

// offPeakWindow is when off-peak prices hold: on some days of the week, in some spans of their hours, in UTC.
type offPeakWindow struct {
	weekdays []time.Weekday
	// spans are each a start and an end in minutes from midnight; an end at or before its start runs on past
	// midnight, and an end at midnight ends the day.
	spans [][2]int
}

// tierKey is the name of a price that holds once a call's input passes a number of tokens: the plain price's name,
// _above_, the number, in thousands with k, and _tokens.
var tierKey = regexp.MustCompile(`^(.+)_above_(\d+)(k?)_tokens$`)

// ParsePrices reads a model's prices per token as LiteLLM's catalog writes them, numbers by names that hold "cost" and
// "token", with the off-peak prices under off_peak_pricing; it ignores what else the entry holds, such as a price per
// query or per image, and refuses a price per token that isn't a number of 0 or more.
func ParsePrices(raw []byte) (Prices, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return Prices{}, fmt.Errorf("reading the prices: %w", err)
	}
	perToken, err := parsePerToken(fields)
	if err != nil {
		return Prices{}, err
	}
	p := Prices{perToken: perToken}
	if off, ok := fields[offPeakPricing]; ok && !bytes.Equal(bytes.TrimSpace(off), []byte("null")) {
		if p.offPeak, err = parseOffPeak(off); err != nil {
			return Prices{}, err
		}
	}
	return p, nil
}

// parsePerToken reads the prices per token among fields, which are those whose names hold "cost" and "token": the
// rest it ignores.
func parsePerToken(fields map[string]json.RawMessage) (map[string]*big.Rat, error) {
	out := map[string]*big.Rat{}
	for name, value := range fields {
		if !strings.Contains(name, "cost") || !strings.Contains(name, "token") {
			continue
		}
		var number json.Number
		if err := json.Unmarshal(value, &number); err != nil {
			return nil, fmt.Errorf("reading price %s, %s: not a number", name, value)
		}
		price, ok := new(big.Rat).SetString(number.String())
		if !ok || price.Sign() < 0 {
			return nil, fmt.Errorf("reading price %s, %s: not a number of 0 or more", name, number)
		}
		out[name] = price
	}
	return out, nil
}

// parseOffPeak reads off-peak prices and the hours they hold in, as LiteLLM's catalog writes them: the prices beside a
// list of windows, each with weekdays from 1, Monday, to 7, and spans of hours such as 10:00-00:00, one or a list. As
// LiteLLM's calculator does, it leaves out a window, a weekday or a span it can't read, whose hours are then at peak.
func parseOffPeak(raw json.RawMessage) (offPeak, error) {
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(raw, &fields); err != nil {
		return offPeak{}, fmt.Errorf("reading the off-peak prices: %w", err)
	}
	perToken, err := parsePerToken(fields)
	if err != nil {
		return offPeak{}, fmt.Errorf("reading the off-peak prices: %w", err)
	}
	out := offPeak{perToken: perToken}
	var windows []json.RawMessage
	_ = json.Unmarshal(fields["windows"], &windows) // windows that aren't a list hold no hours
	for _, w := range windows {
		out.windows = append(out.windows, parseOffPeakWindow(w))
	}
	return out, nil
}

// parseOffPeakWindow reads one window of off-peak hours, leaving out what of it it can't read.
func parseOffPeakWindow(raw json.RawMessage) offPeakWindow {
	var fields struct {
		Weekdays []json.RawMessage `json:"weekdays"`
		Hours    json.RawMessage   `json:"hours_utc"`
	}
	var out offPeakWindow
	if json.Unmarshal(raw, &fields) != nil {
		return out
	}
	for _, raw := range fields.Weekdays {
		var d int
		if json.Unmarshal(raw, &d) == nil && d >= 1 && d <= 7 {
			out.weekdays = append(out.weekdays, time.Weekday(d%7))
		}
	}
	var spans []string
	if json.Unmarshal(fields.Hours, &spans) != nil {
		var one string
		if json.Unmarshal(fields.Hours, &one) == nil {
			spans = []string{one}
		}
	}
	for _, s := range spans {
		if span, ok := parseSpan(s); ok {
			out.spans = append(out.spans, span)
		}
	}
	return out
}

// parseSpan reads a span of hours such as 04:00-06:30 into its start and end, in minutes from midnight, and whether it
// could.
func parseSpan(s string) ([2]int, bool) {
	from, to, ok := strings.Cut(s, "-")
	if !ok {
		return [2]int{}, false
	}
	var out [2]int
	for i, clock := range []string{from, to} {
		t, err := time.Parse("15:04", strings.TrimSpace(clock))
		if err != nil {
			return [2]int{}, false
		}
		out[i] = t.Hour()*60 + t.Minute()
	}
	return out, true
}

// ListPrices are what a million tokens of each kind of a model cost in a call short of its long-call tiers, outside
// off-peak hours: what a list of models shows. A kind without a price of its own shows the one it costs.
type ListPrices struct {
	// Input is fresh input's: tokens read neither from the provider's cache nor written to it.
	Input USD
	// CacheRead and CacheWrite are those read from the provider's cache, and written to it for its default few minutes.
	CacheRead  USD
	CacheWrite USD
	Output     USD
}

// List is what a million tokens of each kind of a model of provider cost at the prices, as ListPrices says, rounded up
// to the next millionth of a dollar.
func (p Prices) List(provider string) ListPrices {
	r := p.rates(provider, 0, false)
	perMillion := func(price *big.Rat) USD { return roundedUp(new(big.Rat).Mul(price, big.NewRat(1_000_000_000_000, 1))) }
	return ListPrices{Input: perMillion(r.input), CacheRead: perMillion(r.cacheRead), CacheWrite: perMillion(r.cacheWrite),
		Output: perMillion(r.output)}
}

// PricesPerMillion are the prices l lists, each what a million tokens of its kind cost, with none for a long call or
// off-peak hours, and a cache read or write without one, 0, at fresh input's.
func PricesPerMillion(l ListPrices) Prices {
	perMillion := func(u USD) *big.Rat { return big.NewRat(int64(u), 1_000_000_000_000) }
	p := Prices{perToken: map[string]*big.Rat{priceInput: perMillion(l.Input), priceOutput: perMillion(l.Output)}}
	if l.CacheRead > 0 {
		p.perToken[priceCacheRead] = perMillion(l.CacheRead)
	}
	if l.CacheWrite > 0 {
		p.perToken[priceCacheWrite] = perMillion(l.CacheWrite)
	}
	return p
}

// Cost is what a call costs that used u's tokens of a model of provider at the prices, made at, rounded up to the next
// millionth of a dollar, or what the provider's answer says it cost when it does: each kind of token at its own price,
// that of a long call once the call's input passes its tier's tokens, and the provider's off-peak price when made in
// its off-peak hours. A kind without a price of its own costs what fresh input does, or the cache write's for a write
// that stays an hour, and thinking what output does.
func (p Prices) Cost(provider string, u Usage, at time.Time) USD {
	if u.ProviderCost != nil {
		return *u.ProviderCost
	}
	r := p.rates(provider, u.InputTokens, p.offPeak.holds(at))
	fresh := max(u.InputTokens-u.CacheReadTokens-u.CacheWriteTokens, 0)
	shortWrites := max(u.CacheWriteTokens-u.CacheWrite1hTokens, 0)
	text := max(u.OutputTokens-u.ReasoningTokens, 0)
	total := new(big.Rat)
	for _, line := range []struct {
		tokens int64
		price  *big.Rat
	}{
		{fresh, r.input}, {u.CacheReadTokens, r.cacheRead}, {shortWrites, r.cacheWrite},
		{u.CacheWrite1hTokens, r.cacheWrite1h},
		{text, r.output}, {u.ReasoningTokens, r.reasoning},
	} {
		total.Add(total, new(big.Rat).Mul(big.NewRat(line.tokens, 1), line.price))
	}
	return roundedUp(total.Mul(total, big.NewRat(1_000_000, 1)))
}

// roundedUp is an amount of millionths of a dollar rounded up to the next whole one, or the most there is past it.
func roundedUp(micros *big.Rat) USD {
	whole, rest := new(big.Int).QuoRem(micros.Num(), micros.Denom(), new(big.Int))
	if rest.Sign() > 0 {
		whole.Add(whole, big.NewInt(1))
	}
	if !whole.IsInt64() {
		return USD(math.MaxInt64)
	}
	return USD(whole.Int64())
}

// rates are what a token of each kind costs in one call, in dollars.
type rates struct {
	input, cacheRead, cacheWrite, cacheWrite1h, output, reasoning *big.Rat
}

// rates are the prices of a call that read input tokens of a model of provider, in its provider's off-peak hours or
// not: each kind's own, or the one it falls back to.
func (p Prices) rates(provider string, input int64, offPeak bool) rates {
	// xAI's tiers hold from their number of tokens on, every other provider's past it.
	inclusive := provider == "xai"
	price := func(name string, fallback *big.Rat) *big.Rat {
		if offPeak {
			if v := tiered(p.offPeak.perToken, name, input, inclusive); v != nil {
				return v
			}
		}
		if v := tiered(p.perToken, name, input, inclusive); v != nil {
			return v
		}
		if fallback == nil {
			return new(big.Rat)
		}
		return fallback
	}
	var r rates
	r.input = price(priceInput, nil)
	r.output = price(priceOutput, nil)
	r.cacheRead = price(priceCacheRead, r.input)
	r.cacheWrite = price(priceCacheWrite, r.input)
	r.cacheWrite1h = price(priceCacheWrite1h, r.cacheWrite)
	r.reasoning = price(priceReasoning, r.output)
	return r
}

// tiered is the price named name among perToken for a call that read input tokens: that of the highest tier the input
// passes, of those perToken holds, or the plain one; nil for neither.
func tiered(perToken map[string]*big.Rat, name string, input int64, inclusive bool) *big.Rat {
	var price *big.Rat
	highest := int64(-1)
	for key, value := range perToken {
		m := tierKey.FindStringSubmatch(key)
		if m == nil || m[1] != name {
			continue
		}
		tokens, err := strconv.ParseInt(m[2], 10, 64)
		if err != nil {
			continue
		}
		if m[3] == "k" {
			tokens *= 1000
		}
		if (input > tokens || (inclusive && input == tokens)) && tokens > highest {
			price, highest = value, tokens
		}
	}
	if price != nil {
		return price
	}
	return perToken[name]
}

// holds is whether at falls in one of the off-peak windows.
func (o offPeak) holds(at time.Time) bool {
	at = at.UTC()
	minute := at.Hour()*60 + at.Minute()
	for _, w := range o.windows {
		if !slices.Contains(w.weekdays, at.Weekday()) {
			continue
		}
		for _, s := range w.spans {
			from, to := s[0], s[1]
			if to <= from {
				// Past midnight: from the start to the day's end, and from its beginning to the end.
				if minute >= from || minute < to {
					return true
				}
				continue
			}
			if minute >= from && minute < to {
				return true
			}
		}
	}
	return false
}
