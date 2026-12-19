package postgres

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/webhooks"
)

var (
	shaD = strings.Repeat("d", 40)
	shaE = strings.Repeat("e", 40)
)

// newMergedFixture is jobsFixture with two branches of website merged into main. Feature merged by a fast-forward,
// which put main at feature's head, shaC. Topic merged after it by merge commit shaE, whose parents are main as it
// was, shaC, and topic's head, shaD.
func newMergedFixture(t *testing.T) *jobsFixture {
	t.Helper()
	f := newJobsFixture(t)
	olivia := person("Olivia", "olivia@example.com")
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaB}},
		commit(shaA, olivia), commit(shaB, olivia, shaA)))
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-2", []git.RefUpdate{
		{Name: "refs/heads/feature", Old: git.ZeroSHA, New: shaC}, {Name: "refs/heads/topic", Old: git.ZeroSHA, New: shaD},
	}, commit(shaC, olivia, shaB), commit(shaD, olivia, shaB)))
	f.push(t, pushOf(f.website.ID, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/main", Old: shaB, New: shaC}}))
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-3", []git.RefUpdate{{Name: "refs/heads/main", Old: shaC, New: shaE}},
		commit(shaE, olivia, shaC, shaD)))
	for name, head := range map[string]string{"feature": shaC, "topic": shaD} {
		exec(context.Background(), t, f.pool, "UPDATE branches SET status = 'merged', merged_head = $3, merged_at = now() WHERE repo_id = $1 AND name = $2",
			f.website.ID, name, head)
	}
	return f
}

// pushOfManyRefs records a push of 51 branches, branch-1 to branch-51, to website, and answers its event as webhooks
// send it: with the first 50 refs alone.
func pushOfManyRefs(t *testing.T, f *jobsFixture) string {
	t.Helper()
	refs := make([]map[string]string, 0, 51)
	for i := 1; i <= 51; i++ {
		refs = append(refs, map[string]string{"name": fmt.Sprintf("refs/heads/branch-%d", i), "old": git.ZeroSHA, "new": shaA})
	}
	details, err := json.Marshal(map[string]any{"push": uuid.New(), "commits": 0, "refs": refs})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	var eventID uuid.UUID
	if err := f.pool.QueryRow(ctx, "INSERT INTO events (actor_id, kind, subject_id, details, org_id) VALUES ($1, 'repo.pushed', $2, $3::jsonb, $4) RETURNING id",
		f.olivia, f.website.ID, details, f.acme.ID).Scan(&eventID); err != nil {
		t.Fatal(err)
	}
	var event string
	if err := f.pool.QueryRow(ctx, "SELECT event FROM recent_events WHERE id = $1", eventID).Scan(&event); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(event, `"refCount": 51`) || strings.Contains(event, "branch-51") {
		t.Fatalf("the push's event = %s, want 50 of its 51 refs", event)
	}
	return event
}

// eventConcerns is what event_concerns answers of event, as webhooks send it, for the branches and issues.
func eventConcerns(t *testing.T, f *jobsFixture, event string, branches []string, issues []int32) bool {
	t.Helper()
	var concerns bool
	if err := f.pool.QueryRow(context.Background(), "SELECT event_concerns($1::jsonb, $2::text[], $3::integer[])",
		event, append([]string{}, branches...), append([]int32{}, issues...)).Scan(&concerns); err != nil {
		t.Fatal(err)
	}
	return concerns
}

// watchCase is an event that a webhook watching branches and issues gets, or not.
type watchCase struct {
	name     string
	event    string
	branches []string
	issues   []int32
	want     bool
}

// TestEventConcerns checks which events concern the branches and issues a webhook watches, of every kind.
func TestEventConcerns(t *testing.T) {
	t.Parallel()
	f := newMergedFixture(t)
	manyRefs := pushOfManyRefs(t, f)
	cases := append(branchWatchCases(f), []watchCase{
		{"a push past its first 50 refs", manyRefs, []string{"branch-51"}, nil, true},
		{"a push of many refs, none watched", manyRefs, []string{"feature"}, nil, false},
		{"a message on a watched issue", `{"message": {}, "issue": {"number": 7}}`, nil, []int32{7}, true},
		{"a message on another issue", `{"message": {}, "issue": {"number": 8}}`, nil, []int32{7}, false},
		{"a watched issue's change", `{"action": "changed", "issue": {"number": 7}}`, []string{"feature"}, []int32{9, 7}, true},
		{"an issue's change, with only branches watched", `{"action": "changed", "issue": {"number": 7}}`, []string{"feature"}, nil, false},
		{"a branch's event, with only issues watched", `{"branch": {"name": "feature"}}`, nil, []int32{7}, false},
		{"an event, with nothing watched", `{"branch": {"name": "feature"}}`, nil, nil, false},
	}...)
	for _, c := range cases {
		if got := eventConcerns(t, f, c.event, c.branches, c.issues); got != c.want {
			t.Errorf("%s: event_concerns(%s, %v, %v) = %t, want %t", c.name, c.event, c.branches, c.issues, got, c.want)
		}
	}
}

// branchWatchCases are the events of every kind that concern a watched branch, or not, in f's website.
func branchWatchCases(f *jobsFixture) []watchCase {
	repository := `"repository": {"id": "` + f.website.ID.String() + `"}`
	run := func(ref, sha string) string {
		return `{` + repository + `, "run": {"ref": "refs/heads/` + ref + `", "sha": "` + sha + `"}}`
	}
	delivery := func(branch, sha string) string {
		return `{` + repository + `, "delivery": {"sha": "` + sha + `", "environment": {"branch": "` + branch + `"}}}`
	}
	feature, topic := []string{"feature"}, []string{"topic"}
	push := `{"push": {"refCount": 2, "refs": [{"name": "refs/heads/main"}, {"name": "refs/heads/feature"}]}}`
	return []watchCase{
		{"a push to a watched branch", push, feature, nil, true},
		{"a push to other branches", push, topic, nil, false},
		{"a watched branch's merge, status or auto-merge", `{"branch": {"name": "feature"}}`, []string{"topic", "feature"}, nil, true},
		{"another branch's merge, status or auto-merge", `{"branch": {"name": "topic"}}`, feature, nil, false},
		{"a review of a watched branch", `{"review": {"branches": [{"name": "topic"}, {"name": "feature"}]}}`, feature, nil, true},
		{"a review of other branches", `{"review": {"branches": [{"name": "topic"}]}}`, feature, nil, false},
		{"a message on a watched branch", `{"message": {}, "branch": {"name": "feature"}}`, feature, nil, true},
		{"a message on another branch", `{"message": {}, "branch": {"name": "topic"}}`, feature, nil, false},
		{"a run on a watched branch", run("feature", shaC), feature, nil, true},
		{"a run on another branch", run("topic", shaD), feature, nil, false},
		{"a run on a watched main", run("main", shaB), []string{"main"}, nil, true},
		{"main's run of the commit a fast-forward merged", run("main", shaC), feature, nil, true},
		{"main's run of the merge commit", run("main", shaE), topic, nil, true},
		{"main's run of a later merge commit, whose first parent a fast-forward made", run("main", shaE), feature, nil, false},
		{"main's run of a commit no merge made", run("main", shaB), []string{"feature", "topic"}, nil, false},
		{"main's run in another repository", strings.Replace(run("main", shaC), f.website.ID.String(), f.secret.ID.String(), 1), feature, nil, false},
		{"a delivery of a watched branch", delivery("feature", shaC), feature, nil, true},
		{"a delivery of another branch", delivery("topic", shaD), feature, nil, false},
		{"main's delivery of the commit a fast-forward merged", delivery("main", shaC), feature, nil, true},
		{"main's delivery of the merge commit", delivery("main", shaE), topic, nil, true},
		{"main's delivery of a commit no merge made", delivery("main", shaB), feature, nil, false},
	}
}

// createWatcher adds a webhook of the organization's, or of repoID's, wanting kinds of the branches and issues alone,
// or fails t.
func createWatcher(t *testing.T, store *WebhookStore, f *repoFixture, repoID uuid.UUID, branches []string, issues []int, kinds ...webhooks.Kind) webhooks.Webhook {
	t.Helper()
	w := webhooks.Webhook{ID: uuid.New(), OrgID: f.acme.ID, RepoID: repoID, URL: "https://hooks.example.com/" + uuid.NewString(), Events: kinds,
		Branches: branches, Issues: issues, BodyFormat: webhooks.BodyText, HeaderNames: []string{}, SigningSecretHint: "abcd"}
	created, err := store.Create(context.Background(), f.olivia, w, nil, []byte("sealed-secret"), webhooks.MaxWebhooks)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(created.Branches, branches) || !slices.Equal(created.Issues, issues) {
		t.Fatalf("created %+v, want branches %v and issues %v", created, branches, issues)
	}
	return created
}

// TestWebhooksQueueWatchedEvents follows real runs' ends and an issue's change to the webhooks that watch their branch
// or issue, and to none that watch others.
func TestWebhooksQueueWatchedEvents(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	store := NewWebhookStore(f.pool)
	kinds := []webhooks.Kind{webhooks.KindRunEnded, webhooks.KindIssueChanged}
	everything := createWatcher(t, store, f.repoFixture, uuid.Nil, nil, nil, kinds...)
	live := createWatcher(t, store, f.repoFixture, uuid.Nil, []string{"live-3"}, nil, kinds...)
	issue := createWatcher(t, store, f.repoFixture, f.website.ID, nil, []int{7}, kinds...)
	other := createWatcher(t, store, f.repoFixture, f.website.ID, []string{"live-4"}, []int{8}, kinds...)

	// Each branch's second push supersedes the run of its first, which ends cancelled: one run.ended on main, and one
	// on live-3.
	olivia := person("Olivia", "olivia@example.com")
	for _, p := range []struct {
		branch, old, sha, parent string
	}{{"main", git.ZeroSHA, shaA, ""}, {"main", shaA, shaB, shaA}, {"live-3", git.ZeroSHA, shaC, shaB}, {"live-3", shaC, shaD, shaC}} {
		parents := []string{}
		if p.parent != "" {
			parents = append(parents, p.parent)
		}
		f.push(t, pushOf(f.website.ID, f.olivia, "pack-"+p.sha[:1], []git.RefUpdate{{Name: "refs/heads/" + p.branch, Old: p.old, New: p.sha}},
			commit(p.sha, olivia, parents...)), tip(t, p.branch, "blob-1", jobsFile))
	}
	exec(context.Background(), t, f.pool, "INSERT INTO events (actor_id, kind, subject_id, details, org_id) VALUES ($1, 'issue.deleted', $2, $3::jsonb, $4)",
		f.max, f.acme.ID, `{"issue": "`+uuid.NewString()+`", "number": 7, "title": "Fix it", "repo": "`+f.website.ID.String()+`"}`, f.acme.ID)

	got, events := deliveriesQueued(t, store, everything.ID, live.ID, issue.ID, other.ID)
	want := []queued{
		{everything.ID, webhooks.KindRunEnded}, {everything.ID, webhooks.KindRunEnded}, {everything.ID, webhooks.KindIssueChanged},
		{live.ID, webhooks.KindRunEnded}, {issue.ID, webhooks.KindIssueChanged},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("deliveries queued = %v, want %v", got, want)
	}
	if run, _ := events[3]["run"].(map[string]any); run["ref"] != "refs/heads/live-3" || run["sha"] != shaC {
		t.Errorf("live-3's watcher got run %v, want live-3's at %s", run, shaC)
	}
}

// TestWebhookStoreKeepsWatches reads and replaces the branches and issues a webhook watches.
func TestWebhookStoreKeepsWatches(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	store, ctx := NewWebhookStore(f.pool), context.Background()
	w := createWatcher(t, store, f, f.website.ID, []string{"feature", "live-3"}, []int{7}, webhooks.KindPush)
	if got, err := store.Get(ctx, w.ID); err != nil || !slices.Equal(got.Branches, w.Branches) || !slices.Equal(got.Issues, w.Issues) {
		t.Errorf("Get() = %+v, %v, want branches %v and issues %v", got, err, w.Branches, w.Issues)
	}
	for _, c := range []struct {
		branches []string
		issues   []int
	}{{[]string{"main"}, []int{}}, {[]string{}, []int{8, 9}}, {[]string{}, []int{}}} {
		changed := w
		changed.Branches, changed.Issues = c.branches, c.issues
		replaced, err := store.Replace(ctx, f.max, w.ID, webhooks.AnyVersion, changed, nil)
		if err != nil || !slices.Equal(replaced.Branches, c.branches) || !slices.Equal(replaced.Issues, c.issues) ||
			replaced.Branches == nil || replaced.Issues == nil {
			t.Errorf("Replace(%v, %v) = %+v, %v", c.branches, c.issues, replaced, err)
		}
	}
	if list, err := store.List(ctx, f.acme.ID, f.website.ID); err != nil || len(list) != 1 || len(list[0].Branches) != 0 || len(list[0].Issues) != 0 {
		t.Errorf("List() = %+v, %v, want the webhook watching nothing", list, err)
	}
}
