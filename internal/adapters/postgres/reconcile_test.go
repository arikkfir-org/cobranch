package postgres

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/git"
)

// environmentsFile is deliveryFile as a file that declares environments has it, production compared every hour.
const environmentsFile = `delivery:
  options:
    kubernetes:
      driftInterval: 5m
  roots:
    manifests:
      app:
        path: deploy
        dependsOn: [extra]
      extra:
        path: deploy/extra
  environments:
    production:
      branches: [main]
      kubernetes:
        namespace: shop
        driftInterval: 1h
    previews:
      branches: ["feature/**"]
      kubernetes:
        namespace: shop-${branch.slug}
`

// schedule runs the store's schedule every `every`, which must not fail, and answers how many deliveries it queued and
// the environments it found due to be compared.
func (f *deliveryFixture) schedule(t *testing.T, every time.Duration) (int, []deliverer.Observation) {
	t.Helper()
	n, observations, err := f.d.Schedule(context.Background(), every)
	if err != nil {
		t.Fatalf("Schedule() = %v", err)
	}
	return n, observations
}

// scheduleNothing runs the store's schedule every `every`, which must queue nothing and find nothing to compare, for why.
func (f *deliveryFixture) scheduleNothing(t *testing.T, every time.Duration, why string) {
	t.Helper()
	if n, observations := f.schedule(t, every); n != 0 || len(observations) != 0 {
		t.Errorf("Schedule(%s) = %d, %+v, want nothing: %s", every, n, observations, why)
	}
}

// wantState fails the test unless the environment is in state now, and answers it.
func (f *deliveryFixture) wantState(t *testing.T, id uuid.UUID, state code.State, when string) code.Environment {
	t.Helper()
	e := f.state(t, id)
	if e.State != state {
		t.Fatalf("the environment %s = %+v, want it in %s", when, e, state)
	}
	return e
}

// applyResync claims the queued resync, takes its apply, which must be of revision's kept render, and records that
// it succeeded.
func (f *deliveryFixture) applyResync(t *testing.T, revision string) {
	t.Helper()
	ctx := context.Background()
	d := f.claim(t)
	a, ok, err := f.d.TakeApply(ctx, d.ID, time.Now().Add(time.Hour))
	if err != nil || !ok || a.Kind != code.Resync || !a.Rendered || string(a.Manifests) != "kind: ConfigMap\n" || a.Revision != revision || len(a.Inventory) != 1 {
		t.Fatalf("TakeApply() of the resync = %+v, %t, %v, want %s's render", a, ok, err, revision)
	}
	if err := f.d.Record(ctx, deliverer.Outcome{Apply: a, Inventory: inventory(code.Healthy, "site"), Health: code.Healthy, State: code.DeliverySucceeded}); err != nil {
		t.Fatalf("Record() = %v", err)
	}
}

// state is the environment as its repository reads it now.
func (f *deliveryFixture) state(t *testing.T, id uuid.UUID) code.Environment {
	t.Helper()
	e, err := f.c.Environment(context.Background(), f.website.ID, id)
	if err != nil {
		t.Fatal(err)
	}
	return e
}

// failOnce claims the queued delivery that waited longest and fails its render, for reason.
func (f *deliveryFixture) failOnce(t *testing.T, reason string) deliverer.Delivery {
	t.Helper()
	d := f.claim(t)
	if finished, err := f.d.Finish(context.Background(), d.ID, code.DeliveryFailed, reason); !finished || err != nil {
		t.Fatalf("Finish() = %t, %v", finished, err)
	}
	return d
}

// retryDue makes the environment's next try due now.
func (f *deliveryFixture) retryDue(t *testing.T, id uuid.UUID) {
	t.Helper()
	exec(context.Background(), t, f.pool, "UPDATE environments SET retry_at = now() - interval '1 second' WHERE id = $1 AND retry_at IS NOT NULL", id)
}

// TestDeliveryStoreObserves has the schedule answer production to be compared once its drift interval passed, queue
// nothing while it matches, and queue its resync once it drifted: a delivery that says what differed, and that leaves
// production in sync again.
func TestDeliveryStoreObserves(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	production, _ := f.pushTwoDeliveries(t)
	f.deliverOnce(t, code.DeliverySucceeded)
	if e := f.state(t, production.ID); e.State != code.InSync || e.ObservedAt == nil {
		t.Fatalf("production = %+v, want it in sync and observed as it was delivered", e)
	}
	f.scheduleNothing(t, time.Hour, "production delivered just now")
	n, observations := f.schedule(t, time.Nanosecond)
	if n != 0 || len(observations) != 1 {
		t.Fatalf("Schedule() = %d, %+v, want production to compare: the preview's delivery waits", n, observations)
	}
	o := observations[0]
	if o.Environment.ID != production.ID || o.Environment.Namespace != "shop" || o.Environment.Target != "production" || o.Revision != shaA ||
		string(o.Manifests) != "kind: ConfigMap\n" {
		t.Fatalf("Schedule() = %+v, want production at a with #1's render", o)
	}
	if got := f.history(t, repo); len(got) != 2 {
		t.Errorf("deliveries = %q, want none queued by an observation", got)
	}
	const differences = "drift: ConfigMap/site in namespace shop differs"
	if drifted, err := f.d.Drifted(ctx, o, differences, false); !drifted || err != nil {
		t.Fatalf("Drifted() = %t, %v", drifted, err)
	}
	if e := f.wantState(t, production.ID, code.Drift, "after drift"); e.Sync != code.OutOfSync {
		t.Errorf("production after drift = %s, want out of sync", e.Sync)
	}
	if drifted, err := f.d.Drifted(ctx, o, differences, false); drifted || err != nil {
		t.Errorf("Drifted() again = %t, %v, want false: the resync is queued", drifted, err)
	}
	f.scheduleNothing(t, time.Nanosecond, "the resync is queued")
	f.applyResync(t, shaA)
	if got := f.note(t, repo, shaA, "delivery/production"); got != "successful: Healthy by production" {
		t.Errorf("a resynced commit's annotation = %q, want #1's", got)
	}
	if e := f.state(t, production.ID); e.State != code.InSync || e.Sync != code.Synced || e.FailureReason != "" {
		t.Errorf("production after its resync = %+v, want it in sync: it holds main's head", e)
	}
	want := []string{"#1 production main@a succeeded", "#2 previews feature/login@b waiting: waits for a member to start it",
		"#3 production main@a resync succeeded: " + differences}
	if got := f.history(t, repo); !slices.Equal(got, want) {
		t.Errorf("deliveries = %q, want %q", got, want)
	}
	resync, err := f.c.Delivery(ctx, repo, 3)
	if err != nil || resync.Trigger != code.TriggeredByDrift || resync.StartedBy != nil {
		t.Errorf("Delivery(#3) = %+v, %v, want drift's", resync, err)
	}
	f.checkScheduledTeardown(t, production)
}

// TestDeliveryStoreDriftedTooLate queues no resync for an observation that a pause or a newer revision overtook.
func TestDeliveryStoreDriftedTooLate(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name     string
		overtake func(t *testing.T, f *deliveryFixture, production code.Environment)
	}{
		{name: "paused meanwhile", overtake: func(t *testing.T, f *deliveryFixture, production code.Environment) {
			if _, err := f.c.PauseEnvironment(context.Background(), f.max, f.website.ID, production.ID); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "another revision meanwhile", overtake: func(t *testing.T, f *deliveryFixture, production code.Environment) {
			exec(context.Background(), t, f.pool, "UPDATE environments SET revision = $2 WHERE id = $1", production.ID, shaC)
		}},
		{name: "ended meanwhile", overtake: func(t *testing.T, f *deliveryFixture, production code.Environment) {
			exec(context.Background(), t, f.pool, "UPDATE environments SET deleted_at = now() WHERE id = $1", production.ID)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newDeliveryFixture(t)
			production, _ := f.pushTwoDeliveries(t)
			f.deliverOnce(t, code.DeliverySucceeded)
			_, observations := f.schedule(t, time.Nanosecond)
			if len(observations) != 1 {
				t.Fatalf("Schedule() = %+v, want production", observations)
			}
			tt.overtake(t, f, production)
			if drifted, err := f.d.Drifted(context.Background(), observations[0], "drift: ConfigMap/site differs", false); drifted || err != nil {
				t.Errorf("Drifted() = %t, %v, want false", drifted, err)
			}
			if got := f.history(t, f.website.ID); strings.Contains(strings.Join(got, "\n"), "resync") {
				t.Errorf("deliveries = %q, want no resync", got)
			}
		})
	}
}

// TestDeliveryStoreObservesNothingToCompare leaves alone the environments that have nothing to compare, or that
// nobody should: one without a render, one paused, and one in error.
func TestDeliveryStoreObservesNothingToCompare(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name string
		stmt string
	}{
		{name: "no render", stmt: "DELETE FROM delivery_renders"},
		{name: "paused", stmt: "UPDATE environments SET paused = true"},
		{name: "in error", stmt: "UPDATE environments SET sync_status = 'error'"},
		{name: "no revision", stmt: "UPDATE environments SET revision = NULL"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newDeliveryFixture(t)
			f.pushTwoDeliveries(t)
			f.deliverOnce(t, code.DeliverySucceeded)
			exec(context.Background(), t, f.pool, tt.stmt)
			if n, observations := f.schedule(t, time.Nanosecond); n != 0 || len(observations) != 0 {
				t.Errorf("Schedule() = %d, %+v, want nothing", n, observations)
			}
		})
	}
}

// TestDeliveryStoreBacksOff tries production's failed delivery again after the backoff's delay, doubled each time,
// gives up in error once its retries are spent, and starts afresh on a member's Sync now.
func TestDeliveryStoreBacksOff(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	production, _ := f.pushTwoDeliveries(t)
	for try, wantDelay := range []time.Duration{30 * time.Second, time.Minute} {
		failedAt := time.Now()
		f.failOnce(t, "rendering failed: no kustomization")
		e := f.state(t, production.ID)
		if e.State != code.Drift || e.FailureReason != "rendering failed: no kustomization" || e.RetryAt == nil {
			t.Fatalf("production after failure %d = %+v, want drift, waiting to try again", try+1, e)
		}
		if delay := e.RetryAt.Sub(failedAt); delay < wantDelay-5*time.Second || delay > wantDelay+5*time.Second {
			t.Errorf("failure %d is tried again after %s, want %s", try+1, delay, wantDelay)
		}
		f.scheduleNothing(t, time.Nanosecond, "the try isn't due")
		f.retryDue(t, production.ID)
		if n, _ := f.schedule(t, time.Hour); n != 1 {
			t.Fatalf("Schedule() = %d, want production's next try, whatever its drift interval", n)
		}
		retry, err := f.c.Delivery(ctx, repo, int64(3+try))
		if err != nil || retry.Kind != code.DeliverCommit || retry.SHA != shaA || retry.Trigger != code.TriggeredByRetry || retry.StartedBy != nil ||
			retry.State != code.DeliveryQueued {
			t.Fatalf("Delivery(#%d) = %+v, %v, want the retry of a, nobody's", 3+try, retry, err)
		}
		if e := f.wantState(t, production.ID, code.Drift, "while it is tried again"); e.RetryAt != nil {
			t.Errorf("production while it is tried again = %+v, want no try due", e)
		}
	}
	f.failOnce(t, "rendering failed: still no kustomization")
	e := f.wantState(t, production.ID, code.InError, "with its retries spent")
	if e.Sync != code.OutOfSync || e.RetryAt != nil || e.FailureReason != "rendering failed: still no kustomization" {
		t.Fatalf("production with its retries spent = %+v, want it in error, saying why", e)
	}
	f.scheduleNothing(t, time.Nanosecond, "an environment in error gave up")
	if got := f.note(t, repo, shaA, "delivery/production"); got != "failed: Rendering failed: still no kustomization by production" {
		t.Errorf("annotation = %q, want the last failure", got)
	}
	f.syncNowStartsOver(t, production)
}

// syncNowStartsOver has a member redeliver the environment in error, which must leave error with its failures
// forgotten: its next failure waits the first delay again, and the try after it succeeds.
func (f *deliveryFixture) syncNowStartsOver(t *testing.T, production code.Environment) {
	t.Helper()
	ctx := context.Background()
	repo := f.website.ID
	if _, err := f.c.Redeliver(ctx, f.max, repo, production.ID); err != nil {
		t.Fatalf("Redeliver() = %v", err)
	}
	if e := f.wantState(t, production.ID, code.Drift, "after Sync now"); e.FailureReason != "" {
		t.Errorf("production after Sync now = %+v, want its failures forgotten", e)
	}
	failedAt := time.Now()
	f.failOnce(t, "rendering failed: no kustomization")
	if e := f.state(t, production.ID); e.RetryAt == nil || e.RetryAt.Sub(failedAt) > 35*time.Second {
		t.Errorf("production failing after Sync now = %+v, want its first delay again", e)
	}
	f.deliverOnceAfterRetry(t, production.ID)
}

// deliverOnceAfterRetry has the environment's next try succeed, which leaves it in sync with nothing left to try.
func (f *deliveryFixture) deliverOnceAfterRetry(t *testing.T, id uuid.UUID) {
	t.Helper()
	f.retryDue(t, id)
	if n, _ := f.schedule(t, time.Hour); n != 1 {
		t.Fatalf("Schedule() = %d, want the next try", n)
	}
	f.deliverOnce(t, code.DeliverySucceeded)
	if e := f.state(t, id); e.State != code.InSync || e.RetryAt != nil || e.FailureReason != "" {
		t.Errorf("after a try that succeeded = %+v, want it in sync", e)
	}
	if n := count(t, f.pool, "SELECT failure_count FROM environments WHERE id = $1", id); n != 0 {
		t.Errorf("failure_count = %d, want 0", n)
	}
}

// TestDeliveryStoreKeepsItsRetry has the schedule leave alone an environment that waits for its next try, however long
// ago it was looked at: comparing its cluster with the last render that succeeded would queue a resync of the old
// commit, and the try of the commit that failed would be lost.
func TestDeliveryStoreKeepsItsRetry(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	production, _ := f.pushTwoDeliveries(t)
	f.deliverOnce(t, code.DeliverySucceeded)
	_, observations := f.schedule(t, time.Nanosecond)
	if len(observations) != 1 {
		t.Fatalf("Schedule() = %+v, want production to compare", observations)
	}
	f.push(t, pushOf(repo, f.olivia, "pack-3", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaC}},
		commit(shaC, person("Olivia", "olivia@example.com"), shaA)), tip(t, "main", "blob-1", deliveryFile))
	if d := f.failOnce(t, "rendering failed: no kustomization"); d.SHA != shaC {
		t.Fatalf("failOnce() = %+v, want c's delivery", d)
	}
	if e := f.wantState(t, production.ID, code.Drift, "after c failed"); e.RetryAt == nil || e.Revision != shaA {
		t.Fatalf("production after c failed = %+v, want it at a, waiting to try c again", e)
	}
	f.scheduleNothing(t, time.Nanosecond, "production waits to try c again")
	if drifted, err := f.d.Drifted(ctx, observations[0], "drift: ConfigMap/site in namespace shop differs", false); drifted || err != nil {
		t.Errorf("Drifted() = %t, %v, want false: production waits to try c again", drifted, err)
	}
	if e := f.wantState(t, production.ID, code.Drift, "after the schedule"); e.RetryAt == nil {
		t.Fatalf("production after the schedule = %+v, want its try still due", e)
	}
	f.retryDue(t, production.ID)
	if n, _ := f.schedule(t, time.Hour); n != 1 {
		t.Fatalf("Schedule() = %d, want c's next try", n)
	}
	if d := f.deliverOnce(t, code.DeliverySucceeded); d.SHA != shaC || d.Kind != code.DeliverCommit {
		t.Fatalf("deliverOnce() = %+v, want c's delivery", d)
	}
	if e := f.state(t, production.ID); e.State != code.InSync || e.Revision != shaC {
		t.Errorf("production after the try = %+v, want it in sync at c", e)
	}
}

// TestDeliveryStoreLeavesErrorOnANewCommit has a push leave error: the environment is in drift again, its failures
// forgotten, and the commit's delivery queued. A failed apply counts as a failed render does.
func TestDeliveryStoreLeavesErrorOnANewCommit(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	repo := f.website.ID
	production, _ := f.pushTwoDeliveries(t)
	f.deliverOnce(t, code.DeliveryFailed)
	for range testBackoff.Retries {
		f.retryDue(t, production.ID)
		f.schedule(t, time.Hour)
		f.deliverOnce(t, code.DeliveryFailed)
	}
	if e := f.state(t, production.ID); e.State != code.InError {
		t.Fatalf("production = %+v, want it in error", e)
	}
	f.push(t, pushOf(repo, f.olivia, "pack-3", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaC}},
		commit(shaC, person("Olivia", "olivia@example.com"), shaA)), tip(t, "main", "blob-1", deliveryFile))
	if e := f.state(t, production.ID); e.State != code.Drift || e.FailureReason != "" {
		t.Errorf("production after a push = %+v, want drift", e)
	}
	if d := f.deliverOnce(t, code.DeliverySucceeded); d.SHA != shaC {
		t.Fatalf("deliverOnce() = %+v, want c's delivery", d)
	}
	if e := f.state(t, production.ID); e.State != code.InSync || e.Revision != shaC {
		t.Errorf("production after c = %+v, want it in sync at c", e)
	}
}

// TestDeliveryStoreErrorsAtOnce puts an environment in error at once when its delivery fails as it is queued, its
// commit's /cobranch.yaml not parsing: no retry changes that.
func TestDeliveryStoreErrorsAtOnce(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	repo := f.website.ID
	_, preview := f.pushTwoDeliveries(t)
	broken := pushOf(repo, f.olivia, "pack-3", []git.RefUpdate{{Name: "refs/heads/feature/login", Old: shaB, New: shaC}}, commit(shaC, person("Olivia", "olivia@example.com"), shaB))
	f.push(t, broken, git.TipSettings{Branch: "feature/login", Blob: "blob-9", Error: "/cobranch.yaml: line 2: delivery takes no \"target\""})
	e := f.state(t, preview.ID)
	if e.State != code.InError || e.RetryAt != nil || !strings.Contains(e.FailureReason, "delivery takes no") {
		t.Fatalf("the preview = %+v, want it in error at once, saying why", e)
	}
	f.retryDue(t, preview.ID)
	if n, _ := f.schedule(t, time.Hour); n != 0 {
		t.Errorf("Schedule() queued %d deliveries, want none for an environment in error", n)
	}
}

// TestDeliveryStoreKeepsDriftIntervals compares each environment as often as its target says in the default branch's
// /cobranch.yaml, and plans every root for each environment's delivery, each after the roots it depends on.
func TestDeliveryStoreKeepsDriftIntervals(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	author := person("Max", "max@example.com")
	f.push(t, pushOf(repo, f.max, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, author)),
		tip(t, "main", "blob-1", environmentsFile))
	f.push(t, pushOf(repo, f.max, "pack-2", []git.RefUpdate{{Name: "refs/heads/feature/login", Old: git.ZeroSHA, New: shaB}}, commit(shaB, author, shaA)),
		tip(t, "feature/login", "blob-1", environmentsFile))
	first, second := f.deliverOnce(t, code.DeliverySucceeded), f.deliverOnce(t, code.DeliverySucceeded)
	if first.Target != "production" || second.Target != "previews" {
		t.Fatalf("Claim() = %+v and %+v, want production's delivery, then the previews'", first, second)
	}
	if planned, previews := f.plannedRoots(t, first.ID), f.plannedRoots(t, second.ID); !slices.Equal(planned, []string{"extra", "app after extra"}) ||
		!slices.Equal(previews, planned) {
		t.Fatalf("Claim() planned roots %v and %v, want every root for each environment, app after extra", planned, previews)
	}
	interval := func(target string) int {
		return count(t, f.pool, `SELECT coalesce(e.drift_interval_seconds, 0) FROM environments e JOIN delivery_targets t ON t.principal_id = e.target_id
			WHERE e.repo_id = $1 AND t.name = $2`, repo, target)
	}
	if production, previews := interval("production"), interval("previews"); production != 3600 || previews != 300 {
		t.Fatalf("drift intervals = %ds and %ds, want production's own hour and the options' 5m", production, previews)
	}
	exec(ctx, t, f.pool, "UPDATE environments SET observed_at = now() - interval '10 minutes'")
	_, observations := f.schedule(t, 24*time.Hour)
	if len(observations) != 1 || observations[0].Environment.Target != "previews" {
		t.Errorf("Schedule() 10m on = %+v, want the previews alone: production is compared every hour", observations)
	}
	// main changes its mind: production every 2m, the previews as the installation has it.
	changed := strings.NewReplacer("driftInterval: 1h", "driftInterval: 2m", "    kubernetes:\n      driftInterval: 5m\n", "    kubernetes: {}\n").Replace(environmentsFile)
	f.push(t, pushOf(repo, f.max, "pack-3", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaC}}, commit(shaC, author, shaA)),
		tip(t, "main", "blob-2", changed))
	if production, previews := interval("production"), interval("previews"); production != 120 || previews != 0 {
		t.Errorf("drift intervals after main changed = %ds and %ds, want 2m and the installation's", production, previews)
	}
}

// TestDeliveryStoreKeepsServiceAccounts has each environment deliver as the account its target names in the default
// branch's /cobranch.yaml, or else as one named after its repository, from the moment main says so.
func TestDeliveryStoreKeepsServiceAccounts(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	repo := f.website.ID
	author := person("Max", "max@example.com")
	f.push(t, pushOf(repo, f.max, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, author)),
		tip(t, "main", "blob-1", environmentsFile))
	f.push(t, pushOf(repo, f.max, "pack-2", []git.RefUpdate{{Name: "refs/heads/feature/login", Old: git.ZeroSHA, New: shaB}}, commit(shaB, author, shaA)),
		tip(t, "feature/login", "blob-1", environmentsFile))
	accounts := func() map[string]string {
		rows, err := f.pool.Query(context.Background(), `SELECT t.name, e.service_account FROM environments e
			JOIN delivery_targets t ON t.principal_id = e.target_id WHERE e.repo_id = $1`, repo)
		must(t, err)
		defer rows.Close()
		out := map[string]string{}
		for rows.Next() {
			var target, account string
			must(t, rows.Scan(&target, &account))
			out[target] = account
		}
		must(t, rows.Err())
		return out
	}
	if got := accounts(); got["production"] != "website" || got["previews"] != "website" {
		t.Fatalf("accounts = %v, want both named after the repository", got)
	}
	changed := strings.Replace(environmentsFile, "        namespace: shop\n", "        namespace: shop\n        serviceAccount: deliverer\n", 1)
	f.push(t, pushOf(repo, f.max, "pack-3", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaC}}, commit(shaC, author, shaA)),
		tip(t, "main", "blob-2", changed))
	if got := accounts(); got["production"] != "deliverer" || got["previews"] != "website" {
		t.Errorf("accounts after main changed = %v, want production's own and the previews' named after the repository", got)
	}
}
