package postgres

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/webhooks"
)

// recentKinds reads the kinds of the organization's settled events that q names after after, in the order they were
// recorded, and the position of the last.
func recentKinds(t *testing.T, store *WebhookStore, orgID uuid.UUID, q webhooks.RecentQuery) ([]webhooks.Kind, webhooks.Position) {
	t.Helper()
	ctx := context.Background()
	snapshot, err := store.TransactionSnapshot(ctx, orgID)
	if err != nil {
		t.Fatal(err)
	}
	q.Horizon, q.Limit = snapshot.OldestRunningID, webhooks.MaxPageSize
	if q.Kinds == nil {
		q.Kinds = allKinds
	}
	recorded, err := store.RecentEvents(ctx, orgID, q)
	if err != nil {
		t.Fatal(err)
	}
	var kinds []webhooks.Kind
	last := q.After
	for _, e := range recorded {
		var event struct{ Kind webhooks.Kind }
		if err := json.Unmarshal(e.Event, &event); err != nil {
			t.Fatal(err)
		}
		if e.TransactionID < last.TransactionID {
			t.Errorf("event %s of transaction %d came after transaction %d's", event.Kind, e.TransactionID, last.TransactionID)
		}
		kinds, last = append(kinds, event.Kind), e.Position
	}
	return kinds, last
}

// settleTransactions waits until every transaction that began before it has ended, so that a read takes every event
// recorded so far: the transactions of the tests running beside this one hold the horizon back until they end.
func settleTransactions(t *testing.T, f *gitFixture, store *WebhookStore) {
	t.Helper()
	ctx := context.Background()
	var mark int64
	if err := f.pool.QueryRow(ctx, "SELECT pg_current_xact_id()::text::bigint").Scan(&mark); err != nil {
		t.Fatal(err)
	}
	for deadline := time.Now().Add(time.Minute); ; time.Sleep(20 * time.Millisecond) {
		snapshot, err := store.TransactionSnapshot(ctx, f.acme.ID)
		switch {
		case err != nil:
			t.Fatal(err)
		case snapshot.OldestRunningID > mark:
			return
		case time.Now().After(deadline):
			t.Fatalf("transaction %d still running a minute after %d began", snapshot.OldestRunningID, mark)
		}
	}
}

// TestRecentEvents records a repository's pushes, runs, branches, reviews and issues with no webhook to want them, and
// reads them back in the order they were recorded: the organization's, a branch's, some kinds' and those since a time,
// none of a transaction still running until it commits, and from a snapshot, only those of the transactions it found
// unsettled; then forgets them.
func TestRecentEvents(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	store, ctx := NewWebhookStore(f.pool), context.Background()
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", jobsFile))
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}},
		commit(shaB, person("Olivia", "olivia@example.com"), shaA)), tip(t, "main", "blob-1", jobsFile))
	feature := pushFeature(t, f)
	var pushedAt time.Time
	if err := f.pool.QueryRow(ctx, "SELECT clock_timestamp()").Scan(&pushedAt); err != nil {
		t.Fatal(err)
	}
	exec(ctx, t, f.pool, "UPDATE branches SET status = 'ready' WHERE id = $1", feature)
	exec(ctx, t, f.pool, "INSERT INTO events (actor_id, kind, subject_id, details, org_id) VALUES ($1, 'review.submitted', $2, $3::jsonb, $4)",
		f.max, uuid.New(), `{"repo": "`+f.website.ID.String()+`", "sha": "`+shaC+`", "state": "approved"}`, f.acme.ID)

	settleTransactions(t, f.gitFixture, store)
	all, last := recentKinds(t, store, f.acme.ID, webhooks.RecentQuery{})
	want := []webhooks.Kind{webhooks.KindPush, webhooks.KindPush, webhooks.KindRunEnded, webhooks.KindPush, webhooks.KindBranchStatusChanged,
		webhooks.KindReviewSubmitted}
	if !slices.Equal(all, want) {
		t.Fatalf("the organization's events = %v, want %v", all, want)
	}
	for _, c := range []struct {
		name string
		q    webhooks.RecentQuery
		want []webhooks.Kind
	}{
		{"feature's", webhooks.RecentQuery{RepoID: f.website.ID, Branch: "feature"},
			[]webhooks.Kind{webhooks.KindPush, webhooks.KindBranchStatusChanged, webhooks.KindReviewSubmitted}},
		{"main's", webhooks.RecentQuery{RepoID: f.website.ID, Branch: "main"}, []webhooks.Kind{webhooks.KindPush, webhooks.KindPush, webhooks.KindRunEnded}},
		{"another repository's", webhooks.RecentQuery{RepoID: f.secret.ID}, nil},
		{"runs' alone", webhooks.RecentQuery{Kinds: []webhooks.Kind{webhooks.KindRunEnded}}, []webhooks.Kind{webhooks.KindRunEnded}},
		{"since feature's push", webhooks.RecentQuery{Since: pushedAt}, []webhooks.Kind{webhooks.KindBranchStatusChanged, webhooks.KindReviewSubmitted}},
		{"main's since feature's push", webhooks.RecentQuery{RepoID: f.website.ID, Branch: "main", Since: pushedAt}, nil},
		{"since an hour from now", webhooks.RecentQuery{Since: time.Now().Add(time.Hour)}, nil},
	} {
		if got, _ := recentKinds(t, store, f.acme.ID, c.q); !slices.Equal(got, c.want) {
			t.Errorf("%s = %v, want %v", c.name, got, c.want)
		}
	}
	assertRunningEventWaits(t, f, store, last)
	assertSnapshotSkipsSettled(t, f, store)
	if forgotten, err := store.ForgetEvents(ctx, time.Now().Add(time.Hour)); err != nil || forgotten != int64(len(all))+5 {
		t.Errorf("ForgetEvents() = %d, %v; want every one of the %d", forgotten, err, len(all)+5)
	}
}

// assertSnapshotSkipsSettled fails t unless a read from a snapshot takes the events of the transactions running then
// and of those that began later, but none of a transaction that had committed before it.
func assertSnapshotSkipsSettled(t *testing.T, f *jobsFixture, store *WebhookStore) {
	t.Helper()
	ctx := context.Background()
	running, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = running.Rollback(ctx) }() // a committed transaction refuses it, as it should
	if _, err := running.Exec(ctx, "INSERT INTO events (actor_id, kind, subject_id, details, org_id) VALUES ($1, 'issue.deleted', $2, $3::jsonb, $4)",
		f.max, f.acme.ID, `{"issue": "`+uuid.NewString()+`", "number": 8, "title": "Fix that", "repo": "`+f.website.ID.String()+`"}`, f.acme.ID); err != nil {
		t.Fatal(err)
	}
	exec(ctx, t, f.pool, "UPDATE branches SET status = 'ready' WHERE repo_id = $1 AND name = 'feature'", f.website.ID)
	snapshot, err := store.TransactionSnapshot(ctx, f.acme.ID)
	if err != nil || len(snapshot.RunningIDs) == 0 || snapshot.OldestRunningID > snapshot.RunningIDs[0] || snapshot.NextID <= snapshot.RunningIDs[0] {
		t.Fatalf("TransactionSnapshot() = %+v, %v; want the running transaction in it", snapshot, err)
	}
	exec(ctx, t, f.pool, "UPDATE branches SET status = 'blocked' WHERE repo_id = $1 AND name = 'feature'", f.website.ID)
	if err := running.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	settleTransactions(t, f.gitFixture, store)
	got, _ := recentKinds(t, store, f.acme.ID, webhooks.RecentQuery{After: webhooks.Position{TransactionID: snapshot.OldestRunningID},
		Unsettled: &webhooks.Unsettled{IDs: snapshot.RunningIDs, NextID: snapshot.NextID}})
	if want := []webhooks.Kind{webhooks.KindIssueChanged, webhooks.KindBranchStatusChanged}; !slices.Equal(got, want) {
		t.Errorf("events from the snapshot = %v, want %v: the running transaction's and the later one's alone", got, want)
	}
}

// assertRunningEventWaits fails t unless an event that a transaction still running records, after the position last,
// is read only once the transaction commits, and after last.
func assertRunningEventWaits(t *testing.T, f *jobsFixture, store *WebhookStore, last webhooks.Position) {
	t.Helper()
	ctx := context.Background()
	tx, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(ctx) }() // a committed transaction refuses it, as it should
	if _, err := tx.Exec(ctx, "INSERT INTO events (actor_id, kind, subject_id, details, org_id) VALUES ($1, 'issue.deleted', $2, $3::jsonb, $4)",
		f.max, f.acme.ID, `{"issue": "`+uuid.NewString()+`", "number": 7, "title": "Fix it", "repo": "`+f.website.ID.String()+`"}`, f.acme.ID); err != nil {
		t.Fatal(err)
	}
	// A later transaction that commits first must not pass the running one by.
	exec(ctx, t, f.pool, "UPDATE branches SET status = 'blocked' WHERE repo_id = $1 AND name = 'feature'", f.website.ID)
	if got, _ := recentKinds(t, store, f.acme.ID, webhooks.RecentQuery{After: last}); len(got) != 0 {
		t.Errorf("events while one runs = %v, want none past it", got)
	}
	if err := tx.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	settleTransactions(t, f.gitFixture, store)
	want := []webhooks.Kind{webhooks.KindIssueChanged, webhooks.KindBranchStatusChanged}
	if got, _ := recentKinds(t, store, f.acme.ID, webhooks.RecentQuery{After: last}); !slices.Equal(got, want) {
		t.Errorf("events once it committed = %v, want %v", got, want)
	}
}

// TestRecordedEventsWakeTheirWatchers records an event of a repository's and checks that it wakes those who watch its
// organization or the repository on the changes hub, for the reads that wait for an event, and nobody else.
func TestRecordedEventsWakeTheirWatchers(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	hub := ListenChanges(ctx, f.pool)
	acme, stopAcme := hub.Watch(f.acme.ID)
	defer stopAcme()
	website, stopWebsite := hub.Watch(f.website.ID)
	defer stopWebsite()
	secret, stopSecret := hub.Watch(f.secret.ID)
	defer stopSecret()
	// Every watcher wakes once the hub starts to listen.
	for _, wake := range []<-chan struct{}{acme, website, secret} {
		select {
		case <-wake:
		case <-time.After(10 * time.Second):
			t.Fatal("no wake once the hub listened")
		}
	}
	exec(ctx, t, f.pool, "INSERT INTO events (actor_id, kind, subject_id, details, org_id) VALUES ($1, 'review.submitted', $2, $3::jsonb, $4)",
		f.max, uuid.New(), `{"repo": "`+f.website.ID.String()+`", "sha": "`+shaC+`", "state": "approved"}`, f.acme.ID)
	for name, wake := range map[string]<-chan struct{}{"the organization's": acme, "the repository's": website} {
		select {
		case <-wake:
		case <-time.After(10 * time.Second):
			t.Errorf("the review didn't wake %s watcher", name)
		}
	}
	select {
	case <-secret:
		t.Error("a review of website woke another repository's watcher")
	case <-time.After(200 * time.Millisecond):
	}
}
