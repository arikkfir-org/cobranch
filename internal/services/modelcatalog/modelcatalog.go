// Package modelcatalog is the domain of the installation's model catalog: every model of the providers Cobranch has
// adapters for, with what its tokens cost, read from LiteLLM's catalog file. Each release carries a snapshot of it,
// which seeds the catalog; a sync replaces it from the file's URL, every hour from maintenance and at once from the
// Back-office (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/model-catalog.mdx).
package modelcatalog

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/trace"
)

var tracer = otel.Tracer("cobranch.dev/internal/services/modelcatalog")

// The catalog's bounds, which whatever reads LiteLLM's file keeps it within.
const (
	// MaxModel is the longest name of a model, in characters.
	MaxModel = 200
	// MaxPrice is the highest price, in millionths of a US dollar per million tokens: $10,000.
	MaxPrice int64 = 10_000_000_000
	// maxFailure is the longest failure a sync records, in bytes.
	maxFailure = 1000
)

// SourceBundled is the source of a catalog seeded from the snapshot its release carries.
const SourceBundled = "bundled"

// ErrSyncOff is a sync asked of an installation that syncs no catalog: its chart's models.catalog.url is empty, so it
// stays on its release's snapshot.
var ErrSyncOff = errors.New("this installation syncs no model catalog")

// SyncError is a sync that failed and changed nothing: the source didn't answer, or answered something that isn't a
// catalog. Failure says why, as the catalog's state records it.
type SyncError struct {
	Failure string
}

func (e *SyncError) Error() string {
	return "syncing the model catalog: " + e.Failure
}

// Model is a provider's model in the catalog.
type Model struct {
	// Provider is Cobranch's name for its provider, such as anthropic or google.
	Provider string
	// Model is its name as the provider's API takes it.
	Model string
	// InputPrice and OutputPrice are what a million tokens it reads fresh and writes cost, in millionths of a US
	// dollar.
	InputPrice  int64
	OutputPrice int64
	// Prices are every price field of LiteLLM's entry, verbatim: a JSON object, from which each kind of token is
	// priced apart.
	Prices json.RawMessage
	// MaxInputTokens and MaxOutputTokens are its token limits; 0 where LiteLLM gives none.
	MaxInputTokens  int64
	MaxOutputTokens int64
	// DeprecationDate is the day its provider retires it, at midnight UTC; zero for none known.
	DeprecationDate time.Time
	// Listed is whether LiteLLM's file lists it: false for one it dropped, which stays while an agent runs on it.
	Listed bool
}

// ValidName reports whether name may name a model in the catalog: 1 to MaxModel characters, without spaces or control
// characters.
func ValidName(name string) bool {
	return name != "" && utf8.ValidString(name) && utf8.RuneCountInString(name) <= MaxModel &&
		strings.IndexFunc(name, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) }) < 0
}

// Snapshot is the catalog as a release carries it: LiteLLM's file at a commit, read when it was main's newest.
type Snapshot struct {
	// LiteLLMCommit is the commit of LiteLLM's repository it was read from.
	LiteLLMCommit string
	// TakenAt is when it was read: its content is LiteLLM's as of then.
	TakenAt time.Time
	Models  []Model
}

// Fetched is what a source answered a sync.
type Fetched struct {
	// NotModified is true when the file is still what the ETag the sync sent names: the catalog holds it already.
	NotModified bool
	// ETag names what the source answered, for the next sync to send; empty when it names none.
	ETag string
	// Models are the file's, every one within the catalog's bounds.
	Models []Model
	// Providers are those the source reads models of, whether or not the file lists any.
	Providers []string
}

// Source is where a sync reads LiteLLM's file: its URL, by default on GitHub.
type Source interface {
	// URL names where it reads the file.
	URL() string
	// Fetch reads the file, unless it is still what etag names, when etag isn't empty: then Fetched.NotModified.
	Fetch(ctx context.Context, etag string) (Fetched, error)
}

// Origin is where the catalog's content came from, and when.
type Origin struct {
	// Source is the URL it synced from, or SourceBundled.
	Source string
	// LiteLLMCommit is the snapshot's commit, for SourceBundled.
	LiteLLMCommit string
	// ETag is the URL's, for the next sync to send.
	ETag string
	// SyncedAt is when its content was read from LiteLLM.
	SyncedAt time.Time
}

// ProviderCount is how many models the catalog holds of a provider.
type ProviderCount struct {
	Provider string
	// ListedCount are those LiteLLM's file lists; UnlistedCount those it dropped that agents still run on.
	ListedCount   int
	UnlistedCount int
}

// State is the catalog's: where it came from, its last failure, and what it holds.
type State struct {
	// Origin is zero for a catalog that never synced.
	Origin
	// URL is where the installation syncs the catalog from: empty when it syncs none. The service sets it.
	URL string
	// FailedAt and Failure are when the last sync failed and why, until one succeeds.
	FailedAt time.Time
	Failure  string
	// Providers count its models, by provider.
	Providers []ProviderCount
}

// Store is what the database keeps of the catalog. Each method that writes is one transaction.
type Store interface {
	// State reads the catalog's origin, its last failure and its counts by provider; the URL stays empty.
	State(ctx context.Context) (State, error)
	// Replace makes models the catalog, listed, from origin, and clears its failure: a model it held that models lack
	// stays, unlisted, while an agent runs on it, and goes otherwise.
	Replace(ctx context.Context, models []Model, origin Origin) error
	// Confirm records that the source still serves what the catalog holds, at syncedAt, and clears its failure.
	Confirm(ctx context.Context, syncedAt time.Time) error
	// Fail records that a sync failed at at, for failure, leaving the catalog as it was.
	Fail(ctx context.Context, failure string, at time.Time) error
}

// Service keeps the installation's model catalog. Who may sync it on demand is its callers' to check.
type Service struct {
	store Store
	// source is where it syncs from; nil when it syncs nothing (WithSource).
	source Source
	now    func() time.Time
}

// NewService returns a Service over store, which syncs nothing until WithSource gives it a source.
func NewService(store Store) *Service {
	return &Service{store: store, now: time.Now}
}

// WithSource has s sync the catalog from source; nil syncs nothing.
func (s *Service) WithSource(source Source) *Service {
	s.source = source
	return s
}

// SetClock makes the service read the time from now: for tests.
func (s *Service) SetClock(now func() time.Time) {
	s.now = now
}

// record records on span the failure err of the operation it follows, unless it is an answer: no sync, or one that
// failed and recorded why.
func record(span trace.Span, err error) {
	var failed *SyncError
	if err == nil || errors.Is(err, ErrSyncOff) || errors.As(err, &failed) {
		return
	}
	span.RecordError(err)
	span.SetStatus(codes.Error, err.Error())
}

// State returns the catalog's state, with where the installation syncs it from.
func (s *Service) State(ctx context.Context) (_ State, err error) {
	ctx, span := tracer.Start(ctx, "modelcatalog.Service.State")
	defer span.End()
	defer func() { record(span, err) }()
	state, err := s.store.State(ctx)
	if err != nil {
		return State{}, fmt.Errorf("reading the model catalog: %w", err)
	}
	if s.source != nil {
		state.URL = s.source.URL()
	}
	return state, nil
}

// Seed makes snapshot the catalog when it is newer than what the catalog holds, or the catalog never synced, and
// reports whether it did: cobranch migrate calls it on every install and upgrade, so an installation that never
// reaches the source, or stopped reaching it, runs on its release's snapshot.
func (s *Service) Seed(ctx context.Context, snapshot Snapshot) (_ bool, err error) {
	ctx, span := tracer.Start(ctx, "modelcatalog.Service.Seed", trace.WithAttributes(attribute.String("cobranch.model_catalog.litellm_commit", snapshot.LiteLLMCommit)))
	defer span.End()
	defer func() { record(span, err) }()
	state, err := s.store.State(ctx)
	if err != nil {
		return false, fmt.Errorf("reading the model catalog: %w", err)
	}
	if state.Source != "" && !snapshot.TakenAt.After(state.SyncedAt) {
		return false, nil
	}
	origin := Origin{Source: SourceBundled, LiteLLMCommit: snapshot.LiteLLMCommit, SyncedAt: snapshot.TakenAt}
	if err := s.store.Replace(ctx, snapshot.Models, origin); err != nil {
		return false, fmt.Errorf("seeding the model catalog from LiteLLM's commit %s: %w", snapshot.LiteLLMCommit, err)
	}
	return true, nil
}

// Sync replaces the catalog with the source's file, unless the source answers that it is what the catalog holds
// already, and returns the catalog's state. A file that doesn't arrive, or isn't a catalog, changes nothing: the state
// records why, and Sync returns a *SyncError. ErrSyncOff for an installation that syncs nothing.
func (s *Service) Sync(ctx context.Context) (_ State, err error) {
	ctx, span := tracer.Start(ctx, "modelcatalog.Service.Sync")
	defer span.End()
	defer func() { record(span, err) }()
	if s.source == nil {
		return State{}, ErrSyncOff
	}
	url := s.source.URL()
	state, err := s.store.State(ctx)
	if err != nil {
		return State{}, fmt.Errorf("reading the model catalog: %w", err)
	}
	etag := ""
	if state.Source == url {
		etag = state.ETag
	}
	at := s.now()
	fetched, fetchErr := s.source.Fetch(ctx, etag)
	if fetchErr == nil && !fetched.NotModified {
		fetchErr = covers(fetched, state.Providers)
	}
	span.SetAttributes(attribute.Bool("cobranch.model_catalog.not_modified", fetched.NotModified), attribute.Int("cobranch.model_catalog.models", len(fetched.Models)))
	switch {
	case fetchErr != nil:
		failure := truncate(fetchErr.Error())
		if err := s.store.Fail(ctx, failure, at); err != nil {
			return State{}, fmt.Errorf("recording the model catalog's failed sync (%s): %w", failure, err)
		}
		return State{}, &SyncError{Failure: failure}
	case fetched.NotModified:
		err = s.store.Confirm(ctx, at)
	default:
		err = s.store.Replace(ctx, fetched.Models, Origin{Source: url, ETag: fetched.ETag, SyncedAt: at})
	}
	if err != nil {
		return State{}, fmt.Errorf("syncing the model catalog from %s: %w", url, err)
	}
	return s.State(ctx)
}

// covers refuses a file that lists no model of a provider the source reads whose models the catalog lists: a file
// cut short, or one LiteLLM broke, would otherwise empty the catalog of that provider.
func covers(fetched Fetched, held []ProviderCount) error {
	if len(fetched.Models) == 0 {
		return errors.New("the file lists no model of the providers Cobranch has adapters for")
	}
	listedCounts := map[string]int{}
	for _, m := range fetched.Models {
		listedCounts[m.Provider]++
	}
	for _, p := range held {
		read := false
		for _, name := range fetched.Providers {
			read = read || name == p.Provider
		}
		if read && p.ListedCount > 0 && listedCounts[p.Provider] == 0 {
			return fmt.Errorf("the file lists no model of %s, of which the catalog lists %d", p.Provider, p.ListedCount)
		}
	}
	return nil
}

// truncate cuts failure to maxFailure bytes, at a character's start.
func truncate(failure string) string {
	if len(failure) <= maxFailure {
		return failure
	}
	cut := maxFailure
	for cut > 0 && !utf8.RuneStart(failure[cut]) {
		cut--
	}
	return failure[:cut] + "…"
}
