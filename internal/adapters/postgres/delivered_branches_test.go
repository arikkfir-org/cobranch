package postgres

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/webhooks"
)

// endDelivery ends the delivery of sha that hasn't ended in state, as the controller does once its pods are done.
func (f *deliveryFixture) endDelivery(t *testing.T, sha, state string) {
	t.Helper()
	tag, err := f.pool.Exec(context.Background(),
		"UPDATE deliveries SET state = $3, ended_at = now() WHERE repo_id = $1 AND sha = $2 AND ended_at IS NULL", f.website.ID, sha, state)
	if err != nil || tag.RowsAffected() != 1 {
		t.Fatalf("ending the delivery of %s = %d rows, %v; want its one delivery", sha[:1], tag.RowsAffected(), err)
	}
}

// deliverAgain records another delivery of kind into the environment that sha's first delivery went into, of sha
// again, that succeeded: dry when dryRun, applying nothing.
func (f *deliveryFixture) deliverAgain(t *testing.T, sha, kind string, dryRun bool) {
	t.Helper()
	exec(context.Background(), t, f.pool, `WITH next AS (UPDATE delivery_numbers SET last = last + 1 WHERE repo_id = $1 RETURNING last)
		INSERT INTO deliveries (id, org_id, repo_id, number, environment_id, kind, sha, trigger, state, dry_run, ended_at)
		SELECT uuidv7(), d.org_id, d.repo_id, next.last, d.environment_id, $3::text, d.sha, 'redeliver', 'succeeded', $4::boolean, now()
		FROM deliveries d, next WHERE d.repo_id = $1 AND d.sha = $2 ORDER BY d.number LIMIT 1`, f.website.ID, sha, kind, dryRun)
}

// deliveriesEnded reads the ends of website's deliveries that the events read answers for branch, every one for none,
// oldest first: each delivery's commit by its first letter and its state, dry when it was, then the branches it names.
func (f *deliveryFixture) deliveriesEnded(t *testing.T, store *WebhookStore, branch string) []string {
	t.Helper()
	snapshot, err := store.TransactionSnapshot(context.Background(), f.acme.ID)
	if err != nil {
		t.Fatal(err)
	}
	recorded, err := store.RecentEvents(context.Background(), f.acme.ID, webhooks.RecentQuery{RepoID: f.website.ID, Branch: branch,
		Kinds: []webhooks.Kind{webhooks.KindDeliveryEnded}, Horizon: snapshot.OldestRunningID, Limit: webhooks.MaxPageSize})
	if err != nil {
		t.Fatal(err)
	}
	lines := make([]string, 0, len(recorded))
	for _, e := range recorded {
		var event webhooks.Event
		if err := json.Unmarshal(e.Event, &event); err != nil || event.Delivery == nil {
			t.Fatalf("event %s = %v, want a delivery's end", e.Event, err)
		}
		line := event.Delivery.SHA[:1] + " " + event.Delivery.State
		if event.Delivery.DryRun {
			line += " dry"
		}
		names := make([]string, 0, len(event.Delivery.Branches))
		for _, b := range event.Delivery.Branches {
			if b.ID == uuid.Nil || b.Head == "" {
				t.Errorf("event %s names a branch without its ID or the head merged", e.Event)
			}
			names = append(names, b.Name)
		}
		if len(names) > 0 {
			line += ": " + strings.Join(names, ", ")
		}
		lines = append(lines, line)
	}
	return lines
}

// TestDeliveryEventsNameMergedBranches delivers main as two branches merge into it, and checks that each delivery's
// end names the branches whose merges it carries since the environment's delivery that last succeeded: a merge whose
// own delivery failed, or ran dry, is carried by the next one, a delivery of the same commit again carries none, and
// a resync records no event. The events read narrowed to a branch answers the deliveries that name it.
func TestDeliveryEventsNameMergedBranches(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	store, ctx, olivia := NewWebhookStore(f.pool), context.Background(), person("Olivia", "olivia@example.com")
	main := func(pack, old, sha string, commits ...git.Commit) {
		f.push(t, pushOf(f.website.ID, f.olivia, pack, []git.RefUpdate{{Name: "refs/heads/main", Old: old, New: sha}}, commits...),
			tip(t, "main", "blob-1", deliveryFile))
	}
	main("pack-1", git.ZeroSHA, shaA, commit(shaA, olivia))
	f.endDelivery(t, shaA, "succeeded")
	// Feature merges by a fast-forward to its head, shaC, and topic after it by merge commit shaE, whose parents are
	// main as it was, shaC, and topic's head, shaD.
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-2", []git.RefUpdate{
		{Name: "refs/heads/feature", Old: git.ZeroSHA, New: shaC}, {Name: "refs/heads/topic", Old: git.ZeroSHA, New: shaD},
	}, commit(shaC, olivia, shaA), commit(shaD, olivia, shaA)))
	for name, merge := range map[string]struct{ head, ago string }{"feature": {shaC, "2 hours"}, "topic": {shaD, "1 hour"}} {
		exec(ctx, t, f.pool, "UPDATE branches SET status = 'merged', merged_head = $3, merged_at = now() - ($4::text)::interval WHERE repo_id = $1 AND name = $2",
			f.website.ID, name, merge.head, merge.ago)
	}
	main("", shaA, shaC)
	f.endDelivery(t, shaC, "failed")
	f.deliverAgain(t, shaC, "deliver", true)
	main("pack-3", shaC, shaE, commit(shaE, olivia, shaC, shaD))
	f.endDelivery(t, shaE, "succeeded")
	f.deliverAgain(t, shaE, "deliver", false)
	f.deliverAgain(t, shaE, "resync", false)

	settleTransactions(t, f.jobsFixture, store)
	failed, dry, carried := "c failed: feature", "c succeeded dry: feature", "e succeeded: feature, topic"
	for _, c := range []struct {
		name, branch string
		want         []string
	}{
		{"the repository's", "", []string{"a succeeded", failed, dry, carried, "e succeeded"}},
		{"main's", "main", []string{"a succeeded", failed, dry, carried, "e succeeded"}},
		{"feature's, merged before a delivery that failed", "feature", []string{failed, dry, carried}},
		{"topic's, merged by a merge commit", "topic", []string{carried}},
		{"another branch's", "other", []string{}},
	} {
		if got := f.deliveriesEnded(t, store, c.branch); !slices.Equal(got, c.want) {
			t.Errorf("%s deliveries ended = %q, want %q", c.name, got, c.want)
		}
	}
}

// TestDeliveredBranches checks the branches delivered_branches answers for a delivery of main's commit after the one
// that last succeeded: those merged in between, by a fast-forward or a merge commit, and only the commit's own merge
// when no delivery succeeded before or the last one isn't behind it.
func TestDeliveredBranches(t *testing.T) {
	t.Parallel()
	f := newMergedFixture(t)
	for _, c := range []struct {
		name          string
		sha, previous string
		want          []string
	}{
		{"both merges since the commit before them", shaE, shaB, []string{"feature", "topic"}},
		{"the merge commit's alone, after the fast-forward was delivered", shaE, shaC, []string{"topic"}},
		{"the fast-forward's", shaC, shaB, []string{"feature"}},
		{"the same commit again", shaE, shaE, []string{}},
		{"a commit no merge made", shaB, shaA, []string{}},
		{"the commit's own merge, with no delivery before", shaE, "", []string{"topic"}},
		{"the commit's own merge, delivered behind the last one", shaC, shaE, []string{"feature"}},
		{"a commit the repository doesn't hold", shaD[:39] + "0", shaB, []string{}},
	} {
		var previous *string
		if c.previous != "" {
			previous = &c.previous
		}
		var names []string
		if err := f.pool.QueryRow(context.Background(),
			"SELECT ARRAY(SELECT b ->> 'name' FROM jsonb_array_elements(delivered_branches($1, $2, $3)) AS b ORDER BY 1)::text[]",
			f.website.ID, c.sha, previous).Scan(&names); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(names, c.want) {
			t.Errorf("%s: delivered_branches(%s, %s) = %q, want %q", c.name, c.sha[:1], c.previous, names, c.want)
		}
	}
}
