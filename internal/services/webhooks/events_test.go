package webhooks_test

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/webhooks"
	"cobranch.dev/internal/services/webhooks/webhookstest"
)

// eventsHorizon is the oldest transaction still running in withRecent's database.
const eventsHorizon = 20

// recent are the events withRecent records: a push to website's main two hours ago, an issue changed half an hour
// ago, a run on website's feature ten minutes ago and an event of another organization, all settled, and a push still
// running.
type recent struct {
	push, issue, run, elsewhere, running webhookstest.Recent
}

// withRecent records recent's events in the fixture's store, below and above eventsHorizon, with the transaction at
// eventsHorizon and the running push's running.
func (f *fixture) withRecent() recent {
	event := func(transactionID int64, orgID uuid.UUID, kind webhooks.Kind, branch string, age time.Duration) webhookstest.Recent {
		id := uuid.New()
		body := `{"id":"` + id.String() + `","kind":"` + string(kind) + `","organization":{"id":"` + orgID.String() + `","slug":"acme"},` +
			`"repository":{"id":"` + f.website.String() + `","slug":"website"}}`
		return webhookstest.Recent{OrgID: orgID, RepoID: f.website, Kind: kind, Branch: branch, RecordedAt: time.Now().Add(-age),
			RecordedEvent: webhooks.RecordedEvent{Position: webhooks.Position{TransactionID: transactionID, EventID: id}, Event: json.RawMessage(body)}}
	}
	r := recent{push: event(10, f.acme, webhooks.KindPush, "main", 2*time.Hour), issue: event(11, f.acme, webhooks.KindIssueChanged, "", 30*time.Minute),
		run: event(12, f.acme, webhooks.KindRunEnded, "feature", 10*time.Minute), elsewhere: event(12, uuid.New(), webhooks.KindPush, "main", 10*time.Minute),
		running: event(eventsHorizon+5, f.acme, webhooks.KindPush, "main", time.Minute)}
	f.store.Recent = []webhookstest.Recent{r.push, r.issue, r.run, r.elsewhere, r.running}
	f.store.Snapshot = webhooks.TransactionSnapshot{OldestRunningID: eventsHorizon, RunningIDs: []int64{eventsHorizon, eventsHorizon + 5}, NextID: eventsHorizon + 10}
	return r
}

// anHourAgo is a cursor before every event withRecent records, read an hour ago.
func anHourAgo() webhooks.EventCursor {
	return webhooks.EventCursor{Position: webhooks.Position{TransactionID: 5}, ReadAt: time.Now().Add(-time.Hour)}
}

// allKinds are every kind of event.
var allKinds = webhooks.Kinds

// atNow reports whether c is a cursor at the horizon, read just now.
func atNow(c webhooks.EventCursor) bool {
	return c.Position == webhooks.Position{TransactionID: eventsHorizon} && time.Since(c.ReadAt) < time.Minute
}

// eventIDs are the IDs of events, in their order.
func eventIDs(t *testing.T, events []json.RawMessage) []uuid.UUID {
	t.Helper()
	out := make([]uuid.UUID, 0, len(events))
	for _, e := range events {
		var got webhooks.Event
		if err := json.Unmarshal(e, &got); err != nil {
			t.Fatal(err)
		}
		out = append(out, got.ID)
	}
	return out
}

func sameIDs(got []uuid.UUID, want ...webhookstest.Recent) bool {
	if len(got) != len(want) {
		return false
	}
	for i, r := range want {
		if got[i] != r.EventID {
			return false
		}
	}
	return true
}

func TestReadEvents(t *testing.T) {
	runManageCases(t, []manageCase{
		{name: "without a cursor, none and a cursor at now", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			f.withRecent()
			page, err := f.service.Events(ctx, f.olivia, f.acme, uuid.Nil, webhooks.EventQuery{Kinds: allKinds})
			if err == nil && (page.Events == nil || len(page.Events) != 0 || !atNow(page.Cursor) || page.Truncated || page.Full) {
				t.Errorf("page = %+v", page)
			}
			return passed(err)
		}},
		{name: "the organization's of the kinds asked for, settled, in order, with their URLs", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			r := f.withRecent()
			page, err := f.service.Events(ctx, f.olivia, f.acme, uuid.Nil,
				webhooks.EventQuery{Kinds: []webhooks.Kind{webhooks.KindRunEnded, webhooks.KindPush, webhooks.KindPush}, Cursor: anHourAgo()})
			if err == nil && (!sameIDs(eventIDs(t, page.Events), r.push, r.run) || !atNow(page.Cursor) || page.Full ||
				!strings.Contains(string(page.Events[0]), `"url":"https://api.example.com/v1/orgs/acme/repos/website"`)) {
				t.Errorf("page = %+v", page)
			}
			return passed(err)
		}},
		{name: "a full read starts the next after its last, at its cursor's time", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			r := f.withRecent()
			from := anHourAgo()
			page, err := f.service.Events(ctx, f.olivia, f.acme, uuid.Nil, webhooks.EventQuery{Kinds: allKinds, Cursor: from, Limit: 2})
			if err == nil && (!sameIDs(eventIDs(t, page.Events), r.push, r.issue) || !page.Full ||
				page.Cursor != webhooks.EventCursor{Position: r.issue.Position, ReadAt: from.ReadAt}) {
				t.Errorf("page = %+v", page)
			}
			next, err := f.service.Events(ctx, f.olivia, f.acme, uuid.Nil, webhooks.EventQuery{Kinds: allKinds, Cursor: page.Cursor, Limit: 2})
			if err == nil && (!sameIDs(eventIDs(t, next.Events), r.run) || next.Full || !atNow(next.Cursor)) {
				t.Errorf("next = %+v", next)
			}
			return passed(err)
		}},
		{name: "a repository's branch's", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			r := f.withRecent()
			page, err := f.service.Events(ctx, f.gwen, f.acme, f.website, webhooks.EventQuery{Kinds: []webhooks.Kind{webhooks.KindPush, webhooks.KindRunEnded},
				Branch: "feature", Cursor: anHourAgo()})
			if err == nil && !sameIDs(eventIDs(t, page.Events), r.run) {
				t.Errorf("page = %+v", page)
			}
			return passed(err)
		}},
	})
}

func TestReadEventsFromNow(t *testing.T) {
	runManageCases(t, []manageCase{
		{name: "the transactions running then, not those settled before", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			event := func(transactionID int64) webhookstest.Recent {
				id := uuid.New()
				return webhookstest.Recent{OrgID: f.acme, RepoID: f.website, Kind: webhooks.KindPush, Branch: "main", RecordedEvent: webhooks.RecordedEvent{
					Position: webhooks.Position{TransactionID: transactionID, EventID: id}, Event: json.RawMessage(`{"id":"` + id.String() + `","kind":"push"}`)}}
			}
			read := func(c webhooks.EventCursor, snapshot webhooks.TransactionSnapshot) (webhooks.EventPage, error) {
				f.store.Snapshot = snapshot
				return f.service.Events(ctx, f.olivia, f.acme, uuid.Nil, webhooks.EventQuery{Kinds: allKinds, Cursor: c})
			}
			// At the first read, 20 and 23 are running, 21 and 22 have committed, and 26 hasn't begun.
			settled, runningThen, later := event(21), event(23), event(27)
			f.store.Recent = []webhookstest.Recent{settled, runningThen, later}
			start, err := read(webhooks.EventCursor{}, webhooks.TransactionSnapshot{OldestRunningID: 20, RunningIDs: []int64{20, 23}, NextID: 26})
			if err != nil || start.Cursor.TransactionID != 20 || start.Cursor.Unsettled == nil || len(start.Events) != 0 {
				return fmt.Errorf("from now = %+v, %w", start, err)
			}
			waiting, err := read(start.Cursor, webhooks.TransactionSnapshot{OldestRunningID: 23, RunningIDs: []int64{23}, NextID: 28})
			if err != nil || len(waiting.Events) != 0 || waiting.Cursor.TransactionID != 23 || waiting.Cursor.Unsettled == nil ||
				!slices.Equal(waiting.Cursor.Unsettled.IDs, []int64{23}) {
				return fmt.Errorf("while 23 runs = %+v, %w", waiting, err)
			}
			settledSince, err := read(waiting.Cursor, webhooks.TransactionSnapshot{OldestRunningID: 30, NextID: 30})
			if err != nil || !sameIDs(eventIDs(t, settledSince.Events), runningThen, later) || settledSince.Cursor.Position != (webhooks.Position{TransactionID: 30}) ||
				settledSince.Cursor.Unsettled != nil {
				return fmt.Errorf("once 23 settled = %+v, %w", settledSince, err)
			}
			return nil
		}},
		{name: "none running: from the next transaction on", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			f.withRecent()
			f.store.Snapshot = webhooks.TransactionSnapshot{OldestRunningID: 40, NextID: 40}
			page, err := f.service.Events(ctx, f.olivia, f.acme, uuid.Nil, webhooks.EventQuery{Kinds: allKinds})
			if err == nil && (page.Cursor.Position != webhooks.Position{TransactionID: 40} || page.Cursor.Unsettled != nil) {
				t.Errorf("page = %+v", page)
			}
			return passed(err)
		}},
	})
}

func TestReadEventsSince(t *testing.T) {
	runManageCases(t, []manageCase{
		{name: "those recorded since the time, settled, and a cursor at now", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			r := f.withRecent()
			page, err := f.service.Events(ctx, f.olivia, f.acme, uuid.Nil, webhooks.EventQuery{Kinds: allKinds, Since: time.Now().Add(-time.Hour)})
			if err == nil && (!sameIDs(eventIDs(t, page.Events), r.issue, r.run) || !atNow(page.Cursor) || page.Cursor.Unsettled != nil || page.Truncated ||
				page.Full) {
				t.Errorf("page = %+v", page)
			}
			next, err := f.service.Events(ctx, f.olivia, f.acme, uuid.Nil, webhooks.EventQuery{Kinds: allKinds, Cursor: page.Cursor})
			if err == nil && len(next.Events) != 0 {
				t.Errorf("next = %+v", next)
			}
			return passed(err)
		}},
		{name: "a full read starts the next after its last, at the time", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			r := f.withRecent()
			since := time.Now().Add(-time.Hour)
			page, err := f.service.Events(ctx, f.olivia, f.acme, uuid.Nil, webhooks.EventQuery{Kinds: allKinds, Since: since, Limit: 1})
			if err == nil && (!sameIDs(eventIDs(t, page.Events), r.issue) || !page.Full ||
				page.Cursor != webhooks.EventCursor{Position: r.issue.Position, ReadAt: since}) {
				t.Errorf("page = %+v", page)
			}
			next, err := f.service.Events(ctx, f.olivia, f.acme, uuid.Nil, webhooks.EventQuery{Kinds: allKinds, Cursor: page.Cursor})
			if err == nil && (!sameIDs(eventIDs(t, next.Events), r.run) || !atNow(next.Cursor)) {
				t.Errorf("next = %+v", next)
			}
			return passed(err)
		}},
	})
}

func TestReadEventsSinceSlack(t *testing.T) {
	runManageCases(t, []manageCase{
		{name: "one recorded within the slack before the time too, none recorded before the slack", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			r := f.withRecent()
			page, err := f.service.Events(ctx, f.olivia, f.acme, uuid.Nil,
				webhooks.EventQuery{Kinds: allKinds, Since: r.run.RecordedAt.Add(webhooks.SinceSlack - time.Second)})
			if err == nil && !sameIDs(eventIDs(t, page.Events), r.run) {
				t.Errorf("within the slack = %+v", page)
			}
			page, err = f.service.Events(ctx, f.olivia, f.acme, uuid.Nil,
				webhooks.EventQuery{Kinds: allKinds, Since: r.run.RecordedAt.Add(webhooks.SinceSlack + time.Second)})
			if err == nil && len(page.Events) != 0 {
				t.Errorf("before the slack = %+v", page)
			}
			return passed(err)
		}},
	})
}

func TestReadEventsSinceBounds(t *testing.T) {
	runManageCases(t, []manageCase{
		{name: "a repository's branch's since the time", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			r := f.withRecent()
			page, err := f.service.Events(ctx, f.gwen, f.acme, f.website, webhooks.EventQuery{Kinds: []webhooks.Kind{webhooks.KindPush, webhooks.KindRunEnded},
				Branch: "feature", Since: time.Now().Add(-3 * time.Hour)})
			if err == nil && !sameIDs(eventIDs(t, page.Events), r.run) {
				t.Errorf("page = %+v", page)
			}
			return passed(err)
		}},
		{name: "a time ahead of now, none and a cursor at now", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			f.withRecent()
			page, err := f.service.Events(ctx, f.olivia, f.acme, uuid.Nil, webhooks.EventQuery{Kinds: allKinds, Since: time.Now().Add(time.Minute)})
			if err == nil && (len(page.Events) != 0 || !atNow(page.Cursor) || page.Truncated) {
				t.Errorf("page = %+v", page)
			}
			return passed(err)
		}},
		{name: "a time older than a day, cut short", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			f.withRecent()
			page, err := f.service.Events(ctx, f.olivia, f.acme, uuid.Nil,
				webhooks.EventQuery{Kinds: allKinds, Since: time.Now().Add(-webhooks.KeepEvents - time.Minute)})
			if err == nil && (len(page.Events) != 0 || !page.Truncated || !atNow(page.Cursor) || page.Cursor.Unsettled == nil) {
				t.Errorf("page = %+v", page)
			}
			return passed(err)
		}},
		{name: "beside a cursor", wantErr: &auth.ValidationError{Code: "event.since_with_cursor"}, run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			f.withRecent()
			_, err := f.service.Events(ctx, f.olivia, f.acme, uuid.Nil, webhooks.EventQuery{Kinds: allKinds, Cursor: anHourAgo(), Since: time.Now().Add(-time.Hour)})
			return passed(err)
		}},
	})
}

func TestReadEventsCutShort(t *testing.T) {
	runManageCases(t, []manageCase{
		{name: "a cursor older than a day", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			f.withRecent()
			old := webhooks.EventCursor{Position: webhooks.Position{TransactionID: 5}, ReadAt: time.Now().Add(-webhooks.KeepEvents - time.Minute)}
			page, err := f.service.Events(ctx, f.olivia, f.acme, uuid.Nil, webhooks.EventQuery{Kinds: allKinds, Cursor: old})
			if err == nil && (len(page.Events) != 0 || !page.Truncated || !atNow(page.Cursor)) {
				t.Errorf("page = %+v", page)
			}
			return passed(err)
		}},
		{name: "a cursor past the horizon, from before a restore", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			f.withRecent()
			ahead := webhooks.EventCursor{Position: webhooks.Position{TransactionID: eventsHorizon + 1}, ReadAt: time.Now()}
			page, err := f.service.Events(ctx, f.olivia, f.acme, uuid.Nil, webhooks.EventQuery{Kinds: allKinds, Cursor: ahead})
			if err == nil && (len(page.Events) != 0 || !page.Truncated || !atNow(page.Cursor)) {
				t.Errorf("page = %+v", page)
			}
			return passed(err)
		}},
	})
}

func TestReadEventsRefused(t *testing.T) {
	read := func(v func(*fixture) webhooks.Viewer, repo bool, q webhooks.EventQuery) func(context.Context, *testing.T, *fixture) error {
		return func(ctx context.Context, _ *testing.T, f *fixture) error {
			repoID := uuid.Nil
			if repo {
				repoID = f.website
			}
			_, err := f.service.Events(ctx, v(f), f.acme, repoID, q)
			return passed(err)
		}
	}
	olivia := func(f *fixture) webhooks.Viewer { return f.olivia }
	gwen := func(f *fixture) webhooks.Viewer { return f.gwen }
	pushes := webhooks.EventQuery{Kinds: []webhooks.Kind{webhooks.KindPush}}
	runManageCases(t, []manageCase{
		{name: "no kind", wantErr: &auth.ValidationError{Code: "event.kind_missing"}, run: read(olivia, false, webhooks.EventQuery{})},
		{name: "a kind that isn't", wantErr: &auth.ValidationError{Code: "event.kind_invalid"},
			run: read(olivia, false, webhooks.EventQuery{Kinds: []webhooks.Kind{"branch.created"}})},
		{name: "a branch of the organization", wantErr: &auth.ValidationError{Code: "event.branch_invalid"},
			run: read(olivia, false, webhooks.EventQuery{Kinds: allKinds, Branch: "main"})},
		{name: "a branch on two lines", wantErr: &auth.ValidationError{Code: "event.branch_invalid"},
			run: read(olivia, true, webhooks.EventQuery{Kinds: allKinds, Branch: "main\nx"})},
		{name: "a wait below zero", wantErr: &auth.ValidationError{Code: "wait.invalid"},
			run: read(olivia, false, webhooks.EventQuery{Kinds: allKinds, Wait: -time.Second})},
		{name: "a wait too long", wantErr: &auth.ValidationError{Code: "wait.invalid"},
			run: read(olivia, false, webhooks.EventQuery{Kinds: allKinds, Wait: webhooks.MaxEventWait + time.Second})},
		{name: "a read too long", wantErr: &auth.ValidationError{Code: "limit.invalid"},
			run: read(olivia, false, webhooks.EventQuery{Kinds: allKinds, Limit: webhooks.MaxPageSize + 1})},
		{name: "one from outside finds no organization", wantErr: webhooks.ErrNotFound, run: read(func(f *fixture) webhooks.Viewer { return f.nia }, false, pushes)},
		{name: "one who reads no repository may not read the organization's", wantErr: webhooks.ErrEventsUnreadable,
			run: read(func(f *fixture) webhooks.Viewer { return f.hookKeeper() }, false, pushes)},
		{name: "a Guest who reads the repository may not read its issues'", wantErr: webhooks.ErrEventsUnreadable,
			run: read(gwen, true, webhooks.EventQuery{Kinds: []webhooks.Kind{webhooks.KindMessagePosted}})},
		{name: "a Guest who reads the repository reads its pushes", run: read(gwen, true, pushes)},
		{name: "an Owner reads all the organization's", run: read(olivia, false, webhooks.EventQuery{Kinds: allKinds})},
		{name: "a Member who maintains the repository reads all its", run: read(func(f *fixture) webhooks.Viewer { return f.max }, true, webhooks.EventQuery{Kinds: allKinds})},
		{name: "a visitor of a public repository reads none of its events", wantErr: webhooks.ErrEventsUnreadable,
			run: func(ctx context.Context, _ *testing.T, f *fixture) error {
				f.orgs.Installation.PublicAccess = orgs.PublicAccessAllowed
				f.orgs.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme)
				f.orgs.Grant(auth.AnonymousID, auth.RoleReader, auth.ScopeRepository, f.website)
				_, err := f.service.Events(ctx, f.nia, f.acme, f.website, pushes)
				return passed(err)
			}},
	})
}
