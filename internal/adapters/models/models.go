// Package models holds the model providers an agent's harness speaks to, each an adapter of its own behind one model
// interface, and none called unless an organization added its provider.
package models

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	// The newest conventions that still hold GenAI's; later versions left them out.
	genai "go.opentelemetry.io/otel/semconv/v1.41.0"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/harness"
)

var tracer = otel.Tracer("cobranch.dev/internal/adapters/models")

// Providers names the model providers Cobranch has adapters for: those an organization may add, by the name the API
// and the Console show.
func Providers() []string {
	return []string{"anthropic", "deepseek", "google", "openai", "xai"}
}

// Settings name the model a harness speaks to, and how it reaches it.
type Settings struct {
	// Provider is one of Providers.
	Provider string
	// Model is the model's name, as its provider names it.
	Model string
	// Key is the provider's API key.
	Key string
	// URL is where the provider's API is, when not at the provider's own address: a proxy, or another host that speaks
	// its protocol. Empty for the provider's own.
	URL string
	// MaxTokens is the most tokens a turn may take, for the providers that ask for it; DefaultMaxTokens for 0.
	MaxTokens int
	// Client sends the requests; for nil, an instrumented default client that sends no trace context, which stays within
	// Cobranch.
	Client *http.Client
	// backoff is the first wait before a retry, which doubles with each; DefaultBackoff for 0.
	backoff time.Duration
}

// Defaults of Settings.
const (
	DefaultMaxTokens = 8192
	DefaultBackoff   = time.Second
)

// New returns the model s names, behind its provider's adapter.
func New(s Settings) (harness.Model, error) {
	if !slices.Contains(Providers(), s.Provider) {
		return nil, fmt.Errorf("%q is not a model provider Cobranch knows: one of %s", s.Provider, strings.Join(Providers(), ", "))
	}
	if s.Model == "" || (s.Key == "" && s.URL == "") {
		return nil, fmt.Errorf("a model of %s takes its name, and an API key unless a proxy at its URL adds one", s.Provider)
	}
	if s.MaxTokens <= 0 {
		s.MaxTokens = DefaultMaxTokens
	}
	if s.backoff <= 0 {
		s.backoff = DefaultBackoff
	}
	if s.Client == nil {
		s.Client = &http.Client{Transport: otelhttp.NewTransport(http.DefaultTransport, otelhttp.WithPropagators(propagation.NewCompositeTextMapPropagator()))}
	}
	c := caller{provider: s.Provider, client: s.Client, backoff: s.backoff}
	url := base(s.URL, addresses[s.Provider])
	switch s.Provider {
	case "anthropic":
		return model{anthropic{caller: c, url: url, settings: s}, s}, nil
	case "google":
		return model{gemini{caller: c, url: url, settings: s}, s}, nil
	default:
		return model{openAI{caller: c, url: url, settings: s}, s}, nil
	}
}

// addresses are the providers' own APIs' addresses.
var addresses = map[string]string{
	"anthropic": "https://api.anthropic.com",
	"google":    "https://generativelanguage.googleapis.com",
	"deepseek":  "https://api.deepseek.com",
	"xai":       "https://api.x.ai/v1",
	"openai":    "https://api.openai.com/v1",
}

// keyHeader is the header that carries key to provider, as the provider names it; none without a key, which a proxy
// adds.
func keyHeader(provider, key string) map[string]string {
	switch {
	case key == "":
		return map[string]string{}
	case provider == "anthropic":
		return map[string]string{"x-api-key": key}
	case provider == "google":
		return map[string]string{"x-goog-api-key": key}
	default:
		return map[string]string{"Authorization": "Bearer " + key}
	}
}

// adapter is a provider's adapter: it asks the model for its next turn in its provider's protocol.
type adapter interface {
	chat(ctx context.Context, r harness.Request) (harness.Turn, answerMeta, error)
}

// answerMeta is what a provider's answer says beside the turn: the model that answered, the tokens it took in and gave
// out, and why the provider stopped the turn for its content, when it did.
type answerMeta struct {
	model       string
	tokens      agents.Usage
	blockReason string
}

// clamped is u with each kind of token at most the tokens it is part of and none below 0, as a provider's answer that
// counts them otherwise still holds.
func clamped(u agents.Usage) agents.Usage {
	u.InputTokens, u.OutputTokens = max(u.InputTokens, 0), max(u.OutputTokens, 0)
	u.CacheReadTokens = min(max(u.CacheReadTokens, 0), u.InputTokens)
	u.CacheWriteTokens = min(max(u.CacheWriteTokens, 0), u.InputTokens-u.CacheReadTokens)
	u.CacheWrite1hTokens = min(max(u.CacheWrite1hTokens, 0), u.CacheWriteTokens)
	u.ReasoningTokens = min(max(u.ReasoningTokens, 0), u.OutputTokens)
	return u
}

// genAIProviders are the providers as OpenTelemetry's GenAI conventions name them.
var genAIProviders = map[string]attribute.KeyValue{
	"anthropic": genai.GenAIProviderNameAnthropic,
	"deepseek":  genai.GenAIProviderNameDeepseek,
	"google":    genai.GenAIProviderNameGCPGemini,
	"openai":    genai.GenAIProviderNameOpenAI,
	"xai":       genai.GenAIProviderNameXAI,
}

// model is a provider's model, behind its adapter (harness.Model).
type model struct {
	adapter
	settings Settings
}

// Next asks the model for its next turn (harness.Model), in a span of OpenTelemetry's GenAI conventions that records
// the tokens it took and how it ended. A turn the provider stopped for its content fails with harness.ErrModelRefused
// and the provider's reason, since asking again would be stopped again.
func (m model) Next(ctx context.Context, r harness.Request) (harness.Turn, error) {
	t, _, err := m.next(ctx, r)
	return t, err
}

// next asks the model for its next turn, as Next does, and answers what the turn read and wrote too.
func (m model) next(ctx context.Context, r harness.Request) (harness.Turn, agents.Usage, error) {
	ctx, span := tracer.Start(ctx, "chat "+m.settings.Model, trace.WithSpanKind(trace.SpanKindClient), trace.WithAttributes(
		genai.GenAIOperationNameChat, genAIProviders[m.settings.Provider], genai.GenAIRequestModel(m.settings.Model),
		genai.GenAIRequestMaxTokens(m.settings.MaxTokens)))
	defer span.End()
	t, meta, err := m.chat(ctx, r)
	span.SetAttributes(genai.GenAIUsageInputTokens(int(meta.tokens.InputTokens)), genai.GenAIUsageOutputTokens(int(meta.tokens.OutputTokens)))
	if meta.model != "" {
		span.SetAttributes(genai.GenAIResponseModel(meta.model))
	}
	if t.Stop != "" {
		span.SetAttributes(genai.GenAIResponseFinishReasons(t.Stop))
	}
	if err == nil && meta.blockReason != "" {
		err = fmt.Errorf("%w (%s): it stopped the turn: %s", harness.ErrModelRefused, m.settings.Provider, meta.blockReason)
	}
	if err != nil {
		span.RecordError(err)
		span.SetStatus(codes.Error, err.Error())
		return harness.Turn{}, meta.tokens, err
	}
	return t, meta.tokens, nil
}

// Asker asks an organization's model for one answer, for Cobranch's own use, such as picking a repository's icon
// (code.ModelAsker). It speaks to each provider's own API.
type Asker struct {
	// Client sends the requests; nil for New's default.
	Client *http.Client
}

// Ask asks the model of provider, with key, for its answer to prompt under system: its text, and what the call read
// and wrote, which the caller prices and records (code.ModelAsker).
func (a Asker) Ask(ctx context.Context, provider, name string, key []byte, system, prompt string) (string, agents.Usage, error) {
	m, err := New(Settings{Provider: provider, Model: name, Key: strings.TrimSpace(string(key)), Client: a.Client})
	if err != nil {
		return "", agents.Usage{}, err
	}
	t, u, err := m.(model).next(ctx, harness.Request{System: system, Messages: []harness.Message{{Role: harness.RoleUser, Text: prompt}}})
	if err != nil {
		return "", u, err
	}
	u.Model = name
	return t.Text, u, nil
}

// base is url without its trailing slash, or fallback for none.
func base(url, fallback string) string {
	if url == "" {
		return fallback
	}
	return strings.TrimSuffix(url, "/")
}

// object is args when they are a JSON object, and an empty object otherwise, which every provider takes: a call whose
// arguments weren't JSON is recorded with them as a string, and its tool refuses it.
func object(args json.RawMessage) json.RawMessage {
	var fields map[string]json.RawMessage
	if json.Unmarshal(args, &fields) != nil || fields == nil {
		return json.RawMessage(`{}`)
	}
	return args
}

// outcome is a result's text as the providers without an error flag see it.
func outcome(r harness.Result) string {
	if r.Failed {
		return "Error: " + r.Text
	}
	return r.Text
}
