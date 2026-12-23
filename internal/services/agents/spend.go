package agents

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

// USD is an amount of US dollars, in millionths: 1000000 is $1. Prices, caps and what tasks spend are all USD.
type USD int64

// Bounds of the amounts the organization sets.
const (
	// MaxCap is the most a cap may allow a task to spend: $1000000.
	MaxCap USD = 1_000_000_000_000
	// MaxTokens is the most tokens one reported call may have read or written.
	MaxTokens = 100_000_000
)

// ParseUSD reads an amount of dollars written as a decimal number, such as 8, 8.00 or 0.000150: at most six digits
// after the point, never negative.
func ParseUSD(s string) (USD, error) {
	whole, fraction, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(s), "$"), ".")
	digits := func(d string) bool { return strings.Trim(d, "0123456789") == "" }
	if whole == "" || len(fraction) > 6 || !digits(whole) || !digits(fraction) || len(whole) > 12 {
		return 0, fmt.Errorf("%q is not an amount of dollars such as 8.00, with at most six digits after the point", s)
	}
	w, err := strconv.ParseInt(whole, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("reading %q: %w", s, err)
	}
	f, err := strconv.ParseInt((fraction + "000000")[:6], 10, 64)
	if err != nil {
		return 0, fmt.Errorf("reading %q: %w", s, err)
	}
	return USD(w*1_000_000 + f), nil
}

// String writes the amount as dollars with at least two digits after the point and none it doesn't need past them:
// 8.00, 0.42, 0.00015.
func (u USD) String() string {
	sign := ""
	if u < 0 {
		sign, u = "-", -u
	}
	fraction := strings.TrimRight(fmt.Sprintf("%06d", int64(u%1_000_000)), "0")
	for len(fraction) < 2 {
		fraction += "0"
	}
	return sign + strconv.FormatInt(int64(u/1_000_000), 10) + "." + fraction
}

// Model is a model of the installation's catalog of a provider the organization connected, which its agents may run on
// while the catalog lists it (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/model-catalog.mdx,
// "What organizations get"): what each kind of its tokens costs, from which Cobranch prices each call of it, and its
// limits. What a task may spend is its agent's to cap.
type Model struct {
	OrgID    uuid.UUID
	Provider string
	// Name is the model's name as its provider's API takes it.
	Name string
	// Prices are what a million tokens of each kind cost, as the catalog's list shows them.
	Prices ListPrices
	// MaxInputTokens and MaxOutputTokens are the most tokens a call of it reads and writes; 0 when the catalog doesn't
	// say.
	MaxInputTokens  int64
	MaxOutputTokens int64
	// DeprecationDate is the day its provider retires it; zero when the catalog names none.
	DeprecationDate time.Time
	// Listed is whether the catalog's source still lists it. One it no longer does stays while agents of the
	// organization run on it, at its last prices, and no agent newly picks it.
	Listed bool
	// IsDefault is whether a new agent of the organization starts on it; the organization has at most one, which the
	// catalog lists.
	IsDefault bool
	// Agents are the organization's agents that run on it, by name.
	Agents    []Principal
	UpdatedAt time.Time
	// Version counts the changes of the catalog's row from 1; with the organization's default and its agents it makes
	// its ETag.
	Version int64
}

// ModelMatch says whether a model, as a change of it finds it under the change's locks, is the one its caller read: a
// version alone doesn't say, as the organization's default and its agents change apart from the catalog's row. A store
// refuses the change with ErrChanged when it isn't.
type ModelMatch func(Model) (bool, error)

// AtVersion matches a model at version, or at any version for AnyVersion.
func AtVersion(version int64) ModelMatch {
	return func(m Model) (bool, error) { return version == AnyVersion || m.Version == version, nil }
}

// Check is nil when m is the model match expects, and ErrChanged when it isn't.
func (match ModelMatch) Check(m Model) error {
	matched, err := match(m)
	switch {
	case err != nil:
		return fmt.Errorf("matching model %s of %s: %w", m.Name, m.Provider, err)
	case !matched:
		return ErrChanged
	}
	return nil
}

// ValidateCap refuses an agent's cap unless it is at most MaxCap; 0 is none.
func ValidateCap(c USD) error {
	if c < 0 || c > MaxCap {
		return invalid("cap", "agent.cap_invalid", "a cap is $0.000001 to $1000000 a task, or none")
	}
	return nil
}

// Usage is a call of a task's model, as the model proxy of its pod reports it: an ID of its own, so a report it repeats
// counts once, the model it asked, and the tokens the model read and wrote, by kind. A proxy of the release before this
// one reports only the tokens read and written, all of them priced as fresh input and output.
type Usage struct {
	ID    uuid.UUID
	Model string
	// InputTokens are all the tokens the model read, those it read from its provider's cache and wrote to it included.
	InputTokens int64
	// CacheReadTokens are those of InputTokens read from the provider's cache.
	CacheReadTokens int64
	// CacheWriteTokens are those of InputTokens written to the provider's cache.
	CacheWriteTokens int64
	// CacheWrite1hTokens are those of CacheWriteTokens written to stay an hour rather than the provider's default few
	// minutes, as the provider's answer tells them apart.
	CacheWrite1hTokens int64
	// OutputTokens are all the tokens the model wrote, its thinking included.
	OutputTokens int64
	// ReasoningTokens are those of OutputTokens the model thought, as the provider's answer tells them apart.
	ReasoningTokens int64
	// ProviderCost is what the provider's answer says the call cost, when it says; nil when Cobranch prices its tokens.
	ProviderCost *USD
}

// ValidateUsage refuses a report without an ID or a model, with tokens below 0 or above MaxTokens, with tokens of a kind
// past the tokens they are part of, or with a provider's cost below 0 or above MaxCap.
func ValidateUsage(u Usage) error {
	counts := []int64{u.InputTokens, u.CacheReadTokens, u.CacheWriteTokens, u.CacheWrite1hTokens, u.OutputTokens, u.ReasoningTokens}
	switch {
	case u.ID == uuid.Nil:
		return invalid("id", "spend.id_invalid", "a report names its call by an ID of its own")
	case strings.TrimSpace(u.Model) == "":
		return invalid("model", "spend.model_invalid", "a report names the model it asked")
	case slices.ContainsFunc(counts, func(n int64) bool { return n < 0 || n > MaxTokens }):
		return invalid("inputTokens", "spend.tokens_invalid", "a call reads and writes 0 to 100000000 tokens of each kind")
	case u.CacheReadTokens+u.CacheWriteTokens > u.InputTokens || u.CacheWrite1hTokens > u.CacheWriteTokens ||
		u.ReasoningTokens > u.OutputTokens:
		return invalid("inputTokens", "spend.tokens_invalid", "the tokens of each kind are part of those read or written, at most all of them")
	case u.ProviderCost != nil && (*u.ProviderCost < 0 || *u.ProviderCost > MaxCap):
		return invalid("costUSD", "spend.cost_invalid", "a call costs $0 to $1000000")
	}
	return nil
}

// Spend is what a task spent so far: in dollars, at the catalog's prices, and in tokens; the most it may spend, 0
// for none; and whether it has ended, as it does once it reaches that cap.
type Spend struct {
	Spent        USD
	InputTokens  int64
	OutputTokens int64
	// CacheReadTokens and CacheWriteTokens are those of InputTokens read from the provider's cache and written to it.
	CacheReadTokens  int64
	CacheWriteTokens int64
	Cap              USD
	Ended            bool
}

// CapReason is why a task that reached its cap failed.
func CapReason(spent, limit USD) string {
	return fmt.Sprintf("It spent $%s, reaching its cap of $%s a task.", spent, limit)
}

// Models lists the catalog's models of the providers the organization connected, by provider and name, each with the
// agents on it: those the catalog lists, and those it no longer does that agents of the organization run on. It takes
// org.read.
func (s *Service) Models(ctx context.Context, v Viewer, orgID uuid.UUID) ([]Model, error) {
	ctx, span := tracer.Start(ctx, "agents.Service.Models", onOrg(orgID))
	defer span.End()
	if _, err := s.orgPermissions(ctx, v, orgID); err != nil {
		return nil, recordFailure(span, "listing the models", err)
	}
	list, err := s.store.Models(ctx, orgID)
	return list, recordFailure(span, "listing the models", err)
}

// Model finds one of the models Models lists, with the agents on it; it takes org.read.
func (s *Service) Model(ctx context.Context, v Viewer, orgID uuid.UUID, provider, name string) (Model, error) {
	ctx, span := tracer.Start(ctx, "agents.Service.Model", onModel(orgID, provider, name))
	defer span.End()
	if _, err := s.orgPermissions(ctx, v, orgID); err != nil {
		return Model{}, recordFailure(span, "finding the model", err)
	}
	m, err := s.store.Model(ctx, orgID, provider, name)
	return m, recordFailure(span, "finding the model", err)
}

// ManagedModel is Model for a viewer who manages the organization (org.manage), as a change of one of its models takes:
// the APIs refuse a change the catalog took over (adding a model, setting its prices, removing it) only to such a
// viewer, and check a change against the model as it is.
func (s *Service) ManagedModel(ctx context.Context, v Viewer, orgID uuid.UUID, provider, name string) (Model, error) {
	ctx, span := tracer.Start(ctx, "agents.Service.ManagedModel", onModel(orgID, provider, name))
	defer span.End()
	if _, err := s.require(ctx, v, orgID, orgs.PermManage); err != nil {
		return Model{}, recordFailure(span, "finding the model to change", err)
	}
	m, err := s.store.Model(ctx, orgID, provider, name)
	return m, recordFailure(span, "finding the model to change", err)
}

// SetDefaultModel makes one of the models Models lists the organization's default, which a new agent starts on, in
// place of the one before it, or leaves the organization with none if it is the default and isDefault is false, if it
// is the model match expects, and answers it. It takes org.manage. A model the catalog no longer lists can't become
// the default: a validation error.
func (s *Service) SetDefaultModel(ctx context.Context, v Viewer, orgID uuid.UUID, provider, name string, isDefault bool, match ModelMatch) (Model, error) {
	ctx, span := tracer.Start(ctx, "agents.Service.SetDefaultModel", onModel(orgID, provider, name, attribute.Bool("cobranch.model.is_default", isDefault)))
	defer span.End()
	if _, err := s.require(ctx, v, orgID, orgs.PermManage); err != nil {
		return Model{}, recordFailure(span, "setting the default model", err)
	}
	m, err := s.store.SetDefaultModel(ctx, v.ID, orgID, provider, name, isDefault, match)
	return m, recordFailure(span, "setting the default model", err)
}

// RecordSpend records a call of the model of the task the request's task token works, as the model proxy of its pod
// reports it, priced at the catalog's prices for that model of its agent's provider, or for its agent's model when the
// catalog has none for the one reported, and answers what the task spent. A task that reaches its cap
// ends Failed, saying so, and its token acts no more. A report that repeats an ID records nothing. Only a task token
// reports, and only while its task runs or waits: auth.ErrForbidden otherwise, or ErrEnded.
func (s *Service) RecordSpend(ctx context.Context, v Viewer, u Usage) (Spend, error) {
	ctx, span := tracer.Start(ctx, "agents.Service.RecordSpend", trace.WithAttributes(attribute.String("cobranch.spend.id", u.ID.String()),
		attribute.String("cobranch.spend.model", u.Model), attribute.Int64("cobranch.spend.input_tokens", u.InputTokens),
		attribute.Int64("cobranch.spend.cache_read_tokens", u.CacheReadTokens), attribute.Int64("cobranch.spend.cache_write_tokens", u.CacheWriteTokens),
		attribute.Int64("cobranch.spend.output_tokens", u.OutputTokens)))
	defer span.End()
	id, ok := working(ctx, v)
	if !ok {
		return Spend{}, recordFailure(span, "recording the task's spend", fmt.Errorf("%w: only a task token reports what its task spent", auth.ErrForbidden))
	}
	if err := ValidateUsage(u); err != nil {
		return Spend{}, recordFailure(span, "recording the task's spend", err)
	}
	span.SetAttributes(attribute.String("cobranch.task.id", id.String()))
	spend, err := s.store.RecordSpend(ctx, id, u)
	if err != nil {
		return Spend{}, recordFailure(span, "recording the task's spend", err)
	}
	span.SetAttributes(attribute.Int64("cobranch.task.spent", int64(spend.Spent)), attribute.Bool("cobranch.task.ended", spend.Ended))
	return spend, nil
}

// onModel is a span's attributes naming one of the organization's models, and others.
func onModel(orgID uuid.UUID, provider, name string, more ...attribute.KeyValue) trace.SpanStartOption {
	return onOrg(orgID, append([]attribute.KeyValue{attribute.String("cobranch.model_provider", provider), attribute.String("cobranch.model", name)}, more...)...)
}
