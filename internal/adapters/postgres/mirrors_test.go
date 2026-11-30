package postgres

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/publication"
)

// mirrorFixture is Acme's secretFixture with a MirrorStore and Git hosting's, and two secrets: token, the
// organization's, and key, website's.
type mirrorFixture struct {
	*secretFixture
	store      *MirrorStore
	g          *GitStore
	token, key uuid.UUID
}

func newMirrorFixture(t *testing.T) *mirrorFixture {
	t.Helper()
	f := &mirrorFixture{secretFixture: newSecretFixture(t)}
	f.store, f.g = NewMirrorStore(f.pool), NewGitStore(f.pool)
	f.token, f.key = f.create(t, uuid.Nil, "token", "sealed-token").ID, f.create(t, f.website.ID, "key", "sealed-key").ID
	return f
}

// mirror is a mirror of website's on remote url, with token for its credential.
func (f *mirrorFixture) mirror(url string) mirrors.Mirror {
	return mirrors.Mirror{ID: uuid.New(), OrgID: f.acme.ID, RepoID: f.website.ID, PrincipalID: uuid.New(), URL: url, Host: mirrors.HostGit,
		Username: "git", SecretID: f.token, Visibility: mirrors.VisibilityPrivate, OnDrift: mirrors.OnDriftRepair, State: mirrors.StateActive}
}

// add creates a mirror of website's on url, its principal granted its secret or not.
func (f *mirrorFixture) add(t *testing.T, url string, granted bool) mirrors.Mirror {
	t.Helper()
	m, err := f.store.Create(context.Background(), f.olivia, f.mirror(url), granted, mirrors.MaxPerRepository)
	if err != nil {
		t.Fatal(err)
	}
	return m
}

// queue is what the pushes and the mirror worker keep of a mirror, which the API doesn't show.
type queue struct {
	wanted, synced int64
	due            *time.Time
}

func (f *mirrorFixture) queue(t *testing.T, id uuid.UUID) queue {
	t.Helper()
	var q queue
	if err := f.pool.QueryRow(context.Background(), "SELECT wanted_generation, synced_generation, due_at FROM mirrors WHERE id = $1", id).
		Scan(&q.wanted, &q.synced, &q.due); err != nil {
		t.Fatal(err)
	}
	return q
}

// principal is the kind and the name of the principal with id.
func (f *mirrorFixture) principal(t *testing.T, id uuid.UUID) (kind, name string) {
	t.Helper()
	if err := f.pool.QueryRow(context.Background(), "SELECT kind, display_name FROM principals WHERE id = $1", id).Scan(&kind, &name); err != nil {
		t.Fatal(err)
	}
	return kind, name
}

func TestMirrorStoreCreate(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	granted, waiting := f.add(t, "https://git.example.com/acme/website.git", true), f.add(t, "ssh://git.example.com/acme/website.git", false)
	if granted.Version != 1 || granted.CreatedBy != f.olivia || granted.Sync != mirrors.SyncPending || granted.Protection != mirrors.ProtectionUnverified ||
		granted.State != mirrors.StateActive || granted.SecretID != f.token || granted.Host != mirrors.HostGit {
		t.Errorf("created %+v", granted)
	}
	if q := f.queue(t, granted.ID); q.wanted != 1 || q.synced != 0 || q.due == nil {
		t.Errorf("a new mirror's queue = %+v, want it due its first sync", q)
	}
	f.assertHolds(t, "created", []holding{
		{name: "the granted mirror on its secret", principal: granted.PrincipalID, secret: f.token, want: []string{"secrets.read"}},
		{name: "the granted mirror on another", principal: granted.PrincipalID, secret: f.key},
		{name: "the waiting mirror", principal: waiting.PrincipalID, secret: f.token},
	})
	if kind, name := f.principal(t, granted.PrincipalID); kind != string(auth.KindMirror) || name != "git.example.com/acme/website.git" {
		t.Errorf("the mirror's principal is a %s named %q", kind, name)
	}
	other := f.mirror("https://elsewhere.example.com/x.git")
	other.OrgID = uuid.New()
	tests := []struct {
		name   string
		mirror mirrors.Mirror
		want   error
	}{
		{name: "a taken remote", mirror: f.mirror("https://git.example.com/acme/website.git"), want: mirrors.ErrURLTaken},
		{name: "another organization's repository", mirror: other, want: mirrors.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if _, err := f.store.Create(ctx, f.olivia, tt.mirror, false, mirrors.MaxPerRepository); !errors.Is(err, tt.want) {
				t.Errorf("Create() = %v, want %v", err, tt.want)
			}
		})
	}
	list, err := f.store.List(ctx, f.acme.ID, f.website.ID)
	if err != nil || len(list) != 2 || list[0].ID != granted.ID || list[1].ID != waiting.ID {
		t.Errorf("List() = %+v, %v", list, err)
	}
	if list, err := f.store.List(ctx, f.acme.ID, f.secret.ID); err != nil || len(list) != 0 {
		t.Errorf("another repository's List() = %+v, %v", list, err)
	}
	for i := len(list); i < mirrors.MaxPerRepository; i++ {
		f.add(t, fmt.Sprintf("https://git.example.com/acme/copy-%d.git", i), false)
	}
	if _, err := f.store.Create(ctx, f.olivia, f.mirror("https://git.example.com/acme/one-too-many.git"), false, mirrors.MaxPerRepository); !errors.Is(err, mirrors.ErrTooMany) {
		t.Errorf("Create() past the limit = %v, want %v", err, mirrors.ErrTooMany)
	}
}

func TestMirrorStoreCredential(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	tests := []struct {
		name     string
		org, id  uuid.UUID
		wantRepo uuid.UUID
		wantErr  error
	}{
		{name: "the organization's", org: f.acme.ID, id: f.token},
		{name: "a repository's", org: f.acme.ID, id: f.key, wantRepo: f.website.ID},
		{name: "none", org: f.acme.ID, id: uuid.New(), wantErr: mirrors.ErrNotFound},
		{name: "another organization's", org: uuid.New(), id: f.token, wantErr: mirrors.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := f.store.Credential(context.Background(), tt.org, tt.id)
			if !errors.Is(err, tt.wantErr) || got.RepoID != tt.wantRepo {
				t.Errorf("Credential() = %+v, %v, want repository %s, %v", got, err, tt.wantRepo, tt.wantErr)
			}
		})
	}
}

// TestMirrorStoreChange changes one mirror step by step: each step starts from what the one before left.
func TestMirrorStoreChange(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	m := f.add(t, "https://git.example.com/acme/website.git", true)
	if _, err := f.pool.Exec(ctx, "UPDATE mirrors SET synced_generation = wanted_generation, due_at = NULL, sync = 'in_sync', synced_at = now(), checked_at = now(), protection = 'enforced' WHERE id = $1", m.ID); err != nil {
		t.Fatal(err)
	}
	version := m.Version + 1
	if _, err := f.store.Change(ctx, f.olivia, m.Version, m, mirrors.GrantKept); !errors.Is(err, mirrors.ErrChanged) {
		t.Errorf("Change() from an old version = %v, want %v", err, mirrors.ErrChanged)
	}
	steps := []struct {
		name      string
		set       func(*mirrors.Mirror)
		grant     mirrors.Grant
		wantSync  mirrors.Sync
		wantDue   bool
		wantHolds map[uuid.UUID][]string
	}{
		{name: "what it does on drift", set: func(m *mirrors.Mirror) { m.OnDrift = mirrors.OnDriftPause }, grant: mirrors.GrantKept,
			wantSync: mirrors.SyncInSync, wantHolds: map[uuid.UUID][]string{f.token: {"secrets.read"}}},
		{name: "paused", set: func(m *mirrors.Mirror) { m.State = mirrors.StatePaused }, grant: mirrors.GrantKept,
			wantSync: mirrors.SyncInSync, wantHolds: map[uuid.UUID][]string{f.token: {"secrets.read"}}},
		{name: "resumed in sync, due its check", set: func(m *mirrors.Mirror) { m.State = mirrors.StateActive }, grant: mirrors.GrantKept,
			wantSync: mirrors.SyncInSync, wantDue: true, wantHolds: map[uuid.UUID][]string{f.token: {"secrets.read"}}},
		{name: "aimed at another secret by one who grants it", set: func(m *mirrors.Mirror) { m.SecretID = f.key }, grant: mirrors.GrantMade,
			wantSync: mirrors.SyncPending, wantDue: true, wantHolds: map[uuid.UUID][]string{f.token: nil, f.key: {"secrets.read"}}},
		{name: "aimed at another remote by one who doesn't", set: func(m *mirrors.Mirror) { m.URL = "https://elsewhere.example.com/website.git" },
			grant: mirrors.GrantRevoked, wantSync: mirrors.SyncPending, wantDue: true, wantHolds: map[uuid.UUID][]string{f.token: nil, f.key: nil}},
	}
	for _, step := range steps {
		step.set(&m)
		got, err := f.store.Change(ctx, f.max, version, m, step.grant)
		if err != nil {
			t.Fatalf("%s: Change() = %v", step.name, err)
		}
		if got.URL != m.URL || got.OnDrift != m.OnDrift || got.State != m.State || got.SecretID != m.SecretID || got.UpdatedBy != f.max ||
			got.Version != version+1 || got.Sync != step.wantSync {
			t.Errorf("%s: Change() = %+v", step.name, got)
		}
		if left := step.name == "aimed at another remote by one who doesn't"; got.SyncedAt.IsZero() != left || got.CheckedAt.IsZero() != left ||
			(got.Protection == mirrors.ProtectionUnverified) != left {
			t.Errorf("%s: Change() = %+v, want what the remote was found to hold forgotten: %v", step.name, got, left)
		}
		if q := f.queue(t, m.ID); (q.due != nil) != step.wantDue || (step.grant != mirrors.GrantKept && q.synced != 0) {
			t.Errorf("%s: queue = %+v, want due %v", step.name, q, step.wantDue)
		}
		for secret, want := range step.wantHolds {
			f.assertHolds(t, step.name, []holding{{name: "the mirror", principal: m.PrincipalID, secret: secret, want: want}})
		}
		version = got.Version
		if _, err := f.pool.Exec(ctx, "UPDATE mirrors SET due_at = NULL WHERE id = $1", m.ID); err != nil {
			t.Fatal(err)
		}
		version++
	}
	if _, name := f.principal(t, m.PrincipalID); name != "elsewhere.example.com/website.git" {
		t.Errorf("the principal of a mirror aimed elsewhere is named %q", name)
	}
}

// TestMirrorStoreChangeRefused changes a mirror to a remote its repository mirrors to already, and one that isn't there.
func TestMirrorStoreChangeRefused(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	m := f.add(t, "https://elsewhere.example.com/website.git", true)
	taken := f.add(t, "https://git.example.com/acme/website.git", false)
	taken.URL = m.URL
	if _, err := f.store.Change(ctx, f.olivia, taken.Version, taken, mirrors.GrantRevoked); !errors.Is(err, mirrors.ErrURLTaken) {
		t.Errorf("Change() to a taken remote = %v, want %v", err, mirrors.ErrURLTaken)
	}
	gone := f.mirror("https://git.example.com/gone.git")
	if _, err := f.store.Change(ctx, f.olivia, mirrors.AnyVersion, gone, mirrors.GrantKept); !errors.Is(err, mirrors.ErrNotFound) {
		t.Errorf("Change() of none = %v, want %v", err, mirrors.ErrNotFound)
	}
}

// TestMirrorStoreWanted records pushes into a mirrored repository: each marks its mirrors behind, an active one due
// within two seconds and a paused one due nothing, which its resumption then makes due.
func TestMirrorStoreWanted(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	active, paused := f.add(t, "https://git.example.com/acme/website.git", true), f.add(t, "https://git.example.com/acme/paused.git", true)
	paused.State = mirrors.StatePaused
	paused, err := f.store.Change(ctx, f.olivia, paused.Version, paused, mirrors.GrantKept)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, "UPDATE mirrors SET synced_generation = wanted_generation, due_at = NULL, sync = 'in_sync' WHERE repo_id = $1", f.website.ID); err != nil {
		t.Fatal(err)
	}
	pushes := []git.Push{
		pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, person("Olivia", "olivia@example.com"))),
		pushOf(f.website.ID, f.olivia, "", []git.RefUpdate{{Name: "refs/tags/v1", Old: git.ZeroSHA, New: shaA}}),
		pushOf(f.secret.ID, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaB}}, commit(shaB, person("Olivia", "olivia@example.com"))),
	}
	for _, push := range pushes {
		if err := f.g.Record(ctx, push); err != nil {
			t.Fatal(err)
		}
	}
	if q := f.queue(t, active.ID); q.wanted != 3 || q.synced != 1 || q.due == nil || time.Until(*q.due) > 2*time.Second {
		t.Errorf("an active mirror after two pushes: %+v, want generation 3 wanted and a sync due within two seconds", q)
	}
	if q := f.queue(t, paused.ID); q.wanted != 3 || q.due != nil {
		t.Errorf("a paused mirror after two pushes: %+v, want generation 3 wanted and no sync due", q)
	}
	got, err := f.store.Get(ctx, active.ID)
	if err != nil || got.Sync != mirrors.SyncPending {
		t.Errorf("an active mirror after two pushes: sync %q, %v, want pending", got.Sync, err)
	}
	paused, err = f.store.Get(ctx, paused.ID)
	if err != nil {
		t.Fatal(err)
	}
	paused.State = mirrors.StateActive
	if _, err := f.store.Change(ctx, f.olivia, paused.Version, paused, mirrors.GrantKept); err != nil {
		t.Fatal(err)
	}
	if q := f.queue(t, paused.ID); q.due == nil {
		t.Errorf("a mirror resumed behind its repository: %+v, want a sync due", q)
	}
}

func TestMirrorStoreDelete(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	m, kept := f.add(t, "https://git.example.com/acme/website.git", true), f.add(t, "https://git.example.com/acme/kept.git", true)
	if err := f.store.Delete(ctx, f.olivia, m.ID, m.Version+1); !errors.Is(err, mirrors.ErrChanged) {
		t.Errorf("Delete() from another version = %v, want %v", err, mirrors.ErrChanged)
	}
	if err := f.store.Delete(ctx, f.olivia, m.ID, m.Version); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Get(ctx, m.ID); !errors.Is(err, mirrors.ErrNotFound) {
		t.Errorf("Get() of a deleted mirror = %v, want %v", err, mirrors.ErrNotFound)
	}
	if err := f.store.Delete(ctx, f.olivia, m.ID, mirrors.AnyVersion); !errors.Is(err, mirrors.ErrNotFound) {
		t.Errorf("Delete() of a deleted mirror = %v, want %v", err, mirrors.ErrNotFound)
	}
	var principalCount, grantCount int
	if err := f.pool.QueryRow(ctx, "SELECT (SELECT count(*) FROM principals WHERE id = $1), (SELECT count(*) FROM grants WHERE principal_id = $1)", m.PrincipalID).
		Scan(&principalCount, &grantCount); err != nil || principalCount != 0 || grantCount != 0 {
		t.Errorf("a deleted mirror leaves %d principals and %d grants, %v, want none", principalCount, grantCount, err)
	}
	f.assertHolds(t, "another deleted", []holding{{name: "the kept mirror", principal: kept.PrincipalID, secret: f.token, want: []string{"secrets.read"}}})
	var kinds []string
	rows, err := f.pool.Query(ctx, "SELECT kind FROM events WHERE subject_id = $1 ORDER BY seq", m.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var kind string
		if err := rows.Scan(&kind); err != nil {
			t.Fatal(err)
		}
		kinds = append(kinds, kind)
	}
	if want := []string{"mirror.created", "mirror.deleted"}; !slices.Equal(kinds, want) {
		t.Errorf("the mirror's events = %v, want %v", kinds, want)
	}
}

// TestMirrorStoreClaim claims mirrors as the mirror worker does, and records how their syncs ended.
func TestMirrorStoreClaim(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	if _, found, err := f.store.Claim(ctx, time.Minute); found || err != nil {
		t.Fatalf("Claim() with no mirror = %v, %v", found, err)
	}
	m := f.add(t, "https://git.example.com/acme/website.git", true)
	first, found, err := f.store.Claim(ctx, time.Minute)
	if err != nil || !found || first.ID != m.ID || first.Generation != 1 || first.SyncedGeneration != 0 || first.Attempts != 0 || first.Sync != mirrors.SyncSyncing ||
		first.LeaseUntil.IsZero() {
		t.Fatalf("Claim() = %+v, %v, %v, want the new mirror at generation 1", first, found, err)
	}
	if _, found, err := f.store.Claim(ctx, time.Minute); found || err != nil {
		t.Errorf("Claim() of a mirror another worker holds = %v, %v", found, err)
	}
	// A push during the sync leaves the mirror behind what the sync carried, so it is due again at once.
	if _, err := f.pool.Exec(ctx, "UPDATE mirrors SET wanted_generation = wanted_generation + 1 WHERE id = $1", m.ID); err != nil {
		t.Fatal(err)
	}
	if held, err := f.store.Finish(ctx, first, mirrors.Outcome{Synced: true, Checked: true}); err != nil || !held {
		t.Fatalf("Finish() = %v, %v", held, err)
	}
	if got, err := f.store.Get(ctx, m.ID); err != nil || got.Sync != mirrors.SyncPending || got.SyncedAt.IsZero() || got.CheckedAt.IsZero() {
		t.Errorf("after a sync a push overtook, the mirror is %+v, %v", got, err)
	}
	second, found, err := f.store.Claim(ctx, time.Minute)
	if err != nil || !found || second.Generation != 2 || second.SyncedGeneration != 1 {
		t.Fatalf("Claim() again = %+v, %v, %v, want generation 2 after 1", second, found, err)
	}
	if held, err := f.store.Finish(ctx, first, mirrors.Outcome{Synced: true}); err != nil || held {
		t.Errorf("Finish() under a lease that ended = %v, %v, want it not held", held, err)
	}
}

// TestMirrorStoreFinish records syncs that failed, and those whose mirror changed or went meanwhile.
func TestMirrorStoreFinish(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	m := f.add(t, "https://git.example.com/acme/website.git", true)
	claimed, found, err := f.store.Claim(ctx, time.Minute)
	if err != nil || !found {
		t.Fatalf("Claim() = %v, %v", found, err)
	}
	dueAt := time.Now().Add(-time.Second)
	if held, err := f.store.Finish(ctx, claimed, mirrors.Outcome{Reason: "the remote refused the token", DueAt: dueAt}); err != nil || !held {
		t.Fatalf("Finish() of a failed sync = %v, %v", held, err)
	}
	if got, err := f.store.Get(ctx, m.ID); err != nil || got.Sync != mirrors.SyncFailed || got.SyncReason != "the remote refused the token" {
		t.Errorf("after a failed sync, the mirror is %+v, %v", got, err)
	}
	third, found, err := f.store.Claim(ctx, time.Minute)
	if err != nil || !found || third.Attempts != 1 || third.Generation != 1 {
		t.Fatalf("Claim() of a failed mirror due again = %+v, %v, %v, want its first failure counted", third, found, err)
	}
	// A mirror aimed elsewhere while it syncs drops the sync's claim, and its result with it.
	third.URL = "https://elsewhere.example.com/website.git"
	if _, err := f.store.Change(ctx, f.olivia, mirrors.AnyVersion, third.Mirror, mirrors.GrantRevoked); err != nil {
		t.Fatal(err)
	}
	if held, err := f.store.Finish(ctx, third, mirrors.Outcome{Synced: true, Checked: true}); err != nil || held {
		t.Errorf("Finish() of a mirror aimed elsewhere meanwhile = %v, %v, want it not held", held, err)
	}
	if q := f.queue(t, m.ID); q.synced != 0 || q.due == nil {
		t.Errorf("a mirror aimed elsewhere is queued as %+v, want it due from nothing", q)
	}
	if held, err := f.store.Finish(ctx, mirrors.Claimed{Mirror: mirrors.Mirror{ID: uuid.New()}}, mirrors.Outcome{}); err != nil || held {
		t.Errorf("Finish() of a mirror that is gone = %v, %v", held, err)
	}
}

// TestMirrorStorePause pauses a mirror whose sync found its private remote made public, failing that sync for its
// reason, which a push keeps, due nothing and claimed no more, which tells the organization even after earlier
// failures; a resume makes it due at once, its failures forgotten.
func TestMirrorStorePause(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	m := f.add(t, "https://git.example.com/acme/website.git", true)
	if _, err := f.store.Finish(ctx, f.claim(t, m.ID), mirrors.Outcome{Reason: "the remote timed out", DueAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	const reason = "Someone made the repository public on GitHub."
	failing := f.claim(t, m.ID)
	if failing.Attempts != 1 {
		t.Fatalf("Claim() after a failure = %+v, want its failure counted", failing)
	}
	paused := mirrors.Outcome{Checked: true, Paused: true, Reason: reason, Protection: mirrors.ProtectionBroken, ProtectionReason: "the repository's privacy"}
	if held, err := f.store.Finish(ctx, failing, paused); err != nil || !held {
		t.Fatalf("Finish() of a sync that paused the mirror = %v, %v", held, err)
	}
	got, err := f.store.Get(ctx, m.ID)
	if err != nil || got.State != mirrors.StatePaused || got.Sync != mirrors.SyncFailed || got.SyncReason != reason || got.Protection != mirrors.ProtectionBroken ||
		got.CheckedAt.IsZero() {
		t.Errorf("after a sync that paused it, the mirror is %+v, %v, want it paused, its sync failed for %q", got, err, reason)
	}
	if q := f.queue(t, m.ID); q.due != nil {
		t.Errorf("a paused mirror is due at %v, want nothing", q.due)
	}
	if _, found, err := f.store.Claim(ctx, time.Minute); found || err != nil {
		t.Errorf("Claim() of a paused mirror = %v, %v, want none", found, err)
	}
	if err := f.g.Record(ctx, pushOf(f.website.ID, f.olivia, "", []git.RefUpdate{{Name: "refs/tags/v1", Old: git.ZeroSHA, New: shaA}})); err != nil {
		t.Fatal(err)
	}
	if got, err = f.store.Get(ctx, m.ID); err != nil || got.Sync != mirrors.SyncFailed || got.SyncReason != reason {
		t.Errorf("after a push, the paused mirror is %+v, %v, want its sync still failed for %q", got, err, reason)
	}
	h := f.history(t, m.ID)
	if want := []string{"mirror.failed", "mirror.failed"}; !slices.Equal(h.events, want) || len(h.syncs) != 2 || h.syncs[0].Result != mirrors.ResultFailed ||
		h.syncs[0].Reason != reason {
		t.Errorf("the mirror's history = %+v and events %v, want the pause failed for %q and told as %v", h.syncs, h.events, reason, want)
	}
	got.State = mirrors.StateActive
	if _, err := f.store.Change(ctx, f.olivia, got.Version, got, mirrors.GrantKept); err != nil {
		t.Fatal(err)
	}
	resumed, found, err := f.store.Claim(ctx, time.Minute)
	if err != nil || !found || resumed.ID != m.ID || resumed.Trigger != mirrors.TriggerChange || resumed.Attempts != 0 {
		t.Errorf("Claim() after a resume = %+v, %v, %v, want the mirror due for the change, no failure counted", resumed, found, err)
	}
}

// TestMirrorStorePlan leaves a mirror waiting on its plan, and syncs it once the plan is confirmed.
func TestMirrorStorePlan(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	m := f.add(t, "https://git.example.com/acme/website.git", true)
	if plan, err := f.store.Plan(ctx, m.ID); err != nil || plan.ID != "" || len(plan.Commands) != 0 {
		t.Errorf("Plan() of a new mirror = %+v, %v, want none", plan, err)
	}
	claimed, found, err := f.store.Claim(ctx, time.Minute)
	if err != nil || !found {
		t.Fatalf("Claim() = %v, %v", found, err)
	}
	commands := []mirrors.Command{{Ref: "refs/heads/main", Old: strings.Repeat("b", 40), New: strings.Repeat("a", 40)},
		{Ref: "refs/heads/next", Old: git.ZeroSHA, New: strings.Repeat("c", 40)}}
	waits := mirrors.Outcome{Checked: true, Waiting: true, Plan: commands, Reason: "the remote holds history"}
	if held, err := f.store.Finish(ctx, claimed, waits); err != nil || !held {
		t.Fatalf("Finish() of a sync that waits = %v, %v", held, err)
	}
	got, err := f.store.Get(ctx, m.ID)
	if err != nil || got.State != mirrors.StateWaiting || got.Sync != mirrors.SyncPending || got.SyncReason != "the remote holds history" || got.CheckedAt.IsZero() {
		t.Errorf("after a sync that waits, the mirror is %+v, %v", got, err)
	}
	if _, found, err := f.store.Claim(ctx, time.Minute); found || err != nil {
		t.Errorf("Claim() of a waiting mirror = %v, %v, want none", found, err)
	}
	plan, err := f.store.Plan(ctx, m.ID)
	if err != nil || plan.ID != mirrors.PlanID(commands) || !slices.Equal(plan.Commands, commands) || plan.CheckedAt.IsZero() {
		t.Fatalf("Plan() = %+v, %v, want %v", plan, err, commands)
	}
	if _, err := f.store.Sync(ctx, f.olivia, m.ID, "another"); !errors.Is(err, mirrors.ErrPlanChanged) {
		t.Errorf("Sync() confirming another plan = %v, want ErrPlanChanged", err)
	}
	synced, err := f.store.Sync(ctx, f.olivia, m.ID, plan.ID)
	if err != nil || synced.State != mirrors.StateActive || synced.Sync != mirrors.SyncPending || synced.SyncReason != "" || synced.UpdatedBy != f.olivia {
		t.Fatalf("Sync() confirming the plan = %+v, %v", synced, err)
	}
	if plan, err := f.store.Plan(ctx, m.ID); err != nil || plan.ID != "" {
		t.Errorf("Plan() of a mirror whose plan is confirmed = %+v, %v, want none", plan, err)
	}
	assertConfirmed(t, f, plan.ID)
}

// assertConfirmed fails t unless the fixture's due mirror is claimed with planID confirmed, a failure included: only
// the sync that carries the plan out ends its confirmation.
func assertConfirmed(t *testing.T, f *mirrorFixture, planID string) {
	t.Helper()
	ctx := context.Background()
	confirmed, found, err := f.store.Claim(ctx, time.Minute)
	if err != nil || !found || confirmed.ConfirmedPlanID != planID {
		t.Fatalf("Claim() after the confirmation = %+v, %v, %v, want it to carry the plan's ID", confirmed, found, err)
	}
	if _, err := f.store.Finish(ctx, confirmed, mirrors.Outcome{Reason: "the remote timed out", DueAt: time.Now().Add(-time.Second)}); err != nil {
		t.Fatal(err)
	}
	if again, found, err := f.store.Claim(ctx, time.Minute); err != nil || !found || again.ConfirmedPlanID != planID {
		t.Errorf("Claim() after a failure = %+v, %v, %v, want the confirmation kept", again, found, err)
	}
}

// TestMirrorStoreSync makes mirrors due as a person asks, and forgets the plan of a mirror aimed elsewhere.
func TestMirrorStoreSync(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	m := f.add(t, "https://git.example.com/acme/website.git", true)
	claimed, _, err := f.store.Claim(ctx, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Finish(ctx, claimed, mirrors.Outcome{Reason: "the remote refused the token"}); err != nil {
		t.Fatal(err)
	}
	if q := f.queue(t, m.ID); q.due != nil {
		t.Fatalf("a failed mirror with no retry is due at %v", q.due)
	}
	if synced, err := f.store.Sync(ctx, f.olivia, m.ID, ""); err != nil || synced.Sync != mirrors.SyncPending || synced.SyncReason != "" {
		t.Errorf("Sync() of a failed mirror = %+v, %v", synced, err)
	}
	if q := f.queue(t, m.ID); q.due == nil {
		t.Error("after Sync(), the mirror is due nothing")
	}
	again, _, err := f.store.Claim(ctx, time.Minute)
	if err != nil || again.Attempts != 0 {
		t.Fatalf("Claim() after Sync() = %+v, %v, want its failures forgotten", again, err)
	}
	commands := []mirrors.Command{{Ref: "refs/heads/main", Old: strings.Repeat("b", 40), New: strings.Repeat("a", 40)}}
	if _, err := f.store.Finish(ctx, again, mirrors.Outcome{Checked: true, Waiting: true, Plan: commands}); err != nil {
		t.Fatal(err)
	}
	waiting, err := f.store.Get(ctx, m.ID)
	if err != nil {
		t.Fatal(err)
	}
	waiting.URL = "https://elsewhere.example.com/website.git"
	aimed, err := f.store.Change(ctx, f.olivia, mirrors.AnyVersion, waiting, mirrors.GrantMade)
	if err != nil || aimed.State != mirrors.StateActive {
		t.Fatalf("Change() of a waiting mirror's remote = %+v, %v, want it active", aimed, err)
	}
	if plan, err := f.store.Plan(ctx, m.ID); err != nil || plan.ID != "" {
		t.Errorf("Plan() of a mirror aimed elsewhere = %+v, %v, want none", plan, err)
	}
	aimed.State = mirrors.StatePaused
	if _, err := f.store.Change(ctx, f.olivia, mirrors.AnyVersion, aimed, mirrors.GrantKept); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Sync(ctx, f.olivia, m.ID, ""); !errors.Is(err, mirrors.ErrPaused) {
		t.Errorf("Sync() of a paused mirror = %v, want ErrPaused", err)
	}
	if _, err := f.store.Sync(ctx, f.olivia, uuid.New(), ""); !errors.Is(err, mirrors.ErrNotFound) {
		t.Errorf("Sync() of a mirror that is gone = %v, want ErrNotFound", err)
	}
}

// history is what the fixture's database keeps of a mirror's syncs and of what they told the organization.
type history struct {
	syncs  []mirrors.PastSync
	events []string
	// trigger is what made the mirror due, and remoteRefs what it knows its remote to hold.
	trigger    string
	remoteRefs map[string]string
}

func (f *mirrorFixture) history(t *testing.T, id uuid.UUID) history {
	t.Helper()
	ctx := context.Background()
	var h history
	var err error
	if h.syncs, err = f.store.Syncs(ctx, id, mirrors.SyncCursor{}, 10); err != nil {
		t.Fatal(err)
	}
	rows, err := f.pool.Query(ctx, "SELECT kind FROM events WHERE subject_id = $1 AND kind IN ('mirror.synced', 'mirror.drifted', 'mirror.failed') ORDER BY seq", id)
	if err != nil {
		t.Fatal(err)
	}
	if h.events, err = pgx.CollectRows(rows, pgx.RowTo[string]); err != nil {
		t.Fatal(err)
	}
	if err := f.pool.QueryRow(ctx, "SELECT due_trigger, remote_refs FROM mirrors WHERE id = $1", id).Scan(&h.trigger, &h.remoteRefs); err != nil {
		t.Fatal(err)
	}
	return h
}

// claim claims the mirror for a sync, making it the one due longest first.
func (f *mirrorFixture) claim(t *testing.T, id uuid.UUID) mirrors.Claimed {
	t.Helper()
	ctx := context.Background()
	if _, err := f.pool.Exec(ctx, "UPDATE mirrors SET due_at = now() - interval '1 hour' WHERE id = $1 AND state = 'active'", id); err != nil {
		t.Fatal(err)
	}
	claimed, found, err := f.store.Claim(ctx, time.Minute)
	if err != nil || !found || claimed.ID != id {
		t.Fatalf("Claim() = %s, %v, %v, want mirror %s", claimed.ID, found, err, id)
	}
	return claimed
}

// TestMirrorStoreHistory records syncs as the reconciler leaves them: what they pushed and found, in the mirror's
// history and the organization's events, and when the mirror is due its next check.
func TestMirrorStoreHistory(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	m := f.add(t, "https://git.example.com/acme/website.git", true)
	main, foreign, zero := strings.Repeat("a", 40), strings.Repeat("f", 40), git.ZeroSHA
	left := map[string]string{"refs/heads/main": main}
	first, _, err := f.store.Claim(ctx, time.Minute)
	if err != nil || first.Trigger != mirrors.TriggerChange || first.RemoteRefs != nil {
		t.Fatalf("Claim() of a new mirror = %+v, %v, want it due for its creation, knowing nothing of its remote", first, err)
	}
	nextCheck, startedAt := time.Now().Add(15*time.Minute), time.Now().Add(-time.Second)
	created := []mirrors.Command{{Ref: "refs/heads/main", Old: zero, New: main}}
	if _, err := f.store.Finish(ctx, first, mirrors.Outcome{Synced: true, Checked: true, Pushed: created, RemoteRefs: left, DueAt: nextCheck, StartedAt: startedAt}); err != nil {
		t.Fatal(err)
	}
	if q := f.queue(t, m.ID); q.due == nil || q.due.Sub(nextCheck).Abs() > time.Second {
		t.Errorf("a mirror in sync is queued as %+v, want it due its next check at %s", q, nextCheck)
	}
	// A check that finds the remote as it was left is no history, and no news of the remote keeps what is known.
	check := f.claim(t, m.ID)
	if check.Trigger != mirrors.TriggerReconcile || !maps.Equal(check.RemoteRefs, left) {
		t.Errorf("Claim() for a check = %+v, want the reconciler's, knowing what the first sync left", check)
	}
	if _, err := f.store.Finish(ctx, check, mirrors.Outcome{Synced: true, Checked: true, DueAt: nextCheck, StartedAt: startedAt}); err != nil {
		t.Fatal(err)
	}
	// A repair, then a failure and its retry, which is one event.
	drift := []mirrors.Drift{{Ref: "refs/heads/main", Expected: main, Found: foreign}, {Ref: "refs/heads/stray", Expected: zero, Found: foreign}}
	repair := []mirrors.Command{{Ref: "refs/heads/main", Old: foreign, New: main}, {Ref: "refs/heads/stray", Old: foreign, New: zero}}
	if _, err := f.store.Finish(ctx, f.claim(t, m.ID), mirrors.Outcome{Synced: true, Checked: true, Pushed: repair, Drift: drift, DueAt: nextCheck, StartedAt: startedAt}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if _, err := f.store.Finish(ctx, f.claim(t, m.ID), mirrors.Outcome{Reason: "The remote refused the mirror's credential.", DueAt: nextCheck, StartedAt: startedAt}); err != nil {
			t.Fatal(err)
		}
	}
	h := f.history(t, m.ID)
	if want := []string{"mirror.synced", "mirror.synced", "mirror.drifted", "mirror.failed"}; !slices.Equal(h.events, want) {
		t.Errorf("the syncs' events = %v, want %v", h.events, want)
	}
	if len(h.syncs) != 4 || h.syncs[0].Result != mirrors.ResultFailed || h.syncs[0].Reason != "The remote refused the mirror's credential." ||
		h.syncs[3].Trigger != mirrors.TriggerChange || h.syncs[3].CreatedCount != 1 || h.syncs[3].Result != mirrors.ResultSynced || h.syncs[3].Generation != 1 {
		t.Fatalf("the mirror's history = %+v, want two failures, the repair and the first sync", h.syncs)
	}
	if got := h.syncs[2]; got.Trigger != mirrors.TriggerReconcile || got.MovedCount != 1 || got.DeletedCount != 1 || !slices.Equal(got.Drift, drift) ||
		got.StartedAt.Sub(startedAt).Abs() > time.Second || got.FinishedAt.Before(got.StartedAt) {
		t.Errorf("the repair in the mirror's history = %+v", got)
	}
	if h.trigger != "reconcile" || !maps.Equal(h.remoteRefs, left) {
		t.Errorf("the mirror is due for %q and knows its remote to hold %v", h.trigger, h.remoteRefs)
	}
}

// TestMirrorStoreDriftPause leaves a mirror that pauses on drift waiting with the repair as its plan, drops the
// history it keeps no longer, and keeps what its last sync left on the remote, so that neither a pause and a resume nor a new credential, which make it active without confirming the
// plan, hides the drift from its next sync; confirming the plan makes it due as a person's request.
func TestMirrorStoreDriftPause(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	m := f.add(t, "https://git.example.com/acme/website.git", true)
	main, foreign := strings.Repeat("a", 40), strings.Repeat("f", 40)
	left := map[string]string{"refs/heads/main": main}
	old := time.Now().Add(-mirrors.HistoryTTL - time.Hour)
	if _, err := f.pool.Exec(ctx, `INSERT INTO mirror_syncs (org_id, mirror_id, trigger, generation, started_at, finished_at, result)
		VALUES ($1, $2, 'push', 1, $3, $3, 'synced')`, m.OrgID, m.ID, old); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Finish(ctx, f.claim(t, m.ID), mirrors.Outcome{Synced: true, Checked: true, RemoteRefs: left, StartedAt: time.Now()}); err != nil {
		t.Fatal(err)
	}
	repair := []mirrors.Command{{Ref: "refs/heads/main", Old: foreign, New: main}}
	waits := mirrors.Outcome{Checked: true, Waiting: true, Plan: repair, Reason: "someone else wrote to the remote",
		Drift: []mirrors.Drift{{Ref: "refs/heads/main", Expected: main, Found: foreign}}, StartedAt: time.Now()}
	if _, err := f.store.Finish(ctx, f.claim(t, m.ID), waits); err != nil {
		t.Fatal(err)
	}
	h := f.history(t, m.ID)
	if len(h.syncs) != 1 || h.syncs[0].Result != mirrors.ResultWaiting || len(h.syncs[0].Drift) != 1 || !slices.Equal(h.events, []string{"mirror.drifted"}) ||
		!maps.Equal(h.remoteRefs, left) {
		t.Errorf("after a sync that pauses on drift, the mirror keeps %+v, want that sync alone, its event and what the last sync left", h)
	}
	waiting, err := f.store.Get(ctx, m.ID)
	if err != nil || waiting.State != mirrors.StateWaiting {
		t.Fatalf("a mirror paused on drift is %+v, %v, want it waiting", waiting, err)
	}
	for name, change := range unconfirmedActivations(f, waiting) {
		active := change(t)
		claimed := f.claim(t, m.ID)
		if active.State != mirrors.StateActive || claimed.ConfirmedPlanID != "" || !maps.Equal(claimed.RemoteRefs, left) {
			t.Errorf("%s, the mirror is %s and its claim %+v, want it active, no plan confirmed and what the last sync left", name, active.State, claimed)
		}
		if _, err := f.store.Finish(ctx, claimed, waits); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := f.store.Sync(ctx, f.olivia, m.ID, mirrors.PlanID(repair)); err != nil {
		t.Fatalf("Sync() confirming the repair = %v", err)
	}
	confirmed, ok, err := f.store.Claim(ctx, time.Minute)
	if err != nil || !ok || confirmed.Trigger != mirrors.TriggerRequest || confirmed.ConfirmedPlanID != mirrors.PlanID(repair) || !maps.Equal(confirmed.RemoteRefs, left) {
		t.Errorf("Claim() after the confirmation = %+v, %v, %v, want a person's request with the plan confirmed", confirmed, ok, err)
	}
}

// unconfirmedActivations is the changes that make waiting, a mirror waiting for its plan, active without confirming
// it: a pause and a resume, and a change of what it signs in with. Each returns the mirror it leaves.
func unconfirmedActivations(f *mirrorFixture, waiting mirrors.Mirror) map[string]func(*testing.T) mirrors.Mirror {
	change := func(t *testing.T, grant mirrors.Grant, set func(*mirrors.Mirror)) mirrors.Mirror {
		t.Helper()
		m, err := f.store.Get(context.Background(), waiting.ID)
		if err != nil {
			t.Fatal(err)
		}
		set(&m)
		got, err := f.store.Change(context.Background(), f.olivia, m.Version, m, grant)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	return map[string]func(*testing.T) mirrors.Mirror{
		"paused and resumed": func(t *testing.T) mirrors.Mirror {
			change(t, mirrors.GrantKept, func(m *mirrors.Mirror) { m.State = mirrors.StatePaused })
			return change(t, mirrors.GrantKept, func(m *mirrors.Mirror) { m.State = mirrors.StateActive })
		},
		"signing in as someone else": func(t *testing.T) mirrors.Mirror {
			return change(t, mirrors.GrantRevoked, func(m *mirrors.Mirror) { m.Username = "deploy" })
		},
	}
}

// TestMirrorStoreStandings counts the mirrors by where they stand, and how long the one furthest behind has been.
func TestMirrorStoreStandings(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	inSync, failed := f.add(t, "https://git.example.com/acme/in-sync.git", true), f.add(t, "https://git.example.com/acme/failed.git", true)
	paused := f.add(t, "https://git.example.com/acme/paused.git", true)
	f.add(t, "https://git.example.com/acme/new.git", true)
	paused.State = mirrors.StatePaused
	if _, err := f.store.Change(ctx, f.olivia, mirrors.AnyVersion, paused, mirrors.GrantKept); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Finish(ctx, f.claim(t, inSync.ID), mirrors.Outcome{Synced: true, Checked: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Finish(ctx, f.claim(t, failed.ID), mirrors.Outcome{Reason: "the remote refused the token"}); err != nil {
		t.Fatal(err)
	}
	// The paused mirror has been behind for a day, which is nobody's lag; the failed one for an hour.
	if _, err := f.pool.Exec(ctx, `UPDATE mirrors SET behind_since = now() - CASE WHEN id = $1 THEN interval '1 day' ELSE interval '1 hour' END
		WHERE id IN ($1, $2)`, paused.ID, failed.ID); err != nil {
		t.Fatal(err)
	}
	got, err := f.store.Standings(ctx)
	want := map[mirrors.Standing]int64{mirrors.StandingInSync: 1, mirrors.StandingFailed: 1, mirrors.StandingPaused: 1, mirrors.StandingPending: 1}
	if err != nil || !maps.Equal(got.MirrorCounts, want) || got.Lag < time.Hour || got.Lag > time.Hour+time.Minute {
		t.Errorf("Standings() = %+v, %v, want %v and an hour's lag", got, err, want)
	}
	// A push leaves the mirror in sync behind from then on, and the sync that carries it leaves it behind no longer.
	var behind bool
	if err := f.pool.QueryRow(ctx, "SELECT behind_since IS NOT NULL FROM mirrors WHERE id = $1", inSync.ID).Scan(&behind); err != nil || behind {
		t.Fatalf("a mirror in sync is behind: %v, %v", behind, err)
	}
	if _, err := f.pool.Exec(ctx, `UPDATE mirrors SET wanted_generation = wanted_generation + 1, behind_since = coalesce(behind_since, now()) WHERE id = $1`, inSync.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.store.Finish(ctx, f.claim(t, inSync.ID), mirrors.Outcome{Synced: true, Checked: true}); err != nil {
		t.Fatal(err)
	}
	if err := f.pool.QueryRow(ctx, "SELECT behind_since IS NOT NULL FROM mirrors WHERE id = $1", inSync.ID).Scan(&behind); err != nil || behind {
		t.Errorf("a mirror whose sync carried the push is behind: %v, %v", behind, err)
	}
}

// TestMirrorStoreProtection claims a mirror with its repository's slugs, and keeps what a sync found of its remote's
// protection until another sync inspects it again.
func TestMirrorStoreProtection(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	m := f.add(t, "https://git.example.com/acme/website.git", true)
	f.add(t, "https://git.example.com/acme/other.git", true)
	claimed := f.claim(t, m.ID)
	if claimed.OrgSlug != f.acme.Slug || claimed.RepoSlug != f.website.Slug || claimed.Protection != mirrors.ProtectionUnverified {
		t.Fatalf("Claim() = %+v, want %s/%s, unverified", claimed, f.acme.Slug, f.website.Slug)
	}
	const reason = "On GitHub, someone removed or loosened the ruleset on tags."
	for i, step := range []struct {
		name           string
		outcome        mirrors.Outcome
		wantProtection mirrors.Protection
		wantReason     string
	}{
		{name: "an inspection that finds it whole", outcome: mirrors.Outcome{Synced: true, Checked: true, Protection: mirrors.ProtectionEnforced},
			wantProtection: mirrors.ProtectionEnforced},
		{name: "one that finds it loosened", outcome: mirrors.Outcome{Synced: true, Checked: true, Protection: mirrors.ProtectionBroken, ProtectionReason: reason},
			wantProtection: mirrors.ProtectionBroken, wantReason: reason},
		{name: "a sync that didn't inspect it", outcome: mirrors.Outcome{Synced: true, Checked: true}, wantProtection: mirrors.ProtectionBroken,
			wantReason: reason},
		{name: "a failed sync", outcome: mirrors.Outcome{Reason: "the remote timed out", DueAt: time.Now()}, wantProtection: mirrors.ProtectionBroken,
			wantReason: reason},
		{name: "the inspection after its repair", outcome: mirrors.Outcome{Synced: true, Checked: true, Protection: mirrors.ProtectionEnforced},
			wantProtection: mirrors.ProtectionEnforced},
	} {
		if i > 0 {
			claimed = f.claim(t, m.ID)
		}
		if held, err := f.store.Finish(ctx, claimed, step.outcome); err != nil || !held {
			t.Fatalf("Finish() of %s = %v, %v", step.name, held, err)
		}
		got, err := f.store.Get(ctx, m.ID)
		if err != nil || got.Protection != step.wantProtection || got.ProtectionReason != step.wantReason {
			t.Errorf("after %s, the protection is %q (%q), %v, want %q (%q)", step.name, got.Protection, got.ProtectionReason, err, step.wantProtection, step.wantReason)
		}
		counts, err := f.store.Standings(ctx)
		want := map[mirrors.Protection]int64{mirrors.ProtectionUnverified: 1, step.wantProtection: 1}
		if err != nil || !maps.Equal(counts.ProtectionCounts, want) {
			t.Errorf("after %s, Standings() counts protections %v, %v, want %v", step.name, counts.ProtectionCounts, err, want)
		}
	}
}

// TestMirrorStorePolicy checks that the store reads what the installation allows of mirrors from its settings, holds
// a repository to the limit it is given, and claims no mirror while the installation forbids them.
func TestMirrorStorePolicy(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	if got, err := f.store.Policy(ctx); err != nil || got.Forbidden || len(got.Hosts) != 0 || got.Limit() != mirrors.MaxPerRepository {
		t.Fatalf("Policy() of a new installation = %+v, %v, want every host and %d mirrors", got, err, mirrors.MaxPerRepository)
	}
	m := f.add(t, "https://git.example.com/acme/website.git", true)
	exec(ctx, t, f.pool, "UPDATE installation_settings SET mirrors = 'forbidden', mirror_hosts = '{git.example.com}', mirrors_per_repository = 1")
	got, err := f.store.Policy(ctx)
	if err != nil || !got.Forbidden || !slices.Equal(got.Hosts, []string{"git.example.com"}) || got.Limit() != 1 {
		t.Errorf("Policy() = %+v, %v, want mirrors forbidden, one host and one mirror", got, err)
	}
	if _, err := f.store.Create(ctx, f.olivia, f.mirror("https://git.example.com/acme/second.git"), false, got.Limit()); !errors.Is(err, mirrors.ErrTooMany) {
		t.Errorf("Create() past the policy's limit = %v, want %v", err, mirrors.ErrTooMany)
	}
	if _, found, err := f.store.Claim(ctx, time.Minute); found || err != nil {
		t.Errorf("Claim() while mirrors are forbidden = %v, %v, want none", found, err)
	}
	exec(ctx, t, f.pool, "UPDATE installation_settings SET mirrors = 'allowed'")
	if c, found, err := f.store.Claim(ctx, time.Minute); !found || err != nil || c.ID != m.ID {
		t.Errorf("Claim() once mirrors are allowed again = %+v, %v, %v, want the mirror", c, found, err)
	}
}

// TestMirrorStorePublic holds a mirror on a public remote back while its repository's newest publication check isn't
// clean, since it publishes the repository: unchecked, scanned with a finding open, and checked again after its sync.
func TestMirrorStorePublic(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	checks := NewPublicationStore(f.pool)
	public := f.mirror("https://git.example.com/acme/public.git")
	public.Visibility = mirrors.VisibilityPublic
	m, err := f.store.Create(ctx, f.olivia, public, true, mirrors.MaxPerRepository)
	if err != nil || m.PublicationCleared {
		t.Fatalf("Create() of a public mirror = %+v, %v, want it waiting for a check", m, err)
	}
	f.assertWaits(t, m.ID, "unchecked")
	check, _, err := checks.Create(ctx, f.olivia, publication.Check{ID: uuid.Must(uuid.NewV7()), OrgID: f.acme.ID, RepoID: f.website.ID,
		Sources: []publication.Source{publication.SourceGit}})
	if err != nil {
		t.Fatal(err)
	}
	claimed, found, err := checks.Claim(ctx, time.Minute)
	if err != nil || !found {
		t.Fatalf("Claim() of the check = %v, %v", found, err)
	}
	finding := publication.Finding{ID: uuid.Must(uuid.NewV7()), CheckID: check.ID, Kind: publication.KindPattern, Rule: "private-key",
		Object: publication.ObjectFile, ObjectSHA: "b1", CommitSHA: "c1", Path: "id_rsa", Line: 1, OccurrenceCount: 1}
	if _, err := checks.Finish(ctx, claimed, publication.Result{State: publication.StateDone, ReaderVersion: publication.ReaderVersion,
		Findings: []publication.Finding{finding}}); err != nil {
		t.Fatal(err)
	}
	f.assertWaits(t, m.ID, "with a finding open")
	if _, err := checks.Decide(ctx, f.olivia, finding.ID, publication.AnyVersion, publication.DecisionFixed); err != nil {
		t.Fatal(err)
	}
	if got, err := f.store.Get(ctx, m.ID); err != nil || !got.PublicationCleared {
		t.Fatalf("with its check clean, the mirror is %+v, %v, want it cleared", got, err)
	}
	if standings, err := f.store.Standings(ctx); err != nil || standings.MirrorCounts[mirrors.StandingPending] != 1 {
		t.Errorf("Standings() with its check clean = %+v, %v, want it pending", standings, err)
	}
	syncing := f.claim(t, m.ID)
	if !syncing.PublicationCleared {
		t.Errorf("Claim() with its check clean = %+v, want it cleared", syncing.Mirror)
	}
	if _, err := f.store.Finish(ctx, syncing, mirrors.Outcome{Synced: true, Checked: true}); err != nil {
		t.Fatal(err)
	}
	if _, _, err := checks.Create(ctx, f.max, publication.Check{ID: uuid.Must(uuid.NewV7()), OrgID: f.acme.ID, RepoID: f.website.ID,
		Sources: []publication.Source{publication.SourceGit}}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.pool.Exec(ctx, "UPDATE mirrors SET due_at = now() WHERE id = $1", m.ID); err != nil {
		t.Fatal(err)
	}
	f.assertWaits(t, m.ID, "checked again")
	if err := f.store.MarkDeleting(ctx, f.olivia, m.ID, mirrors.AnyVersion); err != nil {
		t.Fatal(err)
	}
	if deleting := f.claim(t, m.ID); deleting.State != mirrors.StateDeleting {
		t.Errorf("Claim() of the mirror being deleted = %+v, want it claimed though its check isn't clean: letting its remote go publishes nothing",
			deleting.Mirror)
	}
}

// assertWaits fails t unless the mirror with id waits for its repository's publication check, as the API, the mirror
// worker and the metrics see it, when its check is as described.
func (f *mirrorFixture) assertWaits(t *testing.T, id uuid.UUID, described string) {
	t.Helper()
	ctx := context.Background()
	if got, err := f.store.Get(ctx, id); err != nil || got.PublicationCleared {
		t.Errorf("%s, the mirror is %+v, %v, want it waiting", described, got, err)
	}
	if claimed, found, err := f.store.Claim(ctx, time.Minute); err != nil || found {
		t.Errorf("%s, Claim() = %+v, %v, %v, want nothing claimed", described, claimed, found, err)
	}
	if standings, err := f.store.Standings(ctx); err != nil || !maps.Equal(standings.MirrorCounts, map[mirrors.Standing]int64{mirrors.StandingChecking: 1}) {
		t.Errorf("%s, Standings() = %+v, %v, want it checking", described, standings, err)
	}
}

// TestMirrorStoreTransact writes a public mirror and starts its repository's publication check in one transaction:
// both stay when it commits, and neither when it fails after both.
func TestMirrorStoreTransact(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		fnErr     error
		wantCount int
	}{
		{name: "a transaction that commits keeps the mirror and its check", wantCount: 1},
		{name: "a transaction that fails keeps neither", fnErr: errors.New("the check's event wasn't recorded")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newMirrorFixture(t)
			ctx := context.Background()
			public := f.mirror("https://git.example.com/acme/public.git")
			public.Visibility = mirrors.VisibilityPublic
			err := f.store.Transact(ctx, f.olivia, func(ctx context.Context) error {
				if _, err := f.store.Create(ctx, f.olivia, public, true, mirrors.MaxPerRepository); err != nil {
					return err
				}
				if _, _, err := NewPublicationStore(f.pool).Create(ctx, f.olivia, f.websiteCheck()); err != nil {
					return err
				}
				return tt.fnErr
			})
			if !errors.Is(err, tt.fnErr) {
				t.Fatalf("Transact() = %v, want %v", err, tt.fnErr)
			}
			if mirrorCount, checkCount := f.count(t, "mirrors", public.ID), f.count(t, "publication_checks", f.website.ID); mirrorCount != tt.wantCount ||
				checkCount != tt.wantCount {
				t.Errorf("after Transact(), %d mirrors and %d checks, want %d of each", mirrorCount, checkCount, tt.wantCount)
			}
		})
	}
}

// websiteCheck is a check of website's Git history, to start.
func (f *mirrorFixture) websiteCheck() publication.Check {
	return publication.Check{ID: uuid.Must(uuid.NewV7()), OrgID: f.acme.ID, RepoID: f.website.ID, Sources: []publication.Source{publication.SourceGit}}
}

// count counts the rows of table whose id, or for publication_checks whose repo_id, is id.
func (f *mirrorFixture) count(t *testing.T, table string, id uuid.UUID) int {
	t.Helper()
	column := "id"
	if table == "publication_checks" {
		column = "repo_id"
	}
	var n int
	if err := f.pool.QueryRow(context.Background(), fmt.Sprintf("SELECT count(*) FROM %s WHERE %s = $1", table, column), id).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

// TestMirrorStoreStartPublicationChecks starts a check of each repository whose public mirror waits for one that
// nothing started, as one a server from before the checks added does, and of no other.
func TestMirrorStoreStartPublicationChecks(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name       string
		visibility mirrors.Visibility
		// before runs before the mirror is added, with is the work its transaction runs after adding it, and finished
		// finishes the check that work started.
		before    func(t *testing.T, f *mirrorFixture)
		with      func(ctx context.Context, f *mirrorFixture, id uuid.UUID) error
		finished  bool
		wantCount int64
	}{
		{name: "a repository never checked gets one", visibility: mirrors.VisibilityPublic, wantCount: 1},
		{name: "a repository checked before the mirror was added gets one", visibility: mirrors.VisibilityPublic, wantCount: 1,
			before: func(t *testing.T, f *mirrorFixture) { f.finishCheck(t) }},
		{name: "a mirror added with its check gets none", visibility: mirrors.VisibilityPublic, finished: true,
			with: func(ctx context.Context, f *mirrorFixture, _ uuid.UUID) error {
				_, _, err := NewPublicationStore(f.pool).Create(ctx, f.olivia, f.websiteCheck())
				return err
			}},
		{name: "a private mirror gets none", visibility: mirrors.VisibilityPrivate},
		{name: "a mirror being deleted gets none", visibility: mirrors.VisibilityPublic,
			with: func(ctx context.Context, f *mirrorFixture, id uuid.UUID) error {
				return f.store.MarkDeleting(ctx, f.olivia, id, mirrors.AnyVersion)
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newMirrorFixture(t)
			ctx := context.Background()
			if tt.before != nil {
				tt.before(t, f)
			}
			f.addWith(t, tt.visibility, tt.with)
			if tt.finished {
				f.finishCheck(t)
			}
			if got, err := f.store.StartPublicationChecks(ctx); err != nil || got != tt.wantCount {
				t.Fatalf("StartPublicationChecks() = %d, %v, want %d", got, err, tt.wantCount)
			}
			if again, err := f.store.StartPublicationChecks(ctx); err != nil || again != 0 {
				t.Errorf("StartPublicationChecks() again = %d, %v, want none: the check it started is unfinished", again, err)
			}
			if tt.wantCount > 0 {
				f.wantEverySource(t)
			}
		})
	}
}

// wantEverySource fails t unless website's newest check reads every source a check of a repository reads, as one that
// someone starts does: a check of its history alone would clear a public mirror of what it never read.
func (f *mirrorFixture) wantEverySource(t *testing.T) {
	t.Helper()
	newest, err := NewPublicationStore(f.pool).List(context.Background(), f.acme.ID, f.website.ID, publication.Cursor{}, 1)
	if err != nil || len(newest) != 1 || !slices.Equal(newest[0].Sources, publication.RepositorySources) {
		t.Errorf("the check started = %+v, %v; want one that reads %v", newest, err, publication.RepositorySources)
	}
}

// TestMirrorStoreStartPublicationChecksWaitsForAStart has the sweep wait for a check someone starts meanwhile, which
// holds the repository between its read of the unfinished check and its insert: started first, the sweep's check made
// that insert fail on the repository's one unfinished check.
func TestMirrorStoreStartPublicationChecksWaitsForAStart(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	f.addWith(t, mirrors.VisibilityPublic, nil)
	holder, err := f.pool.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = holder.Rollback(ctx) }) // committed already, unless the test failed first
	q := queries.New(holder)
	if _, err := q.LockCheckedRepository(ctx, f.website.ID, f.acme.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := q.UnfinishedPublicationCheck(ctx, f.acme.ID, &f.website.ID); !errors.Is(err, pgx.ErrNoRows) {
		t.Fatalf("UnfinishedPublicationCheck() = %v, want none yet", err)
	}
	type swept struct {
		count int64
		err   error
	}
	done := make(chan swept, 1)
	go func() {
		n, err := f.store.StartPublicationChecks(ctx)
		done <- swept{n, err}
	}()
	waitForLock(t, f.pool, "transactionid", "tuple")
	c := f.websiteCheck()
	if _, err := q.InsertPublicationCheck(ctx, queries.InsertPublicationCheckParams{ID: c.ID, OrgID: c.OrgID, RepoID: &c.RepoID,
		Sources: []string{string(publication.SourceGit)}, ActorID: f.olivia}); err != nil {
		t.Fatalf("inserting the check the sweep waits for: %v", err)
	}
	if err := holder.Commit(ctx); err != nil {
		t.Fatal(err)
	}
	if got := <-done; got.err != nil || got.count != 0 {
		t.Fatalf("StartPublicationChecks() = %d, %v, want none: the repository's check started while it waited", got.count, got.err)
	}
	if n := f.count(t, "publication_checks", f.website.ID); n != 1 {
		t.Errorf("website has %d checks, want the one started", n)
	}
}

// addWith adds a mirror of website's with visibility and runs with, when given, in the transaction that adds it.
func (f *mirrorFixture) addWith(t *testing.T, visibility mirrors.Visibility, with func(ctx context.Context, f *mirrorFixture, id uuid.UUID) error) {
	t.Helper()
	m := f.mirror("https://git.example.com/acme/public.git")
	m.Visibility = visibility
	if err := f.store.Transact(context.Background(), f.olivia, func(ctx context.Context) error {
		if _, err := f.store.Create(ctx, f.olivia, m, true, mirrors.MaxPerRepository); err != nil || with == nil {
			return err
		}
		return with(ctx, f, m.ID)
	}); err != nil {
		t.Fatal(err)
	}
}

// finishCheck finishes website's unfinished check, starting one first if it has none, clean.
func (f *mirrorFixture) finishCheck(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	checks := NewPublicationStore(f.pool)
	if _, _, err := checks.Create(ctx, f.olivia, f.websiteCheck()); err != nil {
		t.Fatal(err)
	}
	claimed, found, err := checks.Claim(ctx, time.Minute)
	if err != nil || !found {
		t.Fatalf("Claim() of the check = %v, %v", found, err)
	}
	if _, err := checks.Finish(ctx, claimed, publication.Result{State: publication.StateDone, ReaderVersion: publication.ReaderVersion}); err != nil {
		t.Fatal(err)
	}
}
