package webhooks

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/repos"
)

const (
	// KeepEvents is how long a cursor of the events read stays good: a read from an older one answers that the events
	// after it were lost to it (EventPage's Truncated).
	KeepEvents = 24 * time.Hour
	// ForgetEventsAfter is how long an event is kept once recorded: an hour past KeepEvents, so that an event of a
	// transaction that ran for up to an hour, which is dated when the transaction began, outlives every cursor still
	// good that hasn't passed it.
	ForgetEventsAfter = KeepEvents + time.Hour
	// SinceSlack is how far before the time a read starts from its events reach: the time is the caller's clock's, and an
	// event is dated when its transaction began, so one that became readable after that time may be dated before it.
	SinceSlack = time.Minute
	// maxBranchName is the longest branch name a read narrows events to, in bytes.
	maxBranchName = 255
	// MaxEventWait is the longest a read waits for an event: shorter than a server's shutdown, so a server that stops
	// lets every wait end first.
	MaxEventWait = 15 * time.Second
	// eventsRecheck is how often a waiting read reads again once a wake came. The event's transaction may have
	// committed while an older one still ran, and the older one hides it until it ends. Without a notifier, a waiting
	// read reads again this often from the start.
	eventsRecheck = time.Second
)

// Position is a place in the order events are recorded in, which is their transactions' IDs' and then their own:
// after the event EventID of the transaction TransactionID, or with uuid.Nil before every event of that transaction.
type Position struct {
	TransactionID int64
	EventID       uuid.UUID
}

// EventCursor is where an events read starts: after Position, which was the read's horizon at ReadAt, or which a read
// from a cursor of that time reached, and, while Unsettled isn't nil, only at the events of its transactions.
type EventCursor struct {
	Position
	Unsettled *Unsettled
	ReadAt    time.Time
}

// Unsettled is the transactions that hadn't settled when a read without a cursor answered one at now: IDs, those
// running then, in order, and every transaction from NextID on, which hadn't begun. Every other transaction below
// NextID had committed or gone by then, so its events came before that cursor, and the reads from it skip them.
type Unsettled struct {
	IDs    []int64
	NextID int64
}

// TransactionSnapshot is the database's transactions at a moment: the oldest running one's ID, OldestRunningID, or
// NextID when none is running, below which every event recorded is settled; the running ones' IDs, RunningIDs, in
// order; and the ID the next transaction to begin takes, NextID.
type TransactionSnapshot struct {
	OldestRunningID int64
	RunningIDs      []int64
	NextID          int64
}

// EventQuery is what an events read asks for: the events of Kinds, those of the branch by the name Branch alone when
// it isn't empty, after Cursor or recorded since SinceSlack before Since, one of the two at most (now when both are
// zero), and at most Limit of them (DefaultPageSize when 0). Wait is how long a read after a cursor, or from a time,
// waits for an event while it finds none yet: 0 answers at once.
type EventQuery struct {
	Kinds  []Kind
	Branch string
	Cursor EventCursor
	Since  time.Time
	Limit  int
	Wait   time.Duration
}

// RecentQuery is what a store reads of an organization's events: those of Kinds, of the repository RepoID alone when
// it isn't uuid.Nil and of the branch by the name Branch alone when it isn't empty, recorded after After and below
// Horizon, at Since or later when it isn't zero, by Unsettled's transactions alone when it isn't nil, in the order they
// were recorded, at most Limit of them.
type RecentQuery struct {
	RepoID    uuid.UUID
	Branch    string
	Kinds     []Kind
	After     Position
	Horizon   int64
	Since     time.Time
	Unsettled *Unsettled
	Limit     int
}

// RecordedEvent is an event as recorded, as a webhook's post carries it, without its URLs, and where it was recorded.
type RecordedEvent struct {
	Position
	Event json.RawMessage
}

// EventPage is what an events read answers: the events after its cursor, oldest first, each as a webhook's post
// carries it; the cursor the next read starts from; whether events after its cursor were lost to it, the cursor being
// older than KeepEvents; and whether it holds as many events as it was asked for, so that more may follow at once.
type EventPage struct {
	Events    []json.RawMessage
	Cursor    EventCursor
	Truncated bool
	Full      bool
}

// Events reads the events of an organization (repoID uuid.Nil), its repositories' among them, or of one of its
// repositories, after q's cursor, as webhooks get them, so that a client that can't take a webhook's posts follows
// them by reading again and again from the cursor each read answers. A read without a cursor answers none and a
// cursor at now, or with q's Since the events recorded since SinceSlack before then, for a client that acted before it
// read, or lost its cursor; one from a cursor or a time older than KeepEvents answers none, a cursor at now and
// Truncated. Events are read
// in their transactions' order and only below the oldest transaction still running, so that one that commits late
// never lands behind a cursor already past it; a cursor at now names the transactions running then, so that the reads
// from it take their events, which come after it, but not those of the transactions settled before. A read from a
// cursor or a time that finds no event waits up to q's Wait for one (waitForEvents), and answers none and the cursor
// it reached when none comes. It takes what a webhook of q's kinds takes there, of v's own: a visitor reads none.
// ErrNotFound without org.read at the organization or repo.read on the repository; ErrEventsUnreadable without
// repo.read where it reads or issues.read there for issues' events.
func (s *Service) Events(ctx context.Context, v Viewer, orgID, repoID uuid.UUID, q EventQuery) (_ EventPage, err error) {
	ctx, span := tracer.Start(ctx, "webhooks.Service.Events", trace.WithAttributes(orgAttr(orgID), repoAttr(repoID),
		attribute.Int("cobranch.webhook.events.kind_count", len(q.Kinds)), attribute.String("enduser.id", v.ID.String()),
		attribute.Int64("cobranch.webhook.events.wait_ms", q.Wait.Milliseconds())))
	defer span.End()
	defer func() { record(span, err) }()
	limit, err := validEventQuery(repoID, &q)
	if err != nil {
		return EventPage{}, err
	}
	if err := s.readsEvents(ctx, v, orgID, repoID, q.Kinds); err != nil {
		return EventPage{}, err
	}
	read := func(ctx context.Context) (EventPage, error) { return s.readEvents(ctx, orgID, repoID, q, limit) }
	var page EventPage
	if q.Wait > 0 && (q.Cursor != (EventCursor{}) || !q.Since.IsZero()) {
		page, err = s.waitForEvents(ctx, cmp.Or(repoID, orgID), q.Wait, read)
	} else {
		page, err = read(ctx)
	}
	if err != nil {
		return EventPage{}, err
	}
	span.SetAttributes(attribute.Int("cobranch.webhook.events.count", len(page.Events)), attribute.Bool("cobranch.webhook.events.truncated", page.Truncated))
	return page, nil
}

// waitForEvents answers what read answers once it holds an event or is cut short, or what it last answered once wait
// passes. It watches id, the repository or the organization read, before its first read, so no event recorded after
// that read goes unseen. It reads again at each wake, and from the first wake on every eventsRecheck too: an older
// transaction still running can hide an event that just committed, and that transaction's end wakes nobody. Without a
// notifier it reads again every eventsRecheck.
func (s *Service) waitForEvents(ctx context.Context, id uuid.UUID, wait time.Duration, read func(context.Context) (EventPage, error)) (EventPage, error) {
	var wake <-chan struct{}
	if s.notifier != nil {
		var stop func()
		wake, stop = s.notifier.Watch(id)
		defer stop()
	}
	deadline := time.NewTimer(wait)
	defer deadline.Stop()
	recheck := time.NewTimer(eventsRecheck)
	defer recheck.Stop()
	if wake != nil {
		recheck.Stop()
	}
	for {
		page, err := read(ctx)
		if err != nil || len(page.Events) > 0 || page.Truncated {
			return page, err
		}
		select {
		case <-ctx.Done():
			return EventPage{}, fmt.Errorf("waiting for an event: %w", ctx.Err())
		case <-deadline.C:
			return page, nil
		case <-wake:
			recheck.Reset(eventsRecheck)
		case <-recheck.C:
			recheck.Reset(eventsRecheck)
		}
	}
}

// readEvents reads the events q asks for of the organization (repoID uuid.Nil) or of one of its repositories, at
// most limit of them, from the database's transactions now.
func (s *Service) readEvents(ctx context.Context, orgID, repoID uuid.UUID, q EventQuery, limit int) (EventPage, error) {
	snapshot, err := s.store.TransactionSnapshot(ctx, orgID)
	if err != nil {
		return EventPage{}, fmt.Errorf("reading the running transactions: %w", err)
	}
	horizon, readAt := snapshot.OldestRunningID, s.now()
	// The events after a read's start are as old as its cursor, or as the time it starts from.
	startTime, recordedSince := q.Cursor.ReadAt, time.Time{}
	if !q.Since.IsZero() {
		startTime, recordedSince = q.Since, q.Since.Add(-SinceSlack)
	}
	switch {
	case q.Cursor == EventCursor{} && q.Since.IsZero():
		return EventPage{Events: []json.RawMessage{}, Cursor: cursorAt(snapshot, readAt)}, nil
	case readAt.Sub(startTime) > KeepEvents || q.Cursor.TransactionID > horizon:
		// A cursor past the horizon comes from before the database was restored, so it is as lost as an old one.
		return EventPage{Events: []json.RawMessage{}, Cursor: cursorAt(snapshot, readAt), Truncated: true}, nil
	}
	recorded, err := s.store.RecentEvents(ctx, orgID, RecentQuery{RepoID: repoID, Branch: q.Branch, Kinds: q.Kinds, After: q.Cursor.Position,
		Horizon: horizon, Since: recordedSince, Unsettled: q.Cursor.Unsettled, Limit: limit})
	if err != nil {
		return EventPage{}, fmt.Errorf("reading the events: %w", err)
	}
	page := EventPage{Events: make([]json.RawMessage, 0, len(recorded)), Cursor: cursorAfter(Position{TransactionID: horizon}, q.Cursor.Unsettled, readAt),
		Full: len(recorded) == limit}
	for _, e := range recorded {
		event, err := WithURLs(e.Event, s.restURL)
		if err != nil {
			return EventPage{}, fmt.Errorf("reading event %d.%s: %w", e.TransactionID, e.EventID, err)
		}
		page.Events = append(page.Events, event)
	}
	if page.Full {
		// The events after the last are as old as those after the read's start, so the next cursor keeps its time.
		page.Cursor = cursorAfter(recorded[len(recorded)-1].Position, q.Cursor.Unsettled, startTime)
	}
	return page, nil
}

// cursorAt is the cursor at now of a read at readAt that found the database's transactions as snapshot: before the
// events of the transactions running then, and of those that hadn't begun, which the reads from it take alone.
func cursorAt(snapshot TransactionSnapshot, readAt time.Time) EventCursor {
	return cursorAfter(Position{TransactionID: snapshot.OldestRunningID}, &Unsettled{IDs: snapshot.RunningIDs, NextID: snapshot.NextID}, readAt)
}

// cursorAfter is the cursor after p, of readAt, with what of unsettled a read after p still takes: the transactions
// from p's on, while p is below NextID. Once none of them is left, the cursor moves on to NextID and takes every
// transaction again, since every event below NextID but theirs came before unsettled's cursor.
func cursorAfter(p Position, unsettled *Unsettled, readAt time.Time) EventCursor {
	cursor := EventCursor{Position: p, ReadAt: readAt}
	if unsettled == nil || p.TransactionID >= unsettled.NextID {
		return cursor
	}
	ahead := slices.DeleteFunc(slices.Clone(unsettled.IDs), func(id int64) bool { return id < p.TransactionID })
	if len(ahead) == 0 {
		cursor.Position = Position{TransactionID: unsettled.NextID}
		return cursor
	}
	cursor.Unsettled = &Unsettled{IDs: ahead, NextID: unsettled.NextID}
	return cursor
}

// validEventQuery checks q and sorts its kinds, once each, and answers how many events the read takes at most: one
// kind or more, each a known one; a branch only on a repository's read, of up to maxBranchName bytes on one line; a
// cursor or a time to start from, never both; a wait of up to MaxEventWait; a limit of 1 to MaxPageSize,
// DefaultPageSize when 0.
func validEventQuery(repoID uuid.UUID, q *EventQuery) (int, error) {
	if len(q.Kinds) == 0 {
		return 0, &auth.ValidationError{Field: "kind", Code: "event.kind_missing", Message: "name one kind of event or more"}
	}
	for _, kind := range q.Kinds {
		if !slices.Contains(Kinds, kind) {
			return 0, &auth.ValidationError{Field: "kind", Code: "event.kind_invalid", Message: fmt.Sprintf("%q is no kind of event", kind)}
		}
	}
	q.Kinds = slices.Compact(slices.Sorted(slices.Values(q.Kinds)))
	switch {
	case q.Branch != "" && repoID == uuid.Nil:
		return 0, &auth.ValidationError{Field: "branch", Code: "event.branch_invalid", Message: "only a repository's events narrow to a branch"}
	case len(q.Branch) > maxBranchName || !utf8.ValidString(q.Branch) || strings.ContainsFunc(q.Branch, unicode.IsControl):
		return 0, &auth.ValidationError{Field: "branch", Code: "event.branch_invalid", Message: fmt.Sprintf("a branch's name of up to %d bytes, on one line", maxBranchName)}
	}
	if !q.Since.IsZero() && q.Cursor != (EventCursor{}) {
		return 0, &auth.ValidationError{Field: "since", Code: "event.since_with_cursor", Message: "a read starts from a cursor or from a time, not both"}
	}
	if q.Wait < 0 || q.Wait > MaxEventWait {
		return 0, &auth.ValidationError{Field: "waitSeconds", Code: "wait.invalid", Message: fmt.Sprintf("a read waits 0 to %s for an event", MaxEventWait)}
	}
	switch {
	case q.Limit == 0:
		return DefaultPageSize, nil
	case q.Limit < 0 || q.Limit > MaxPageSize:
		return 0, &auth.ValidationError{Field: "limit", Code: "limit.invalid", Message: fmt.Sprintf("a read answers 1 to %d events", MaxPageSize)}
	}
	return q.Limit, nil
}

// readsEvents checks that v reads the events of kinds of the organization (repoID uuid.Nil) or of one of its
// repositories, as a webhook of them there takes, of v's own, since a visitor reads none: ErrNotFound without org.read
// at the organization or repo.read on the repository, which may be public; ErrEventsUnreadable without repo.read there
// of v's own, or issues.read for issues' events.
func (s *Service) readsEvents(ctx context.Context, v Viewer, orgID, repoID uuid.UUID, kinds []Kind) error {
	scope, scopeID, readPermission := auth.ScopeOrganization, orgID, orgs.PermRead
	if repoID != uuid.Nil {
		scope, scopeID, readPermission = auth.ScopeRepository, repoID, repos.PermRead
	}
	held, err := s.authz.Holds(ctx, v.ID, scope, scopeID)
	if err != nil {
		return fmt.Errorf("reading the viewer's permissions: %w", err)
	}
	if !slices.Contains(held, readPermission) {
		return ErrNotFound
	}
	own, err := s.authz.Own(ctx, v.ID, scope, scopeID)
	if err != nil {
		return fmt.Errorf("reading the viewer's own permissions: %w", err)
	}
	switch {
	case !slices.Contains(own, repos.PermRead):
		return fmt.Errorf("%w: %s of the viewer's own at the %s", ErrEventsUnreadable, repos.PermRead, scope)
	case slices.ContainsFunc(kinds, func(k Kind) bool { return slices.Contains(issueKinds, k) }) && !slices.Contains(own, issues.PermRead):
		return fmt.Errorf("%w: %s of the viewer's own at the %s", ErrEventsUnreadable, issues.PermRead, scope)
	}
	return nil
}
