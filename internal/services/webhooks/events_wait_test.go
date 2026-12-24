package webhooks_test

import (
	"cmp"
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/auth/authtest"
	"cobranch.dev/internal/services/live/livetest"
	"cobranch.dev/internal/services/webhooks"
	"cobranch.dev/internal/services/webhooks/webhookstest"
)

// soon is how long a read that waits may take to answer an event that came while it waited. It is far below
// MaxEventWait, so a read that answered only once its wait ended fails.
const soon = 5 * time.Second

// answer is what a read answered and how long it took.
type answer struct {
	page webhooks.EventPage
	err  error
	took time.Duration
}

// notified is the fixture's service with a notifier that the test wakes.
func (f *fixture) notified() (*webhooks.Service, *livetest.Notifier) {
	n := &livetest.Notifier{}
	return webhooks.NewService(f.store, auth.NewAuthorizer(f.orgs), authtest.Sealer{}).WithRESTURL("https://api.example.com").WithNotifier(n), n
}

// pushAt is a push to website's main that transaction transactionID records.
func (f *fixture) pushAt(transactionID int64) webhookstest.Recent {
	id := uuid.New()
	return webhookstest.Recent{OrgID: f.acme, RepoID: f.website, Kind: webhooks.KindPush, Branch: "main", RecordedEvent: webhooks.RecordedEvent{
		Position: webhooks.Position{TransactionID: transactionID, EventID: id}, Event: json.RawMessage(`{"id":"` + id.String() + `","kind":"push"}`)}}
}

// settledAt moves the fixture's database to no transaction running, the next one being nextID.
func settledAt(nextID int64) webhooks.TransactionSnapshot {
	return webhooks.TransactionSnapshot{OldestRunningID: nextID, NextID: nextID}
}

// fromNow is a cursor at now on the fixture, whose database runs no transaction and starts the next at 20.
func (f *fixture) fromNow(ctx context.Context, t *testing.T) webhooks.EventCursor {
	t.Helper()
	f.store.Snapshot = settledAt(20)
	page, err := f.service.Events(ctx, f.olivia, f.acme, uuid.Nil, webhooks.EventQuery{Kinds: allKinds})
	if err != nil {
		t.Fatal(err)
	}
	return page.Cursor
}

// startWaiting starts Olivia's read of q's events of Acme, or of website when repoID names it, on service, and returns
// once the read waits: it has read once, and it watches what it reads when n isn't nil.
func (f *fixture) startWaiting(ctx context.Context, t *testing.T, service *webhooks.Service, n *livetest.Notifier, repoID uuid.UUID, q webhooks.EventQuery) <-chan answer {
	t.Helper()
	out := make(chan answer, 1)
	before, start := f.store.ReadCount(), time.Now()
	go func() {
		page, err := service.Events(ctx, f.olivia, f.acme, repoID, q)
		out <- answer{page: page, err: err, took: time.Since(start)}
	}()
	watched := cmp.Or(repoID, f.acme)
	for deadline := time.Now().Add(soon); f.store.ReadCount() == before || n != nil && n.Watching(watched) == 0; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatal("the read never started to wait")
		}
	}
	return out
}

// awaitReads waits until the store has answered count reads of events.
func (f *fixture) awaitReads(t *testing.T, count int) {
	t.Helper()
	for deadline := time.Now().Add(soon); f.store.ReadCount() < count; time.Sleep(time.Millisecond) {
		if time.Now().After(deadline) {
			t.Fatalf("%d reads of events, want %d", f.store.ReadCount(), count)
		}
	}
}

// answered is what a read answers within soon.
func answered(t *testing.T, read <-chan answer) answer {
	t.Helper()
	select {
	case a := <-read:
		return a
	case <-time.After(webhooks.MaxEventWait + soon):
		t.Fatal("the read never answered")
		return answer{}
	}
}

// answeredSoon fails unless a answered want's events, and before soon.
func answeredSoon(t *testing.T, a answer, want ...webhookstest.Recent) error {
	t.Helper()
	if a.err == nil && (!sameIDs(eventIDs(t, a.page.Events), want...) || a.took >= soon) {
		t.Errorf("answered %+v after %s, want %d events before %s", a.page, a.took, len(want), soon)
	}
	return passed(a.err)
}

func TestReadEventsWaits(t *testing.T) {
	t.Parallel()
	pushes := func(cursor webhooks.EventCursor, wait time.Duration) webhooks.EventQuery {
		return webhooks.EventQuery{Kinds: []webhooks.Kind{webhooks.KindPush}, Cursor: cursor, Wait: wait}
	}
	runManageCases(t, []manageCase{
		{name: "an event recorded while the organization's read waits answers before the wait ends", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			service, n := f.notified()
			read := f.startWaiting(ctx, t, service, n, uuid.Nil, pushes(f.fromNow(ctx, t), webhooks.MaxEventWait))
			push := f.pushAt(21)
			f.store.Record(settledAt(22), push)
			n.Wake(f.acme)
			return answeredSoon(t, answered(t, read), push)
		}},
		{name: "an event recorded while a repository's read waits answers before the wait ends", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			service, n := f.notified()
			read := f.startWaiting(ctx, t, service, n, f.website, pushes(f.fromNow(ctx, t), webhooks.MaxEventWait))
			push := f.pushAt(21)
			f.store.Record(settledAt(22), push)
			n.Wake(f.website)
			return answeredSoon(t, answered(t, read), push)
		}},
		{name: "none answers none and the cursor it reached once the wait ends", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			service, n := f.notified()
			cursor := f.fromNow(ctx, t)
			wait := 200 * time.Millisecond
			a := answered(t, f.startWaiting(ctx, t, service, n, uuid.Nil, pushes(cursor, wait)))
			if a.err == nil && (a.page.Events == nil || len(a.page.Events) != 0 || a.page.Cursor.Position != cursor.Position || a.took < wait || a.took >= soon) {
				t.Errorf("answered %+v after %s, want none after %s", a.page, a.took, wait)
			}
			return passed(a.err)
		}},
		{name: "an event an older transaction hid at the wake answers a second later", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			service, n := f.notified()
			read := f.startWaiting(ctx, t, service, n, uuid.Nil, pushes(f.fromNow(ctx, t), webhooks.MaxEventWait))
			// 22 commits its push while 21 still runs, and the wake's read stops below 21.
			push := f.pushAt(22)
			f.store.Record(webhooks.TransactionSnapshot{OldestRunningID: 21, RunningIDs: []int64{21}, NextID: 23}, push)
			reads := f.store.ReadCount()
			n.Wake(f.acme)
			f.awaitReads(t, reads+1)
			f.store.Record(settledAt(23))
			return answeredSoon(t, answered(t, read), push)
		}},
		{name: "an event an older transaction hides past the first recheck answers at a later one", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			service, n := f.notified()
			read := f.startWaiting(ctx, t, service, n, uuid.Nil, pushes(f.fromNow(ctx, t), webhooks.MaxEventWait))
			push := f.pushAt(22)
			f.store.Record(webhooks.TransactionSnapshot{OldestRunningID: 21, RunningIDs: []int64{21}, NextID: 23}, push)
			reads := f.store.ReadCount()
			n.Wake(f.acme)
			// The wake's read and the recheck a second later both stop below 21, which still runs.
			f.awaitReads(t, reads+2)
			f.store.Record(settledAt(23))
			return answeredSoon(t, answered(t, read), push)
		}},
		{name: "without a notifier, the read reads again every second", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			read := f.startWaiting(ctx, t, f.service, nil, uuid.Nil, pushes(f.fromNow(ctx, t), webhooks.MaxEventWait))
			push := f.pushAt(21)
			f.store.Record(settledAt(22), push)
			return answeredSoon(t, answered(t, read), push)
		}},
	})
}

func TestReadEventsWaitsFromATime(t *testing.T) {
	t.Parallel()
	runManageCases(t, []manageCase{
		{name: "an event recorded while a read from a time waits answers before the wait ends", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			service, n := f.notified()
			f.store.Snapshot = settledAt(20)
			since := time.Now()
			read := f.startWaiting(ctx, t, service, n, uuid.Nil, webhooks.EventQuery{Kinds: []webhooks.Kind{webhooks.KindPush}, Since: since, Wait: webhooks.MaxEventWait})
			push := f.pushAt(21)
			push.RecordedAt = since
			f.store.Record(settledAt(22), push)
			n.Wake(f.acme)
			return answeredSoon(t, answered(t, read), push)
		}},
	})
}

func TestReadEventsWaitEnds(t *testing.T) {
	t.Parallel()
	pushes := func(cursor webhooks.EventCursor, wait time.Duration) webhooks.EventQuery {
		return webhooks.EventQuery{Kinds: []webhooks.Kind{webhooks.KindPush}, Cursor: cursor, Wait: wait}
	}
	runManageCases(t, []manageCase{
		{name: "without a cursor, the read answers at once", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			service, _ := f.notified()
			f.store.Snapshot = settledAt(20)
			start := time.Now()
			page, err := service.Events(ctx, f.olivia, f.acme, uuid.Nil, pushes(webhooks.EventCursor{}, webhooks.MaxEventWait))
			if took := time.Since(start); err == nil && (len(page.Events) != 0 || took >= soon) {
				t.Errorf("answered %+v after %s, want none at once", page, took)
			}
			return passed(err)
		}},
		{name: "a cursor older than a day answers at once, cut short", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			service, _ := f.notified()
			f.store.Snapshot = settledAt(20)
			old := webhooks.EventCursor{Position: webhooks.Position{TransactionID: 5}, ReadAt: time.Now().Add(-webhooks.KeepEvents - time.Minute)}
			start := time.Now()
			page, err := service.Events(ctx, f.olivia, f.acme, uuid.Nil, pushes(old, webhooks.MaxEventWait))
			if took := time.Since(start); err == nil && (!page.Truncated || took >= soon) {
				t.Errorf("answered %+v after %s, want it cut short at once", page, took)
			}
			return passed(err)
		}},
		{name: "a read whose caller leaves while it waits ends", wantErr: context.Canceled, run: func(ctx context.Context, t *testing.T, f *fixture) error {
			service, n := f.notified()
			ctx, cancel := context.WithCancel(ctx)
			read := f.startWaiting(ctx, t, service, n, uuid.Nil, pushes(f.fromNow(ctx, t), webhooks.MaxEventWait))
			cancel()
			a := answered(t, read)
			if a.took >= soon {
				t.Errorf("the read ended %s after it started", a.took)
			}
			return passed(a.err)
		}},
	})
}
