package postgres

import (
	"context"
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/idtokens"
	"cobranch.dev/internal/services/webhooks"
)

// tagDeliveryFile delivers main to production, and each v tag whose commit main reaches to release, which publishes
// the tag's name.
const tagDeliveryFile = `delivery:
  options:
    image:
      registry: registry.example.com/acme
  roots:
    image:
      api:
        source: registry.example.com/acme/api:${commit.short}
        repository: api
        tags: ["${tag}"]
        environments: [release]
  environments:
    production:
      branches: [main]
    release:
      tags: ["v*"]
      reachableFrom: main
`

// tagPush is Olivia's push that moves tag from commit from to commit sha, with the /cobranch.yaml at sha; the zero
// commit is no tag, before or after.
func (f *jobsFixture) tagPush(t *testing.T, tag, from, sha string, commits ...git.Commit) {
	t.Helper()
	ref, pack := "refs/tags/"+tag, ""
	if len(commits) > 0 {
		pack = "pack-" + tag
	}
	p := pushOf(f.website.ID, f.olivia, pack, []git.RefUpdate{{Name: ref, Old: from, New: sha}}, commits...)
	if sha == git.ZeroSHA {
		f.push(t, p)
		return
	}
	settings := tip(t, "", "blob-1", tagDeliveryFile)
	settings.TagRef = ref
	f.push(t, withPeeled(p, ref, sha), settings)
}

func TestGitStoreQueuesTagDeliveries(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	repo := f.website.ID
	olivia := person("Olivia", "olivia@example.com")
	f.push(t, pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, olivia)),
		tip(t, "main", "blob-1", tagDeliveryFile))
	f.tagPush(t, "v0.9.0", git.ZeroSHA, shaD, commit(shaD, olivia, shaA))
	if got := f.deliveries(t, repo); slices.ContainsFunc(got, func(line string) bool { return strings.Contains(line, " release ") }) {
		t.Fatalf("after a first tag main doesn't reach, deliveries = %q, want none to release, which it doesn't make", got)
	}
	if got := f.note(t, repo, shaD, "delivery/release"); !strings.HasPrefix(got, "failed: Tag v0.9.0 names commit ddddddd") {
		t.Errorf("the first unreachable tag's annotation = %q, want it failed for the tag", got)
	}
	unreachable := "tag v2.0.0 names commit ccccccc, which main doesn't reach: environment release delivers only tags of commits on main"
	steps := []struct {
		name string
		push func()
		want []string
	}{
		{name: "a tag of main's commit", push: func() { f.tagPush(t, "v1.0.0", git.ZeroSHA, shaA) },
			want: []string{"#2 release v1.0.0@a queued"}},
		{name: "a tag no environment names", push: func() { f.tagPush(t, "nightly", git.ZeroSHA, shaA) },
			want: []string{"#2 release v1.0.0@a queued"}},
		{name: "a tag of a commit main doesn't reach", push: func() { f.tagPush(t, "v2.0.0", git.ZeroSHA, shaC, commit(shaC, olivia, shaA)) },
			want: []string{"#2 release v1.0.0@a queued", "#3 release v2.0.0@c failed: " + unreachable}},
		{name: "another tag of the same commit", push: func() { f.tagPush(t, "v1.0.1", git.ZeroSHA, shaA) },
			want: []string{"#2 release v1.0.0@a cancelled: superseded by #4", "#4 release v1.0.1@a queued"}},
		{name: "a deleted tag", push: func() { f.tagPush(t, "v1.0.1", shaA, git.ZeroSHA) },
			want: []string{"#4 release v1.0.1@a queued"}},
		{name: "a tag of a newer commit, once main reaches it", push: func() {
			f.push(t, pushOf(repo, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}}, commit(shaB, olivia, shaA)),
				tip(t, "main", "blob-1", tagDeliveryFile))
			f.tagPush(t, "v1.1.0", git.ZeroSHA, shaB)
		}, want: []string{"#4 release v1.0.1@a cancelled: superseded by #6", "#6 release v1.1.0@b queued"}},
		{name: "an older version's tag after a newer one's", push: func() { f.tagPush(t, "v1.0.2", git.ZeroSHA, shaA) },
			want: []string{"#6 release v1.1.0@b cancelled: superseded by #7", "#7 release v1.0.2@a queued"}},
		{name: "a tag that moves", push: func() { f.tagPush(t, "v1.0.2", shaA, shaB) },
			want: []string{"#7 release v1.0.2@a cancelled: superseded by #8", "#8 release v1.0.2@b queued"}},
		{name: "a tag of a commit main doesn't reach, while the environment is paused",
			push: func() { f.pauseRelease(t); f.tagPush(t, "v3.0.0", git.ZeroSHA, shaE, commit(shaE, olivia, shaA)) }, want: []string{"#8 release v1.0.2@b cancelled: paused by Alice", "#9 release v3.0.0@e failed: " + strings.ReplaceAll(strings.ReplaceAll(unreachable, "v2.0.0", "v3.0.0"), "ccccccc", "eeeeeee")}},
	}
	for _, step := range steps {
		step.push()
		got := slices.DeleteFunc(f.deliveries(t, repo), func(line string) bool { return !strings.Contains(line, " release ") })
		missing := slices.ContainsFunc(step.want, func(line string) bool { return !slices.Contains(got, line) })
		if missing || got[len(got)-1] != step.want[len(step.want)-1] {
			t.Fatalf("%s: release's deliveries = %q, want %q among them, the last one last", step.name, got, step.want)
		}
	}
	envs, err := f.c.Environments(context.Background(), repo, "")
	if err != nil || len(envs) != 2 {
		t.Fatalf("Environments() = %+v, %v, want production's and release's", envs, err)
	}
	if release := envs[1]; release.Branch != "" || release.Tag != "v1.0.2" {
		t.Errorf("release's environment = branch %q, tag %q, want no branch and tag v1.0.2", release.Branch, release.Tag)
	}
	if got := f.note(t, repo, shaC, "delivery/release"); !strings.HasPrefix(got, "failed: Tag v2.0.0 names commit ccccccc") {
		t.Errorf("the unreachable commit's annotation = %q, want it failed for the tag", got)
	}
}

// TestGitStoreKeepsTagEnvironmentLabels keeps an environment of tags' namespace labels as main sets them: a push to
// main that changes them changes them for the environment, which no push of main delivers.
func TestGitStoreKeepsTagEnvironmentLabels(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	olivia := person("Olivia", "olivia@example.com")
	file := func(level string) string {
		return "delivery:\n  roots:\n    manifests:\n      web:\n        path: deploy\n        environments: [release]\n  environments:\n" +
			"    release:\n      tags: [\"v*\"]\n      kubernetes:\n        namespace: shop-release\n        namespaceLabels:\n" +
			"          pod-security.kubernetes.io/enforce: " + level + "\n"
	}
	steps := []struct {
		name  string
		push  func()
		level string
	}{
		{name: "a tag", push: func() {
			f.push(t, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, olivia)),
				tip(t, "main", "blob-main-1", file("restricted")))
			f.tagPush(t, "v1.0.0", git.ZeroSHA, shaA)
		}, level: "restricted"},
		{name: "a push to main that changes them", push: func() {
			f.push(t, pushOf(f.website.ID, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}}, commit(shaB, olivia, shaA)),
				tip(t, "main", "blob-main-2", file("baseline")))
		}, level: "baseline"},
	}
	for _, step := range steps {
		step.push()
		var labels map[string]string
		if err := f.pool.QueryRow(context.Background(), "SELECT namespace_labels FROM environments WHERE repo_id = $1 AND deleted_at IS NULL",
			f.website.ID).Scan(&labels); err != nil {
			t.Fatalf("%s: reading release's labels: %v", step.name, err)
		}
		if got := labels["pod-security.kubernetes.io/enforce"]; got != step.level {
			t.Errorf("%s: release's enforce label = %q, want %q", step.name, got, step.level)
		}
	}
}

// pauseRelease pauses the environment of release, the one of no branch, as Olivia.
func (f *jobsFixture) pauseRelease(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	envs, err := f.c.Environments(ctx, f.website.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, env := range envs {
		if env.Branch != "" {
			continue
		}
		if _, err := f.c.PauseEnvironment(ctx, f.olivia, f.website.ID, env.ID); err != nil {
			t.Fatal(err)
		}
	}
}

// releaseFile delivers each v tag to release alone, which publishes the image of the tag's commit as the tag.
const releaseFile = `delivery:
  options:
    image:
      registry: registry.example.com/acme
  roots:
    image:
      api:
        source: registry.example.com/acme/api:${commit.short}
        repository: api
        tags: ["${tag}"]
        environments: [release]
  environments:
    release:
      tags: ["v*"]
`

// TestDeliveryStoreDeliversATag takes a tag's delivery through its claim, which plans its image under the tag's
// name, its ID token, which names the tag's ref, and its end, which leaves its environment in sync and says the tag;
// a redelivery delivers the tag again, and main that no longer names the environment tears it down.
func TestDeliveryStoreDeliversATag(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	olivia := person("Olivia", "olivia@example.com")
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}}, commit(shaA, olivia)),
		tip(t, "main", "blob-1", releaseFile))
	f.tagPush(t, "v1.0.0", git.ZeroSHA, shaA)
	d := f.claim(t)
	if d.Branch != "" || d.Tag != "v1.0.0" || d.Images == nil || len(d.Images.Roots) != 1 ||
		!slices.Equal(d.Images.Roots[0].Destinations, []string{"registry.example.com/acme/api:v1.0.0"}) ||
		d.Images.Roots[0].Source != "registry.example.com/acme/api:"+shaA[:7] {
		t.Fatalf("Claim() = %+v with %+v, want release's image of a published as v1.0.0", d, d.Images)
	}
	var token idtokens.Delivery
	if err := f.c.IssueDeliveryIDToken(ctx, d.RepoID, d.Number, "registry.example", 2, time.Now().Add(-time.Hour), func(issued idtokens.Delivery) (uuid.UUID, error) {
		token = issued
		return uuid.New(), nil
	}); err != nil || token.Ref != "refs/tags/v1.0.0" || token.Environment != "release" || token.SHA != shaA {
		t.Errorf("IssueDeliveryIDToken() = %+v, %v, want release's delivery of tag v1.0.0 at a", token, err)
	}
	f.publishTag(t, d)
	if e := f.state(t, d.EnvironmentID); e.Sync != code.Synced || e.Revision != shaA || e.Branch != "" || e.Tag != "v1.0.0" {
		t.Errorf("release once its image is published = %+v, want synced at a, of tag v1.0.0", e)
	}
	if ended := f.deliveryEnded(t); ended.Tag != "v1.0.0" || ended.Environment.Branch != "" || ended.State != "succeeded" {
		t.Errorf("delivery.ended = %+v, want the success of tag v1.0.0, of no branch", ended)
	}
	if again, err := f.c.Redeliver(ctx, f.olivia, f.website.ID, d.EnvironmentID); err != nil || again.Tag != "v1.0.0" || again.SHA != shaA {
		t.Errorf("Redeliver() = %+v, %v, want tag v1.0.0 at a again", again, err)
	}
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}}, commit(shaB, olivia, shaA)),
		tip(t, "main", "blob-2", "jobs: {}\n"))
	if got := f.deliveries(t, f.website.ID); !slices.Contains(got, "#3 release v1.0.0 teardown queued") {
		t.Errorf("deliveries once main names release no more = %q, want its teardown", got)
	}
}

// publishTag takes delivery d, of image root api alone, through the root's end and its own, which applies an empty
// render.
func (f *deliveryFixture) publishTag(t *testing.T, d deliverer.Delivery) {
	t.Helper()
	ctx := context.Background()
	if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	api := f.hold(t, d.ID)["api"]
	if started, err := f.d.StartRoot(ctx, api.ID); !started || err != nil {
		t.Fatalf("StartRoot(api) = %t, %v", started, err)
	}
	if err := f.d.EndRoot(ctx, api.ID, deliverer.RootSucceeded, ""); err != nil {
		t.Fatalf("EndRoot(api) = %v", err)
	}
	if why, err := f.d.JoinRenders(ctx, d.ID); why != "" || err != nil {
		t.Fatalf("JoinRenders() = %q, %v", why, err)
	}
	a, ok, err := f.d.TakeApply(ctx, d.ID, time.Now().Add(time.Hour))
	if err != nil || !ok {
		t.Fatalf("TakeApply() = %t, %v", ok, err)
	}
	if err := f.d.Record(ctx, deliverer.Outcome{Apply: a, Health: code.Healthy, State: code.DeliverySucceeded,
		Report: code.AnnotationInput{Status: code.AnnotationSuccessful, Summary: "Applied"}}); err != nil {
		t.Fatalf("Record() = %v", err)
	}
}

// deliveryEnded is the delivery of the newest delivery.ended event of website, whose environment says no field as
// null: one it lacks is absent, as the API's contract has it.
func (f *deliveryFixture) deliveryEnded(t *testing.T) webhooks.EventDelivery {
	t.Helper()
	var raw []byte
	var event webhooks.Event
	err := f.pool.QueryRow(context.Background(), "SELECT event FROM recent_events WHERE repo_id = $1 AND kind = 'delivery.ended' ORDER BY id DESC LIMIT 1",
		f.website.ID).Scan(&raw)
	if err == nil {
		err = json.Unmarshal(raw, &event)
	}
	if err != nil || event.Delivery == nil {
		t.Fatalf("delivery.ended = %s, %v", raw, err)
	}
	var fields struct {
		Delivery struct {
			Environment map[string]any `json:"environment"`
		} `json:"delivery"`
	}
	if err := json.Unmarshal(raw, &fields); err != nil {
		t.Fatal(err)
	}
	for k, v := range fields.Delivery.Environment {
		if v == nil {
			t.Errorf("delivery.ended's environment says %s as null, want it absent", k)
		}
	}
	return *event.Delivery
}
