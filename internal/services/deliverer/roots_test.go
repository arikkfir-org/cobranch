package deliverer_test

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/runner"
)

// graph is the roots of a delivery, as the tests name them: infra, which Terraform runs; crds, which depends on it;
// app, which depends on crds; and edge, a Terraform root that depends on nothing.
func graph() []deliverer.Root {
	return []deliverer.Root{
		{ID: uuid.MustParse("0195d3c4-0000-7000-8000-00000000a001"), Name: "infra", Terraform: true},
		{ID: uuid.MustParse("0195d3c4-0000-7000-8000-00000000a002"), Name: "crds", DependsOn: []string{"infra"}},
		{ID: uuid.MustParse("0195d3c4-0000-7000-8000-00000000a003"), Name: "app", DependsOn: []string{"crds"}},
		{ID: uuid.MustParse("0195d3c4-0000-7000-8000-00000000a004"), Name: "edge", Terraform: true},
	}
}

// rootsCase is a delivery's roots, as they stand and as their pods do, and what one pass of Follow does with them.
type rootsCase struct {
	name string
	// states and rendered are the roots' by name: waiting, and without a render, unless set. pods are their pods',
	// and startedAgo how long ago the running ones started.
	states     map[string]deliverer.RootState
	rendered   []string
	pods       map[string]runner.Pod
	startedAgo time.Duration
	kind       code.DeliveryKind
	// dry is whether the delivery is dry.
	dry   bool
	world func(*world)
	want  []string
}

// run follows the case's delivery once and checks what it did.
func (tt rootsCase) run(t *testing.T) {
	w, d, roots := newWorld(), delivery(), graph()
	d.Terraform = terraform()
	d.Terraform.Roots[0].Name, d.Terraform.Roots[1].Name = "infra", "edge"
	if tt.kind != "" {
		d.Kind = tt.kind
	}
	d.DryRun = tt.dry
	w.applied = []deliverer.Object{object("site")}
	w.pods[d.OrgID] = map[uuid.UUID]runner.Pod{}
	for i := range roots {
		r := &roots[i]
		r.State, r.Rendered, r.StartedAt = tt.states[r.Name], slices.Contains(tt.rendered, r.Name), now.Add(-tt.startedAgo)
		if pod, ok := tt.pods[r.Name]; ok {
			w.pods[d.OrgID][r.ID] = pod
		}
		if r.Rendered || r.State == deliverer.RootApplying {
			w.rootApplies[r.ID] = deliverer.RootApply{DeliveryID: d.ID, Manifests: []byte("kind: " + r.Name),
				Environment: deliverer.Environment{ID: d.EnvironmentID, OrgID: d.OrgID, Namespace: "website-x"}}
		}
	}
	hold(w, d, roots...)
	w.applies[d.ID] = deliverer.Apply{ID: d.ID, OrgID: d.OrgID, RepoID: d.RepoID, EnvironmentID: d.EnvironmentID, Number: 7,
		Kind: code.DeliverCommit, Target: "preview", SHA: d.SHA, Namespace: "website-x", Health: code.Healthy,
		Manifests: []byte("kind: crds, kind: app"), Rendered: true, Inventory: []deliverer.Object{object("site"), object("old")}}
	if tt.world != nil {
		tt.world(w)
	}
	if err := service(w, settings, false).Follow(context.Background()); err != nil {
		t.Fatalf("Follow() = %v", err)
	}
	got := trimmed(w.events)
	if len(got) < 2 || got[0] != "holding #7's roots until 09:02:00" || got[len(got)-1] != "let go of the roots held until 09:02:00" {
		t.Fatalf("events = %q, want it to hold the delivery's roots, and let go of them", got)
	}
	if got = got[1 : len(got)-1]; !slices.Equal(got, tt.want) {
		t.Errorf("events = %q, want %q", got, tt.want)
	}
}

// The states of a root, as the cases below write them.
const (
	waiting, running, rootApplying = deliverer.RootWaiting, deliverer.RootRunning, deliverer.RootApplying
	succeeded, failed, skipped     = deliverer.RootSucceeded, deliverer.RootFailed, deliverer.RootSkipped
)

// done and broke are a root's pod that succeeded and one that failed, and keptLogs what archiving a pod's logs records.
var (
	done     = runner.Pod{Outcome: runner.Succeeded}
	broke    = runner.Pod{Outcome: runner.Failed, Reason: "container render exited 1"}
	keptLogs = []string{"kept checkout log", "kept render log"}
)

// rootsThatRun are the cases of TestFollowRoots in which roots start, wait and apply.
func rootsThatRun() []rootsCase {
	return []rootsCase{
		{name: "the roots that depend on nothing start at once",
			want: []string{"root infra running", "started render pod", "root edge running", "started render pod"}},
		{name: "a root another controller started is left to it", world: func(w *world) { w.startedElsewhere = []string{"infra"} },
			want: []string{"root edge running", "started render pod"}},
		{name: "a root waits while one it depends on runs", states: map[string]deliverer.RootState{"infra": running, "edge": running},
			pods: map[string]runner.Pod{"infra": {}, "edge": {}}, want: nil},
		{name: "a Terraform root whose pod succeeded lets the next start",
			states: map[string]deliverer.RootState{"infra": running, "edge": running}, pods: map[string]runner.Pod{"infra": done, "edge": {}},
			want: slices.Concat(keptLogs, []string{"root infra succeeded: ", "removed render pod", "root crds running", "started render pod"})},
		{name: "a Kubernetes root is applied once its render is in",
			states: map[string]deliverer.RootState{"infra": succeeded, "edge": succeeded, "crds": running}, rendered: []string{"crds"},
			pods: map[string]runner.Pod{"crds": done},
			want: slices.Concat([]string{"applying root crds until 09:02:00", "prepared namespace website-x", `applied "kind: crds" to website-x`},
				keptLogs, []string{`recorded root crds succeeded, holding ["ConfigMap/site:unknown@crds"]: `, "removed render pod", "root app running",
					"started render pod"})},
		{name: "a dry delivery's Kubernetes root applies nothing",
			states: map[string]deliverer.RootState{"infra": succeeded, "edge": succeeded, "crds": running}, rendered: []string{"crds"},
			pods: map[string]runner.Pod{"crds": done}, dry: true,
			want: slices.Concat([]string{"applying root crds until 09:02:00"}, keptLogs,
				[]string{"recorded root crds succeeded, holding []: ", "removed render pod", "root app running", "started render pod"})},
		{name: "an apply a controller left is applied again",
			states: map[string]deliverer.RootState{"infra": succeeded, "edge": succeeded, "crds": rootApplying},
			want: slices.Concat([]string{"applying root crds until 09:02:00", "prepared namespace website-x", `applied "kind: crds" to website-x`},
				keptLogs, []string{`recorded root crds succeeded, holding ["ConfigMap/site:unknown@crds"]: `, "removed render pod", "root app running",
					"started render pod"})},
	}
}

// rootsThatFail are the cases of TestFollowRoots in which a root fails, or can't start.
func rootsThatFail() []rootsCase {
	return []rootsCase{
		{name: "a render the cluster refuses fails its root, keeping what it applied, and skips those after it",
			states: map[string]deliverer.RootState{"infra": succeeded, "edge": running, "crds": running}, rendered: []string{"crds"},
			pods: map[string]runner.Pod{"crds": done, "edge": {}},
			world: func(w *world) {
				w.applyErr = fmt.Errorf("%w: ConfigMap/site: field is immutable", deliverer.ErrRefused)
			},
			want: slices.Concat([]string{"applying root crds until 09:02:00", "prepared namespace website-x", `applied "kind: crds" to website-x`},
				keptLogs, []string{`recorded root crds failed, holding ["ConfigMap/site:unknown@crds"]: the cluster refused the render: ConfigMap/site: field is immutable`,
					"removed render pod", "root app skipped: it depends on root crds, which didn't succeed"})},
		{name: "a pod that ended without a render fails its root", states: map[string]deliverer.RootState{"infra": succeeded, "edge": running, "crds": running},
			pods: map[string]runner.Pod{"crds": done, "edge": {}},
			want: slices.Concat(keptLogs, []string{"root crds failed: its pod ended without uploading a render", "removed render pod",
				"root app skipped: it depends on root crds, which didn't succeed"})},
		{name: "a pod that failed fails its root with what it last wrote, while the others go on",
			states: map[string]deliverer.RootState{"infra": running, "edge": running}, pods: map[string]runner.Pod{"infra": broke, "edge": {}},
			world: func(w *world) { w.logs = map[string][]byte{"render": []byte("cobranch render: rendering: no chart\n")} },
			want: []string{"kept render log", "root infra failed: rendering failed: rendering: no chart", "removed render pod",
				"root crds skipped: it depends on root infra, which didn't succeed", "root app skipped: it depends on root crds, which didn't succeed"}},
		{name: "a Terraform pod that failed fails its root with the last it wrote, without its colours or the blank lines after",
			states: map[string]deliverer.RootState{"infra": running, "edge": running},
			pods:   map[string]runner.Pod{"infra": {Outcome: runner.Failed, Reason: "container terraform exited 1"}, "edge": {}},
			world: func(w *world) {
				w.logs = map[string][]byte{"terraform": []byte("\x1b[31m│\x1b[0m \x1b[1m\x1b[31mError: \x1b[0mdenied\n" +
					"cobranch terraform: running: root infra: planning failed: terraform plan exited 1: denied\n\x1b[0m\n \n")}
			},
			want: []string{"kept terraform log", "root infra failed: Terraform failed: root infra: planning failed: terraform plan exited 1: denied", "removed render pod",
				"root crds skipped: it depends on root infra, which didn't succeed", "root app skipped: it depends on root crds, which didn't succeed"}},
		{name: "a pod that vanished fails its root", states: map[string]deliverer.RootState{"infra": running, "edge": running}, startedAgo: 2 * time.Minute,
			pods: map[string]runner.Pod{"edge": {}},
			want: []string{"root infra failed: its pod vanished", "root crds skipped: it depends on root infra, which didn't succeed",
				"root app skipped: it depends on root crds, which didn't succeed"}},
		{name: "a pod the cluster can't schedule says so, and its root goes on waiting for it",
			states: map[string]deliverer.RootState{"infra": succeeded, "edge": succeeded, "crds": running}, startedAgo: time.Minute,
			pods: map[string]runner.Pod{"crds": {Wait: &jobs.PodWait{Reason: jobs.PodUnscheduled, Message: "0/3 nodes are available"}}},
			want: []string{"root crds's pod waits, stalled false: The cluster has no node for its pod (0/3 nodes are available)"}},
		{name: "a pod not seen yet is given time", states: map[string]deliverer.RootState{"infra": running, "edge": running},
			startedAgo: 30 * time.Second, want: nil},
		{name: "a pod that outlived its timeout fails its root", states: map[string]deliverer.RootState{"infra": succeeded, "edge": succeeded, "crds": running},
			startedAgo: 16 * time.Minute, pods: map[string]runner.Pod{"crds": {}},
			want: slices.Concat(keptLogs, []string{"root crds failed: its pod timed out after 10m0s without running", "removed render pod",
				"root app skipped: it depends on root crds, which didn't succeed", "failed: root crds: its pod timed out after 10m0s without running; didn't run: app"})},
		{name: "a Terraform root's pod has Terraform's timeout", states: map[string]deliverer.RootState{"infra": running, "edge": succeeded},
			startedAgo: 16 * time.Minute, pods: map[string]runner.Pod{"infra": {}}, want: nil},
		{name: "no room in the quota leaves the root waiting", world: func(w *world) { w.startErr = fmt.Errorf("pod: %w", runner.ErrNoRoom) },
			want: []string{"root infra running", "root infra waiting again", "root edge running", "root edge waiting again"}},
	}
}

// rootsThatEnded are the cases of TestFollowRoots in which every root ended.
func rootsThatEnded() []rootsCase {
	return []rootsCase{
		{name: "a pod the cluster refuses fails its root", states: map[string]deliverer.RootState{"edge": succeeded},
			world: func(w *world) { w.startErr = fmt.Errorf("%w: bad image", runner.ErrRefused) },
			want: []string{"root infra running", "root infra failed: the cluster refused its pod: bad image", "root crds skipped: it depends on root infra, which didn't succeed",
				"root app skipped: it depends on root crds, which didn't succeed",
				"failed: root infra: the cluster refused its pod: bad image; didn't run: crds, app"}},
		{name: "every root succeeded: the delivery applies as a whole and prunes",
			states: map[string]deliverer.RootState{"infra": succeeded, "edge": succeeded, "crds": succeeded, "app": succeeded},
			want: slices.Concat([]string{"joined the roots' renders", "applying #7 until 09:02:00", "prepared namespace website-x",
				`applied "kind: crds, kind: app" to website-x`, "pruned 2 against 1", `recorded succeeded, healthy: successful "Healthy"`}, keptLogs,
				[]string{"removed render pod"})},
		{name: "renders too large together fail the delivery",
			states: map[string]deliverer.RootState{"infra": succeeded, "edge": succeeded, "crds": succeeded, "app": succeeded},
			world:  func(w *world) { w.joinWhy = "the render is larger than 16 MiB" },
			want:   []string{"joined the roots' renders", "failed: the render is larger than 16 MiB"}},
		{name: "a look whose roots all succeeded ends", kind: code.Resync,
			states: map[string]deliverer.RootState{"infra": succeeded, "edge": succeeded, "crds": succeeded, "app": succeeded},
			want:   []string{"succeeded: "}},
		{name: "roots that failed end the delivery, naming each and those skipped",
			states: map[string]deliverer.RootState{"infra": failed, "edge": failed, "crds": skipped, "app": skipped},
			world: func(w *world) {
				w.held[w.working[0].ID].Roots[0].Reason, w.held[w.working[0].ID].Roots[3].Reason = "Terraform failed: plan exited 1", "its pod vanished"
			},
			want: []string{"failed: root infra: Terraform failed: plan exited 1; root edge: its pod vanished; didn't run: crds, app"}},
	}
}

// TestFollowRoots runs a delivery's roots as their dependencies allow: it starts each root whose dependencies all
// succeeded, at once where nothing stands between them, applies a Kubernetes root's render as it comes in, skips the
// roots that depend on one that failed while the others go on, and ends the delivery once every root ended.
func TestFollowRoots(t *testing.T) {
	for _, tt := range slices.Concat(rootsThatRun(), rootsThatFail(), rootsThatEnded()) {
		t.Run(tt.name, func(t *testing.T) {
			if tt.states == nil {
				tt.states = map[string]deliverer.RootState{}
			}
			for _, name := range []string{"infra", "crds", "app", "edge"} {
				if _, set := tt.states[name]; !set {
					tt.states[name] = waiting
				}
			}
			tt.run(t)
		})
	}
}

// TestRootRenders starts `cobranch render` for one root of the delivery's target, namespace and commit, once the
// cluster answers, uploading that root's render with a token of its own that outlives the render's timeout; the one
// root of a target that lists none renders every root.
func TestRootRenders(t *testing.T) {
	tests := []struct {
		name       string
		root       deliverer.Root
		wantArgs   []string
		wantUpload string
	}{
		{name: "a named root", root: deliverer.Root{ID: uuid.New(), Name: "crds"}, wantArgs: []string{"--root", "crds"},
			wantUpload: "http://rest/v1/orgs/acme/repos/site/deliveries/7/manifests?root=crds"},
		{name: "every root of a target that lists none", root: everyRoot(),
			wantUpload: "http://rest/v1/orgs/acme/repos/site/deliveries/7/manifests?root=%2A"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, d := newWorld(), delivery()
			hold(w, d, tt.root)
			if err := service(w, settings, false).Follow(context.Background()); err != nil {
				t.Fatal(err)
			}
			if len(w.started) != 1 {
				t.Fatalf("started %d pods, want one; events %q", len(w.started), w.events)
			}
			checkRenderPod(t, w, d, tt.root, tt.wantArgs, tt.wantUpload)
		})
	}
}

// checkRenderPod checks that the one pod w started renders root of delivery d: `cobranch render` with rootArgs after
// the delivery's own, uploading to wantUpload with a token of its own that outlives the render's timeout.
func checkRenderPod(t *testing.T, w *world, d deliverer.Delivery, root deliverer.Root, rootArgs []string, wantUpload string) {
	t.Helper()
	r := w.started[0]
	wantArgs := append([]string{"render", "--target", "preview", "--namespace", "website-x", "--branch", "feature/x", "--commit", d.SHA,
		"--repository", "site", "--organization", "acme"}, rootArgs...)
	if !slices.Equal(r.Args, wantArgs) || r.ID != root.ID || r.OrgID != d.OrgID || r.Terraform != nil {
		t.Errorf("pod %s = args %q, want the root's, %s, with %q", r.ID, r.Args, root.ID, wantArgs)
	}
	token := r.Env["COBRANCH_TOKEN"]
	if !strings.HasPrefix(token, "cbd_") || !slices.Equal(r.MaskedValues, []string{token}) {
		t.Errorf("token %q masked as %q, want a delivery token, masked", token, r.MaskedValues)
	}
	for k, v := range map[string]string{"COBRANCH_SHA": d.SHA, "COBRANCH_GIT_URL": "http://git/acme/site.git", "COBRANCH_UPLOAD_URL": wantUpload} {
		if r.Env[k] != v {
			t.Errorf("%s = %q, want %q", k, r.Env[k], v)
		}
	}
	if got, want := w.tokens[d.ID], now.Add(25*time.Minute); !got.Equal(want) || r.Timeout != 10*time.Minute {
		t.Errorf("token expires %s with a timeout of %s, want %s and 10m", got, r.Timeout, want)
	}
}
