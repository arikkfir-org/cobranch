package postgres

import (
	"context"
	"testing"

	"github.com/google/uuid"
)

// TestCandidateWaitsForDeliveries checks that a candidate's commit is busy while a delivery of it hasn't ended, however
// it ends, and that the delivery's end wakes the candidate, so the merge queue looks at it again without polling.
func TestCandidateWaitsForDeliveries(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	f.pushTwoDeliveries(t) // previews' delivery of shaB waits
	exec(ctx, t, f.pool, "INSERT INTO merge_queue_candidates (id, org_id, repo_id, number, branch, auto_merge_version, head, base, sha, timeout_at, due_at) "+
		"VALUES (gen_random_uuid(), $1, $2, 1, 'feature/login', 1, $3, $4, $3, now() + interval '1 hour', now() + interval '1 hour')", f.acme.ID, repo, shaB, shaA)
	steps := []struct {
		name      string
		state     string
		wantBusy  bool
		wantWoken int64
	}{
		{name: "a delivery that waits", wantBusy: true},
		{name: "a delivery that applies", state: "applying", wantBusy: true, wantWoken: 1},
		{name: "a delivery that failed", state: "failed", wantWoken: 2},
	}
	for _, step := range steps {
		if step.state != "" {
			exec(ctx, t, f.pool, "UPDATE deliveries SET state = $3 WHERE repo_id = $1 AND sha = $2", repo, shaB, step.state)
		}
		busy, err := f.c.db.Everywhere("a test of the merge queue").CandidateBusy(ctx, repo, uuid.Nil, shaB)
		if err != nil {
			t.Fatal(err)
		}
		var woken int64
		if err := f.pool.QueryRow(ctx, "SELECT wake_count FROM merge_queue_candidates WHERE repo_id = $1", repo).Scan(&woken); err != nil {
			t.Fatal(err)
		}
		if busy != step.wantBusy || woken != step.wantWoken {
			t.Errorf("%s: busy %v, woken %d times; want %v, %d", step.name, busy, woken, step.wantBusy, step.wantWoken)
		}
	}
}
