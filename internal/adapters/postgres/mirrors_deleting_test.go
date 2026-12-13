package postgres

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/orgs"
)

// deleting is what the mirror worker keeps of a mirror being deleted, which the API doesn't show.
type deleting struct {
	state    string
	attempts int
	due      *time.Time
	leased   bool
}

func (f *mirrorFixture) deleting(t *testing.T, id uuid.UUID) deleting {
	t.Helper()
	var d deleting
	if err := f.pool.QueryRow(context.Background(), "SELECT state, attempts, due_at, lease_until IS NOT NULL FROM mirrors WHERE id = $1", id).
		Scan(&d.state, &d.attempts, &d.due, &d.leased); err != nil {
		t.Fatal(err)
	}
	return d
}

// claimDue makes the mirror the one due longest and claims it, whatever its state.
func (f *mirrorFixture) claimDue(t *testing.T, id uuid.UUID) mirrors.Claimed {
	t.Helper()
	ctx := context.Background()
	exec(ctx, t, f.pool, "UPDATE mirrors SET due_at = now() - interval '1 hour' WHERE id = $1", id)
	claimed, found, err := f.store.Claim(ctx, time.Minute)
	if err != nil || !found || claimed.ID != id {
		t.Fatalf("Claim() = %s, %v, %v, want mirror %s", claimed.ID, found, err, id)
	}
	return claimed
}

// TestMirrorStoreMarkDeleting deletes a GitHub mirror while a sync of it is in flight: it turns deleting at once, and
// the sync's end leaves it due for its removal.
func TestMirrorStoreMarkDeleting(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	site := f.createOnGitHub(ctx, t, f.olivia, onGitHub(f.acme.ID, f.website.ID, "acme/site", 1001))
	inFlight := f.claim(t, site.ID)
	if err := f.store.MarkDeleting(ctx, f.max, site.ID, site.Version-1); !errors.Is(err, mirrors.ErrChanged) {
		t.Fatalf("MarkDeleting() of a version it no longer is = %v, want %v", err, mirrors.ErrChanged)
	}
	current, err := f.store.Get(ctx, site.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := f.store.MarkDeleting(ctx, f.max, site.ID, current.Version); err != nil {
		t.Fatalf("MarkDeleting() = %v", err)
	}
	if got := f.deleting(t, site.ID); got.state != "deleting" || !got.leased || got.due == nil || got.due.After(time.Now()) {
		t.Errorf("after MarkDeleting(), the mirror is %+v, want deleting, due, the sync in flight keeping its lease", got)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE subject_id = $1 AND kind = 'mirror.deleted' AND actor_id = $2", site.ID, f.max); n != 1 {
		t.Errorf("mirror.deleted events by Max = %d, want 1", n)
	}
	if held, err := f.store.Finish(ctx, inFlight, mirrors.Outcome{Synced: true, Checked: true, DueAt: time.Now().Add(time.Hour)}); err != nil || !held {
		t.Fatalf("Finish() of the sync in flight = %v, %v", held, err)
	}
	if got := f.deleting(t, site.ID); got.state != "deleting" || got.leased || got.due == nil || got.due.After(time.Now()) {
		t.Errorf("after the sync in flight, the mirror is %+v, want deleting and due at once", got)
	}
	if standings, err := f.store.Standings(ctx); err != nil || standings.MirrorCounts[mirrors.StandingDeleting] != 1 || len(standings.ProtectionCounts) != 0 {
		t.Errorf("Standings() = %+v, %v, want one deleting, whose protection counts nowhere", standings, err)
	}
}

// TestMirrorStorePauseWhileDeleting deletes a GitHub mirror while a sync that finds its repository made public is in
// flight: the sync's pause leaves it deleting and due for its removal.
func TestMirrorStorePauseWhileDeleting(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	site := f.createOnGitHub(ctx, t, f.olivia, onGitHub(f.acme.ID, f.website.ID, "acme/site", 1001))
	inFlight := f.claim(t, site.ID)
	if err := f.store.MarkDeleting(ctx, f.max, site.ID, mirrors.AnyVersion); err != nil {
		t.Fatalf("MarkDeleting() = %v", err)
	}
	paused := mirrors.Outcome{Checked: true, Paused: true, Reason: "Someone made the repository public on GitHub."}
	if held, err := f.store.Finish(ctx, inFlight, paused); err != nil || !held {
		t.Fatalf("Finish() of the sync in flight = %v, %v", held, err)
	}
	if got := f.deleting(t, site.ID); got.state != "deleting" || got.leased || got.due == nil || got.due.After(time.Now()) {
		t.Errorf("after the sync in flight paused it, the mirror is %+v, want deleting and due at once", got)
	}
}

// TestMirrorStoreRemove has the worker remove a GitHub mirror being deleted: it claims it even while mirrors are
// forbidden, retries a failed removal, and at last records it, taking the mirror, its principal and its installation's
// link.
func TestMirrorStoreRemove(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	site := f.createOnGitHub(ctx, t, f.olivia, onGitHub(f.acme.ID, f.website.ID, "acme/site", 1001))
	if err := f.store.MarkDeleting(ctx, f.max, site.ID, site.Version); err != nil {
		t.Fatalf("MarkDeleting() = %v", err)
	}
	exec(ctx, t, f.pool, "UPDATE installation_settings SET mirrors = 'forbidden'")
	removal := f.claimDue(t, site.ID)
	if removal.State != mirrors.StateDeleting || removal.RepoDeleting {
		t.Errorf("Claim() = %+v, want the mirror deleting, its organization live", removal)
	}
	if held, err := f.store.Finish(ctx, removal, mirrors.Outcome{Reason: "GitHub refused", DueAt: time.Now().Add(time.Minute)}); err != nil || !held {
		t.Fatalf("Finish() of a failed removal = %v, %v", held, err)
	}
	if got := f.deleting(t, site.ID); got.state != "deleting" || got.attempts != 1 || got.due == nil || !got.due.After(time.Now()) {
		t.Errorf("after a failed removal, the mirror is %+v, want deleting, its attempt counted, due a minute on", got)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE subject_id = $1 AND kind = 'mirror.failed'", site.ID); n != 0 {
		t.Errorf("mirror.failed events = %d, want none for a mirror being deleted", n)
	}
	removal = f.claimDue(t, site.ID)
	if held, err := f.store.Finish(ctx, mirrors.Claimed{Mirror: removal.Mirror, LeaseUntil: removal.LeaseUntil.Add(-time.Second)},
		mirrors.Outcome{Removed: true}); err != nil || held {
		t.Errorf("Finish() of a removal under another lease = %v, %v, want it not held", held, err)
	}
	if held, err := f.store.Finish(ctx, removal, mirrors.Outcome{Removed: true}); err != nil || !held {
		t.Fatalf("Finish() of the removal = %v, %v", held, err)
	}
	if _, err := f.store.Get(ctx, site.ID); !errors.Is(err, mirrors.ErrNotFound) {
		t.Errorf("Get() of the removed mirror = %v, want %v", err, mirrors.ErrNotFound)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM principals WHERE id = $1", site.PrincipalID); n != 0 {
		t.Errorf("the removed mirror's principal is still there")
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE subject_id = $1 AND kind = 'mirror.removed' AND (details ->> 'released')::bool", site.ID); n != 1 {
		t.Errorf("mirror.removed events that say it was released = %d, want 1", n)
	}
	if got := f.linked(ctx, t); len(got) != 0 {
		t.Errorf("the removed mirror left installation 7 linked to %+v", got)
	}
}

// TestOrgStoreDeleteMirrors deletes Acme, whose GitHub mirror turns deleting, for the worker to archive its repository,
// and whose other mirror syncs no more: Acme may be purged once the GitHub mirror is gone, or once it waited long
// enough.
func TestOrgStoreDeleteMirrors(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	site := f.createOnGitHub(ctx, t, f.olivia, onGitHub(f.acme.ID, f.website.ID, "acme/site", 1001))
	plain := f.add(t, "https://git.example.com/acme/website.git", true)
	if err := f.s.Delete(ctx, f.olivia, f.acme.ID, orgs.AnyVersion, time.Now()); err != nil {
		t.Fatalf("Delete() = %v", err)
	}
	if got := f.deleting(t, site.ID); got.state != "deleting" || got.due == nil {
		t.Errorf("the GitHub mirror is %+v, want deleting and due", got)
	}
	if got := f.deleting(t, plain.ID); got.state != "active" {
		t.Errorf("the plain mirror is %+v, want it active still, for the purge to take", got)
	}
	exec(ctx, t, f.pool, "UPDATE mirrors SET due_at = now() - interval '1 hour'")
	if due, err := f.s.Purgeable(ctx, time.Now().Add(-orgs.PurgeWait)); err != nil || len(due) != 0 {
		t.Errorf("Purgeable() = %+v, %v, want none: a mirror is being deleted", due, err)
	}
	removal, found, err := f.store.Claim(ctx, time.Minute)
	if err != nil || !found || removal.ID != site.ID || !removal.RepoDeleting {
		t.Fatalf("Claim() = %+v, %v, %v, want the GitHub mirror, its organization being deleted", removal, found, err)
	}
	if c, found, err := f.store.Claim(ctx, time.Minute); found || err != nil {
		t.Errorf("Claim() of a deleted organization's plain mirror = %+v, %v, %v, want none", c, found, err)
	}
	if held, err := f.store.Finish(ctx, removal, mirrors.Outcome{Removed: true}); err != nil || !held {
		t.Fatalf("Finish() of the removal = %v, %v", held, err)
	}
	if due, err := f.s.Purgeable(ctx, time.Now().Add(-orgs.PurgeWait)); err != nil || len(due) != 1 || due[0].ID != f.acme.ID {
		t.Errorf("Purgeable() once the mirror is gone = %+v, %v, want Acme", due, err)
	}
}

// TestMirrorDeletingMigrationRollsBack rolls 00093 back: the mirrors being deleted go, with their principals, and the
// others stay as they are.
func TestMirrorDeletingMigrationRollsBack(t *testing.T) {
	t.Parallel()
	f := newMirrorFixture(t)
	ctx := context.Background()
	site := f.createOnGitHub(ctx, t, f.olivia, onGitHub(f.acme.ID, f.website.ID, "acme/site", 1001))
	plain := f.add(t, "https://git.example.com/acme/website.git", true)
	if err := f.store.MarkDeleting(ctx, f.max, site.ID, site.Version); err != nil {
		t.Fatalf("MarkDeleting() = %v", err)
	}
	full := newSchema(t, f.pool, migrations.FS, migrations.Go...)
	if _, err := full.provider.DownTo(ctx, 92); err != nil {
		t.Fatalf("rolling 00093 back: %v", err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM principals WHERE id = $1", site.PrincipalID); n != 0 {
		t.Errorf("the mirror being deleted kept its principal after rolling back")
	}
	if got := f.deleting(t, plain.ID); got.state != "active" {
		t.Errorf("the other mirror is %+v after rolling back, want it active still", got)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM mirrors"); n != 1 {
		t.Errorf("%d mirrors after rolling back, want the one not being deleted", n)
	}
}
