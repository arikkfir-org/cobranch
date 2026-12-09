package deliverer_test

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
	plans "cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/runner"
	"cobranch.dev/internal/services/secrets"
)

// stateKeyID is the secret root network's environment names.
var stateKeyID = uuid.MustParse("0195d3c4-0000-7000-8000-0000000000e1")

// terraform is what a delivery runs of Terraform: roots network, whose environment names a secret, and dns, at
// commit b in workspace feature-x.
func terraform() *deliverer.Terraform {
	return &deliverer.Terraform{Image: "registry.example.com/tools:1", Command: "tofu", Workspace: "feature-x", Commit: strings.Repeat("b", 40),
		Roots: []plans.TerraformRoot{
			{Name: "network", Path: "infra/network", Vars: map[string]string{"region": "eu"},
				Env: map[string]code.EnvValue{"STATE_KEY": {SecretID: &stateKeyID}, "LOG": {Value: "debug"}}},
			{Name: "dns", Path: "infra/dns"}}}
}

// started is the one pod the world started, and the run its Terraform container got.
func started(t *testing.T, w *world) (deliverer.Render, plans.TerraformRun) {
	t.Helper()
	if len(w.started) != 1 || w.started[0].Terraform == nil {
		t.Fatalf("started %+v, want one pod that runs Terraform roots; events %q", w.started, w.events)
	}
	r := w.started[0]
	var run plans.TerraformRun
	if err := json.Unmarshal([]byte(r.Terraform.Env["COBRANCH_TERRAFORM"]), &run); err != nil {
		t.Fatalf("its run %q: %v", r.Terraform.Env["COBRANCH_TERRAFORM"], err)
	}
	return r, run
}

// TestDispatchTerraform starts a pod that runs a delivery's Terraform roots before its render, or alone where the
// environment renders nothing or a look plans them again, each root with its own environment, its secrets read and
// masked, reporting to the delivery's own URL.
func TestDispatchTerraform(t *testing.T) {
	tests := []dispatchTerraformCase{
		{name: "before the render", wantAction: plans.TerraformDeliver, wantSHA: strings.Repeat("a", 40), wantArgs: true,
			wantLimit: 70 * time.Minute},
		{name: "alone, for an environment that renders nothing", delivery: func(d *deliverer.Delivery) { d.Namespace = "" }, noCluster: true,
			wantAction: plans.TerraformDeliver, wantAlone: true, wantSHA: strings.Repeat("a", 40), wantUpload: deliveryURL + "/manifests",
			wantLimit: time.Hour},
		{name: "a look plans the commit the environment holds", delivery: func(d *deliverer.Delivery) { d.Kind = code.Resync }, noCluster: true,
			wantAction: plans.TerraformLook, wantAlone: true, wantSHA: strings.Repeat("b", 40), wantLimit: time.Hour},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, d := newWorld(), delivery()
			d.Terraform = terraform()
			if tt.delivery != nil {
				tt.delivery(&d)
			}
			w.queued, w.kubeconfigs[stateKeyID] = []deliverer.Delivery{d}, []byte("s3cret")
			if _, err := service(w, settings, tt.noCluster).Dispatch(context.Background()); err != nil {
				t.Fatal(err)
			}
			r, run := started(t, w)
			tt.check(t, r, run)
			if expires := w.tokens[d.ID]; !expires.Equal(now.Add(tt.wantLimit + 15*time.Minute)) {
				t.Errorf("token expires %s, want it to outlive the pod's %s", expires, tt.wantLimit)
			}
		})
	}
}

// TestDispatchTerraformSecrets fails a delivery whose Terraform roots name a secret its target can't have.
func TestDispatchTerraformSecrets(t *testing.T) {
	label := secrets.Label{ID: stateKeyID, Name: "state-key", Repo: "site"}
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "gone", err: &secrets.RefusedError{Label: label, Missing: true}, want: ", which a Terraform root of target preview names in its env, isn't there"},
		{name: "not the target's to read", err: &secrets.RefusedError{Label: label}, want: "failed: target preview may not read "},
		{name: "no secrets key", err: secrets.ErrNoSecretsKey, want: "failed: this installation has no secrets key to open its secrets with"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, d := newWorld(), delivery()
			d.Terraform, w.secretErr = terraform(), tt.err
			w.queued = []deliverer.Delivery{d}
			if _, err := service(w, settings, false).Dispatch(context.Background()); err != nil {
				t.Fatal(err)
			}
			if last := w.events[len(w.events)-1]; len(w.started) != 0 || !strings.HasPrefix(last, "failed: ") || !strings.Contains(last, tt.want) {
				t.Errorf("events = %q, want it failed with %q and no pod", w.events, tt.want)
			}
		})
	}
}

// TestFollowTerraform ends a look whose pod succeeded, fails a delivery whose Terraform roots failed, saying which
// and how, gives a pod that runs them their timeout, and records a delivery to an environment that renders nothing
// without opening a cluster.
func TestFollowTerraform(t *testing.T) {
	look := func(w *deliverer.Working) { w.Kind, w.Terraform = code.Resync, true }
	withRoots := func(w *deliverer.Working) { w.Terraform = true }
	terraformLog := func(w *world) {
		w.logs = map[string][]byte{"terraform": []byte("Planning.\ncobranch terraform: running: root network: planning failed: tofu plan exited 1\n")}
	}
	tests := []followCase{
		{name: "a look whose pod succeeded", working: look, pod: &runner.Pod{Outcome: runner.Succeeded},
			want: []string{"kept checkout log", "kept render log", "succeeded: ", "removed render pod"}},
		{name: "a look whose pod still runs", working: look, pod: &runner.Pod{}, want: nil},
		{name: "a look whose plan failed", working: look, pod: &runner.Pod{Outcome: runner.Failed, Reason: "container terraform exited 1"},
			world: terraformLog,
			want:  []string{"kept terraform log", "failed: Terraform failed: root network: planning failed: tofu plan exited 1", "removed render pod"}},
		{name: "Terraform roots that failed before the render", working: withRoots,
			pod: &runner.Pod{Outcome: runner.Failed, Reason: "container terraform exited 1: OOMKilled"}, world: func(w *world) { w.logs = nil },
			want: []string{"failed: Terraform failed: container terraform exited 1: OOMKilled", "removed render pod"}},
		{name: "a pod that runs Terraform roots within their timeout", working: func(w *deliverer.Working) {
			w.Terraform, w.StartedAt = true, now.Add(-50*time.Minute)
		}, pod: &runner.Pod{}, want: nil},
		{name: "a pod that ran past both timeouts", working: func(w *deliverer.Working) {
			w.Terraform, w.StartedAt = true, now.Add(-76*time.Minute)
		}, pod: &runner.Pod{}, want: []string{"kept checkout log", "kept render log", "failed: its pod timed out after 1h10m0s without running", "removed render pod"}},
		{name: "an environment that renders nothing", noCluster: true, taken: true, working: func(w *deliverer.Working) {
			w.Terraform, w.Rendered, w.Namespace = true, true, ""
		}, world: func(w *world) {
			for id, a := range w.applies {
				a.Namespace, a.Manifests, a.Inventory = "", nil, nil
				w.applies[id] = a
			}
		}, want: []string{"applying #7 until 09:02:00", `recorded succeeded, healthy: successful "Applied"`, "kept checkout log", "kept render log", "removed render pod"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, tt.run)
	}
}

// TestTeardownTerraform destroys an environment's Terraform roots in a pod once what its cluster held is gone: it
// starts the pod, looks again while it runs, and ends with it, Failed saying which root failed.
func TestTeardownTerraform(t *testing.T) {
	const cluster = `deleted 2 from website-x|released namespace website-x: true`
	tests := []struct {
		name      string
		world     func(*world, deliverer.Teardown) deliverer.Teardown
		noCluster bool
		started   time.Duration
		want      []string
	}{
		{name: "starts the pod once the cluster's objects are gone",
			want: []string{cluster, "prepared job namespace", "started render pod", "looking again at 09:00:15"}},
		{name: "not while objects remain", world: func(w *world, t deliverer.Teardown) deliverer.Teardown {
			w.remaining = []deliverer.Object{object("site")}
			return t
		}, want: []string{"deleted 2 from website-x", "looking again at 09:00:15"}},
		{name: "an environment that renders nothing", noCluster: true, world: func(_ *world, t deliverer.Teardown) deliverer.Teardown {
			t.Environment.Namespace, t.Inventory = "", nil
			return t
		}, want: []string{"prepared job namespace", "started render pod", "looking again at 09:00:15"}},
		{name: "a pod that runs", world: podOf(runner.Pod{}), want: []string{cluster, "looking again at 09:00:15"}},
		{name: "a pod that succeeded", world: podOf(runner.Pod{Outcome: runner.Succeeded}),
			want: []string{cluster, "kept checkout log", "kept render log", `teardown succeeded "", holding []`, "removed render pod"}},
		{name: "a pod that failed", world: func(w *world, t deliverer.Teardown) deliverer.Teardown {
			w.logs = map[string][]byte{"terraform": []byte("cobranch terraform: running: root dns: destroying: tofu destroy exited 1\n")}
			return podOf(runner.Pod{Outcome: runner.Failed, Reason: "container terraform exited 1"})(w, t)
		}, want: []string{cluster, "kept terraform log", `teardown failed "Terraform failed: root dns: destroying: tofu destroy exited 1", holding []`,
			"removed render pod"}},
		{name: "a pod that outlived its timeout", started: 76 * time.Minute, world: podOf(runner.Pod{}),
			want: []string{cluster, "kept checkout log", "kept render log",
				`teardown failed "destroying its Terraform roots timed out after 1h0m0s", holding []`, "removed render pod"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, _ := teardownWorld(nil, tt.started)
			for id, teardown := range w.teardowns {
				teardown.Terraform, teardown.Branch, teardown.OrgSlug, teardown.RepoSlug = terraform(), "feature/x", "acme", "site"
				if tt.world != nil {
					teardown = tt.world(w, teardown)
				}
				w.teardowns[id] = teardown
			}
			w.kubeconfigs[stateKeyID] = []byte("s3cret")
			if _, err := service(w, settings, tt.noCluster).Dispatch(context.Background()); err != nil {
				t.Fatalf("Dispatch() = %v", err)
			}
			var want []string
			for _, step := range slices.Concat([]string{"claimed #7 until 09:02:00", "deleting", "holding teardown #7 until 09:02:00"}, tt.want) {
				want = append(want, strings.Split(step, "|")...)
			}
			if got := trimmed(w.events); !slices.Equal(got, want) {
				t.Fatalf("events = %q, want %q", got, want)
			}
			if len(w.started) > 0 {
				checkDestroyPod(t, w)
			}
		})
	}
}

// checkDestroyPod holds the one pod the world started to what destroys the Terraform roots of commit b.
func checkDestroyPod(t *testing.T, w *world) {
	t.Helper()
	r, run := started(t, w)
	if run.Action != plans.TerraformDestroy || !r.Terraform.Alone || r.Env["COBRANCH_SHA"] != strings.Repeat("b", 40) ||
		r.Env["COBRANCH_GIT_URL"] != "http://git/acme/site.git" || r.Timeout != time.Hour || len(r.Args) != 0 ||
		r.Terraform.Env["COBRANCH_TERRAFORM_REPORT_URL"] != deliveryURL+"/terraform-roots" {
		t.Errorf("pod = %+v running %+v, want it to destroy the roots of commit b, alone", r, run)
	}
}

// podOf gives the teardown's organization the teardown's pod, standing as pod does.
func podOf(pod runner.Pod) func(*world, deliverer.Teardown) deliverer.Teardown {
	return func(w *world, t deliverer.Teardown) deliverer.Teardown {
		w.pods[t.OrgID] = map[uuid.UUID]runner.Pod{t.ID: pod}
		return t
	}
}

// deliveryURL is delivery #7 of acme/site at the REST API.
const deliveryURL = "http://rest/v1/orgs/acme/repos/site/deliveries/7"

// dispatchTerraformCase is a delivery with Terraform roots, and the pod Dispatch must start for it.
type dispatchTerraformCase struct {
	name       string
	delivery   func(*deliverer.Delivery)
	noCluster  bool
	wantAction plans.TerraformAction
	wantAlone  bool
	wantSHA    string
	wantUpload string
	wantArgs   bool
	wantLimit  time.Duration
}

// check holds the pod Dispatch started, and the run its Terraform container got, to the case.
func (tt dispatchTerraformCase) check(t *testing.T, r deliverer.Render, run plans.TerraformRun) {
	t.Helper()
	wantRoots := []plans.TerraformRunRoot{
		{Name: "network", Path: "infra/network", Vars: map[string]string{"region": "eu"}, Env: map[string]string{"STATE_KEY": "s3cret", "LOG": "debug"}},
		{Name: "dns", Path: "infra/dns"}}
	if run.Action != tt.wantAction || run.Command != "tofu" || run.Workspace != "feature-x" || len(run.Roots) != 2 ||
		!slices.EqualFunc(run.Roots, wantRoots, func(a, b plans.TerraformRunRoot) bool {
			return a.Name == b.Name && a.Path == b.Path && a.Vars["region"] == b.Vars["region"] && a.Env["STATE_KEY"] == b.Env["STATE_KEY"] &&
				a.Env["LOG"] == b.Env["LOG"]
		}) {
		t.Errorf("run = %+v, want %s of %+v", run, tt.wantAction, wantRoots)
	}
	pod := r.Terraform
	if pod.Image != "registry.example.com/tools:1" || pod.Alone != tt.wantAlone || pod.Env["COBRANCH_TERRAFORM_REPORT_URL"] != deliveryURL+"/terraform-roots" ||
		pod.Env["COBRANCH_TERRAFORM_UPLOAD_URL"] != tt.wantUpload || pod.Env["COBRANCH_ID_TOKEN_URL"] != deliveryURL+"/id-token" {
		t.Errorf("Terraform part = %+v, want alone %t, reporting to the delivery and asking it for ID tokens, uploading to %q", pod, tt.wantAlone, tt.wantUpload)
	}
	if r.Env["COBRANCH_SHA"] != tt.wantSHA || (r.Env["COBRANCH_UPLOAD_URL"] != "") != tt.wantArgs || (len(r.Args) > 0) != tt.wantArgs ||
		r.Env["COBRANCH_TERRAFORM"] != "" || r.Timeout != tt.wantLimit {
		t.Errorf("pod = args %q, env %v, timeout %s, want commit %s, rendering %t, within %s", r.Args, r.Env, r.Timeout, tt.wantSHA, tt.wantArgs, tt.wantLimit)
	}
	if !slices.Contains(r.MaskedValues, "s3cret") || !slices.Contains(r.MaskedValues, r.Env["COBRANCH_TOKEN"]) {
		t.Errorf("masked %q, want the secret and the token", r.MaskedValues)
	}
}
