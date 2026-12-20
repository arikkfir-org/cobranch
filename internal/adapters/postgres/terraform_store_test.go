package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/idtokens"
	"cobranch.dev/internal/services/repos"
)

// terraformFile declares Terraform roots alone, dns after network, for an environment of main, infra, and one of
// each feature branch.
const terraformFile = `delivery:
  options:
    terraform:
      image: registry.example.com/tools:1
      driftInterval: 1h
  roots:
    terraform:
      dns:
        path: infra/dns
        dependsOn: [network]
      network:
        path: infra/network
        vars:
          region: eu
          name: ${environment}
  environments:
    infra:
      branches: [main]
    previews:
      branches: ["feature/**"]
`

// pushTerraform has Olivia push main with terraformFile, which queues delivery #1 to infra, and answers infra.
func (f *deliveryFixture) pushTerraform(t *testing.T) code.Environment {
	t.Helper()
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", terraformFile))
	envs, err := f.c.Environments(context.Background(), f.website.ID, "")
	if err != nil || len(envs) != 1 || envs[0].Namespace != "" {
		t.Fatalf("Environments() = %+v, %v, want infra alone, without a namespace", envs, err)
	}
	return envs[0]
}

// report has the delivery's pod report one of its Terraform roots, which must be kept.
func (f *deliveryFixture) report(t *testing.T, d deliverer.Delivery, name string, state code.TerraformRootState) {
	t.Helper()
	if err := f.c.ReportTerraformRoot(context.Background(), d.ID, code.TerraformRootReport{Name: name, State: state}); err != nil {
		t.Fatalf("ReportTerraformRoot(%s, %s) = %v", name, state, err)
	}
}

// applyTerraform takes the queued delivery that waited longest through a pod that applied its Terraform roots and
// uploaded an empty render, to its end, and answers it.
func (f *deliveryFixture) applyTerraform(t *testing.T) deliverer.Delivery {
	t.Helper()
	d := f.claim(t)
	if marked, err := f.d.MarkRendering(context.Background(), d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	f.endTerraform(t, d)
	return d
}

// endTerraform takes delivery d, whose pod runs, through a pod that applied its Terraform roots and uploaded an empty render,
// to its end.
func (f *deliveryFixture) endTerraform(t *testing.T, d deliverer.Delivery) {
	t.Helper()
	ctx := context.Background()
	f.report(t, d, "network", code.TerraformApplied)
	if err := f.c.KeepRender(ctx, d.ID, "", []byte{}); err != nil {
		t.Fatalf("KeepRender() of an empty render = %v", err)
	}
	a, ok, err := f.d.TakeApply(ctx, d.ID, time.Now().Add(time.Hour))
	if err != nil || !ok || !a.Rendered || a.Namespace != d.Namespace {
		t.Fatalf("TakeApply() = %+v, %t, %v, want its empty render", a, ok, err)
	}
	if err := f.d.Record(ctx, deliverer.Outcome{Apply: a, Health: code.Healthy, State: code.DeliverySucceeded,
		Report: code.AnnotationInput{Status: code.AnnotationSuccessful, Summary: "Applied"}}); err != nil {
		t.Fatalf("Record() = %v", err)
	}
}

// TestDeliveryStorePlansTerraform has a claim plan what a commit's delivery runs of Terraform, each root after those
// it depends on, and keeps what its pod reports of each, refusing a root it doesn't run.
func TestDeliveryStorePlansTerraform(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	infra := f.pushTerraform(t)
	d := f.claim(t)
	tf := d.Terraform
	if tf == nil || tf.Image != "registry.example.com/tools:1" || tf.Command != "terraform" || tf.Workspace != "default" || tf.Commit != shaA ||
		len(tf.Roots) != 2 || tf.Roots[0].Name != "network" || tf.Roots[0].Path != "infra/network" || tf.Roots[0].Vars["name"] != "infra" ||
		tf.Roots[1].Name != "dns" || !slices.Equal(tf.Roots[1].DependsOn, []string{"network"}) || d.Namespace != "" || d.EnvironmentID != infra.ID {
		t.Fatalf("Claim() = %+v with %+v, want infra's two roots at a in the default workspace", d, tf)
	}
	if planned := f.plannedRoots(t, d.ID); !slices.Equal(planned, []string{"network", "dns after network"}) {
		t.Fatalf("Claim() planned roots %v, want network, then dns after it", planned)
	}
	planned := code.TerraformRootReport{Name: "network", State: code.TerraformPlanned, AddCount: 1, ChangeCount: 2,
		Resources: []code.TerraformResource{{Address: "example_network.this", Actions: []string{"create"}, Attributes: []string{"name"}}}}
	if err := f.c.ReportTerraformRoot(ctx, d.ID, planned); err != nil {
		t.Fatalf("ReportTerraformRoot() = %v", err)
	}
	f.report(t, d, "dns", code.TerraformUnchanged)
	f.report(t, d, "network", code.TerraformApplying)
	if err := f.c.ReportTerraformRoot(ctx, d.ID, code.TerraformRootReport{Name: "keycloak", State: code.TerraformPlanned}); !errors.Is(err, code.ErrNotRunningTerraform) {
		t.Errorf("ReportTerraformRoot() of a root it doesn't run = %v, want %v", err, code.ErrNotRunningTerraform)
	}
	reports, err := f.c.TerraformRoots(ctx, d.ID)
	if err != nil || len(reports) != 2 || reports[0].Name != "network" || reports[0].State != code.TerraformApplying || reports[0].ReportedAt.IsZero() ||
		reports[0].Resources == nil || len(reports[0].Resources) != 0 || reports[1].Name != "dns" || reports[1].State != code.TerraformUnchanged {
		t.Fatalf("TerraformRoots() = %+v, %v, want network applying, then dns unchanged", reports, err)
	}
	if e := f.state(t, infra.ID); e.State != code.Drift {
		t.Errorf("infra while it is delivered = %+v, want drift", e)
	}
}

// TestDeliveryStoreTerraformFailures tries a delivery again when its Terraform roots failed before any began to
// apply, and puts its environment in error at once when one failed after it began: part of it may have changed.
func TestDeliveryStoreTerraformFailures(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		states    []code.TerraformRootState
		wantState code.State
		wantRetry bool
	}{
		{name: "a plan that failed", states: []code.TerraformRootState{code.TerraformFailed}, wantState: code.Drift, wantRetry: true},
		{name: "nothing reported", wantState: code.Drift, wantRetry: true},
		{name: "an apply that failed", states: []code.TerraformRootState{code.TerraformPlanned, code.TerraformApplying, code.TerraformFailed},
			wantState: code.InError},
		{name: "a pod that died while it applied", states: []code.TerraformRootState{code.TerraformPlanned, code.TerraformApplying},
			wantState: code.InError},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newDeliveryFixture(t)
			infra := f.pushTerraform(t)
			d := f.claim(t)
			for _, state := range tt.states {
				f.report(t, d, "network", state)
			}
			if finished, err := f.d.Finish(context.Background(), d.ID, code.DeliveryFailed, "Terraform failed: root network"); !finished || err != nil {
				t.Fatalf("Finish() = %t, %v", finished, err)
			}
			e := f.wantState(t, infra.ID, tt.wantState, "after its delivery failed")
			if (e.RetryAt != nil) != tt.wantRetry || e.FailureReason != "Terraform failed: root network" {
				t.Errorf("infra = %+v, want a retry due: %t, and why it failed", e, tt.wantRetry)
			}
			if err := f.c.ReportTerraformRoot(context.Background(), d.ID, code.TerraformRootReport{Name: "network", State: code.TerraformApplied}); !errors.Is(err, code.ErrNotRunningTerraform) {
				t.Errorf("ReportTerraformRoot() for a delivery that ended = %v, want %v", err, code.ErrNotRunningTerraform)
			}
		})
	}
}

// TestDeliveryStoreLooksAtTerraform delivers an environment of Terraform roots alone, which has no cluster to be
// compared with, and has the schedule queue a look at its roots once their drift interval passed: a resync that
// plans them at the commit the environment holds, turns it drift when its plan holds changes, and leaves it in sync.
func TestDeliveryStoreLooksAtTerraform(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	infra := f.pushTerraform(t)
	f.applyTerraform(t)
	if e := f.state(t, infra.ID); e.State != code.InSync || e.Revision != shaA {
		t.Fatalf("infra after its delivery = %+v, want it in sync at a", e)
	}
	f.scheduleNothing(t, time.Nanosecond, "infra has no cluster to compare, and its roots were planned just now")
	exec(ctx, t, f.pool, "UPDATE environments SET terraform_observed_at = now() - interval '2 hours' WHERE id = $1", infra.ID)
	if n, observations := f.schedule(t, 24*time.Hour); n != 1 || len(observations) != 0 {
		t.Fatalf("Schedule() = %d, %+v, want a look at infra's roots, an hour after the last as its file says", n, observations)
	}
	f.scheduleNothing(t, time.Nanosecond, "the look is queued")
	look := f.claim(t)
	if look.Kind != code.Resync || look.Terraform == nil || look.Terraform.Commit != shaA || len(look.Terraform.Roots) != 2 {
		t.Fatalf("Claim() = %+v with %+v, want a look at a's roots", look, look.Terraform)
	}
	queued, err := f.c.Delivery(ctx, repo, look.Number)
	if err != nil || queued.Trigger != code.TriggeredBySchedule || queued.SHA != shaA {
		t.Fatalf("Delivery(#%d) = %+v, %v, want the schedule's, at a", look.Number, queued, err)
	}
	if marked, err := f.d.MarkRendering(ctx, look.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	working, err := f.d.Working(ctx)
	if err != nil || len(working) != 1 || !working[0].Terraform || working[0].Kind != code.Resync || working[0].Namespace != "" {
		t.Fatalf("Working() = %+v, %v, want the look, which runs Terraform roots", working, err)
	}
	if _, ok, err := f.d.TakeApply(ctx, look.ID, time.Now().Add(time.Hour)); ok || err != nil {
		t.Errorf("TakeApply() of a look = %t, %v, want false: it applies nothing", ok, err)
	}
	f.report(t, look, "dns", code.TerraformUnchanged)
	f.wantState(t, infra.ID, code.InSync, "while a look finds nothing changed")
	f.report(t, look, "network", code.TerraformPlanned)
	f.wantState(t, infra.ID, code.Drift, "once a look's plan holds changes")
	if finished, err := f.d.Finish(ctx, look.ID, code.DeliverySucceeded, ""); !finished || err != nil {
		t.Fatalf("Finish() = %t, %v", finished, err)
	}
	f.wantState(t, infra.ID, code.Drift, "after a look that found drift")
	if n, observations := f.schedule(t, 24*time.Hour); n != 1 || len(observations) != 0 {
		t.Fatalf("Schedule() = %d, %+v, want the delivery that applies what drifted", n, observations)
	}
	applied := f.applyTerraform(t)
	if d, err := f.c.Delivery(ctx, repo, applied.Number); err != nil || d.Kind != code.DeliverCommit || d.Trigger != code.TriggeredByDrift || d.SHA != shaA {
		t.Errorf("Delivery(#%d) = %+v, %v, want a delivery of a that found drift queued", applied.Number, d, err)
	}
	f.wantState(t, infra.ID, code.InSync, "after the delivery applied what drifted")
	f.scheduleNothing(t, 24*time.Hour, "its roots were planned just now")
}

// TestDeliveryStoreLooksAndFindsNothing ends a look whose plans hold no changes with its environment in sync.
func TestDeliveryStoreLooksAndFindsNothing(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	infra := f.pushTerraform(t)
	f.applyTerraform(t)
	exec(ctx, t, f.pool, "UPDATE environments SET terraform_observed_at = now() - interval '2 hours' WHERE id = $1", infra.ID)
	if n, _ := f.schedule(t, 24*time.Hour); n != 1 {
		t.Fatalf("Schedule() = %d, want a look at infra's roots", n)
	}
	look := f.claim(t)
	if marked, err := f.d.MarkRendering(ctx, look.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	f.report(t, look, "network", code.TerraformUnchanged)
	f.report(t, look, "dns", code.TerraformUnchanged)
	if finished, err := f.d.Finish(ctx, look.ID, code.DeliverySucceeded, ""); !finished || err != nil {
		t.Fatalf("Finish() = %t, %v", finished, err)
	}
	f.wantState(t, infra.ID, code.InSync, "after a look that found nothing")
	f.scheduleNothing(t, 24*time.Hour, "its roots were planned just now")
}

// TestDeliveryStoreKeepsARunningApply leaves a delivery whose pod runs Terraform roots to end when a newer push
// queues the next, which no controller claims until it does: cancelling it would stop an apply midway.
func TestDeliveryStoreKeepsARunningApply(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	infra := f.pushTerraform(t)
	first := f.claim(t)
	if marked, err := f.d.MarkRendering(ctx, first.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	f.report(t, first, "network", code.TerraformApplying)
	f.push(t, pushOf(repo, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}},
		commit(shaB, person("Olivia", "olivia@example.com"), shaA)), tip(t, "main", "blob-1", terraformFile))
	if d, err := f.c.Delivery(ctx, repo, first.Number); err != nil || d.State != code.DeliveryRendering {
		t.Fatalf("Delivery(#%d) after a newer push = %+v, %v, want it still running its Terraform roots", first.Number, d, err)
	}
	if d, ok, err := f.d.Claim(ctx, time.Now().Add(time.Minute)); ok || err != nil {
		t.Fatalf("Claim() while the first applies = %+v, %t, %v, want none", d, ok, err)
	}
	f.endTerraform(t, first)
	second := f.claim(t)
	if second.Terraform == nil || second.Terraform.Commit != shaB || second.EnvironmentID != infra.ID {
		t.Errorf("Claim() once the first ended = %+v with %+v, want infra's delivery of b", second, second.Terraform)
	}
}

// TestDeliveryStoreFailedDestroy puts an environment whose teardown's destroy failed midway in error, which no
// schedule tears down again until a member redelivers it.
func TestDeliveryStoreFailedDestroy(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	f.pushTerraform(t)
	f.applyTerraform(t)
	f.push(t, pushOf(repo, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/feature/login", Old: git.ZeroSHA, New: shaB}},
		commit(shaB, person("Olivia", "olivia@example.com"), shaA)), tip(t, "feature/login", "blob-1", terraformFile))
	delivered := f.claim(t)
	f.report(t, delivered, "network", code.TerraformApplying)
	if finished, err := f.d.Finish(ctx, delivered.ID, code.DeliveryFailed, "Terraform failed: root network: applying: exit 1"); !finished || err != nil {
		t.Fatalf("Finish() = %t, %v", finished, err)
	}
	f.push(t, pushOf(repo, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/feature/login", Old: shaB, New: git.ZeroSHA}}))
	d := f.claim(t)
	if marked, err := f.d.MarkDeleting(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkDeleting() = %t, %v", marked, err)
	}
	td, ok, err := f.d.TakeTeardown(ctx, d.ID, time.Now().Add(time.Hour))
	if err != nil || !ok {
		t.Fatalf("TakeTeardown() = %t, %v", ok, err)
	}
	f.report(t, d, "network", code.TerraformDestroying)
	f.report(t, d, "network", code.TerraformFailed)
	if err := f.d.EndTeardown(ctx, td, nil, code.DeliveryFailed, "Terraform failed: root network: destroying: exit 1"); err != nil {
		t.Fatalf("EndTeardown() = %v", err)
	}
	preview := f.wantState(t, d.EnvironmentID, code.InError, "after its destroy failed midway")
	if preview.FailureReason != "Terraform failed: root network: destroying: exit 1" {
		t.Errorf("the preview's failure reason = %q, want the destroy's", preview.FailureReason)
	}
	exec(ctx, t, f.pool, "UPDATE environments SET observed_at = now() - interval '2 hours' WHERE id = $1", d.EnvironmentID)
	f.scheduleNothing(t, time.Nanosecond, "a destroy that failed midway waits for a member")
	again, err := f.c.Redeliver(ctx, f.olivia, repo, d.EnvironmentID)
	if err != nil || again.Kind != code.Teardown || again.Trigger != code.TriggeredByRedeliver {
		t.Fatalf("Redeliver() = %+v, %v, want the preview's teardown again", again, err)
	}
}

// TestDeliveryStoreTearsDownTerraform hands a teardown what the environment's last delivery ran of Terraform, for its
// pod to destroy at that commit in the branch's workspace, and keeps that pod's reports.
func TestDeliveryStoreTearsDownTerraform(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	f.pushTerraform(t)
	f.applyTerraform(t)
	f.push(t, pushOf(repo, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/feature/login", Old: git.ZeroSHA, New: shaB}},
		commit(shaB, person("Olivia", "olivia@example.com"), shaA)), tip(t, "feature/login", "blob-1", terraformFile))
	delivered := f.claim(t)
	if tf := delivered.Terraform; tf == nil || tf.Workspace != "feature-login" || len(tf.Roots) != 2 || tf.Roots[0].Vars["name"] != "previews" {
		t.Fatalf("Claim() = %+v with %+v, want the preview's roots in its branch's workspace", delivered, delivered.Terraform)
	}
	f.report(t, delivered, "network", code.TerraformApplying)
	if finished, err := f.d.Finish(ctx, delivered.ID, code.DeliveryFailed, "Terraform failed: root network: applying: exit 1"); !finished || err != nil {
		t.Fatalf("Finish() = %t, %v", finished, err)
	}
	f.push(t, pushOf(repo, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/feature/login", Old: shaB, New: git.ZeroSHA}}))
	d := f.claim(t)
	if d.Kind != code.Teardown {
		t.Fatalf("Claim() = %+v, want the preview's teardown", d)
	}
	if marked, err := f.d.MarkDeleting(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkDeleting() = %t, %v", marked, err)
	}
	td, ok, err := f.d.TakeTeardown(ctx, d.ID, time.Now().Add(time.Hour))
	if err != nil || !ok {
		t.Fatalf("TakeTeardown() = %t, %v", ok, err)
	}
	tf := td.Terraform
	if tf == nil || tf.Commit != shaB || tf.Workspace != "feature-login" || len(tf.Roots) != 2 || td.Branch != "feature/login" || td.OrgSlug != "acme" ||
		td.RepoSlug != "website" {
		t.Fatalf("TakeTeardown() = %+v with %+v, want what the preview's delivery of b ran", td, tf)
	}
	if len(td.Roots) != 2 || td.Roots[0].Name != "dns" || td.Roots[1].Name != "network" || !td.Roots[0].Terraform || !td.Roots[1].Terraform ||
		td.Roots[0].State != deliverer.RootWaiting {
		t.Fatalf("TakeTeardown() planned %+v, want dns, which depends on network, before it", td.Roots)
	}
	f.token(t, d.ID, time.Now().Add(time.Hour))
	for _, state := range []code.TerraformRootState{code.TerraformDestroying, code.TerraformDestroyed} {
		f.report(t, d, "network", state)
	}
	reports, err := f.c.TerraformRoots(ctx, d.ID)
	if err != nil || len(reports) != 1 || reports[0].State != code.TerraformDestroyed {
		t.Errorf("TerraformRoots() = %+v, %v, want network destroyed", reports, err)
	}
	if err := f.d.EndTeardown(ctx, td, nil, code.DeliverySucceeded, ""); err != nil {
		t.Fatalf("EndTeardown() = %v", err)
	}
	envs, err := f.c.Environments(ctx, repo, "")
	if err != nil || !slices.ContainsFunc(envs, func(e code.Environment) bool { return e.Target.DisplayName == "infra" }) || len(envs) != 1 {
		t.Errorf("Environments() = %+v, %v, want infra alone", envs, err)
	}
}

// TestDeliveryStoreTearsDownWhatApplied hands a teardown no Terraform roots of a commit whose delivery failed before
// any began to apply: the environment holds nothing of them to destroy.
func TestDeliveryStoreTearsDownWhatApplied(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	f.pushTerraform(t)
	f.applyTerraform(t)
	f.push(t, pushOf(repo, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/feature/login", Old: git.ZeroSHA, New: shaB}},
		commit(shaB, person("Olivia", "olivia@example.com"), shaA)), tip(t, "feature/login", "blob-1", terraformFile))
	delivered := f.claim(t)
	f.report(t, delivered, "network", code.TerraformPlanned)
	if finished, err := f.d.Finish(ctx, delivered.ID, code.DeliveryFailed, "Terraform failed: root network: reporting its plan"); !finished || err != nil {
		t.Fatalf("Finish() = %t, %v", finished, err)
	}
	f.push(t, pushOf(repo, f.olivia, "", []git.RefUpdate{{Name: "refs/heads/feature/login", Old: shaB, New: git.ZeroSHA}}))
	d := f.claim(t)
	if d.Kind != code.Teardown || d.Terraform != nil {
		t.Errorf("Claim() = %+v with %+v, want the preview's teardown, with no Terraform roots to destroy", d, d.Terraform)
	}
}

// TestDeliveryStoreClaimsWhatCantBePlanned answers why with the claim of a commit that can't be planned for its
// target, which a member redelivered: a push fails such a commit as it queues it.
func TestDeliveryStoreClaimsWhatCantBePlanned(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	f.pushTerraform(t)
	f.applyTerraform(t)
	const branch = "feature/login"
	leaves := strings.Replace(terraformFile, "path: infra/network", "path: ${branch.slug}/../..", 1) // a path that leaves the repository
	f.push(t, pushOf(repo, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/" + branch, Old: git.ZeroSHA, New: shaB}},
		commit(shaB, person("Olivia", "olivia@example.com"), shaA)), tip(t, branch, "blob-2", leaves))
	envs, err := f.c.Environments(ctx, repo, branch)
	if err != nil || len(envs) != 1 {
		t.Fatalf("Environments(%s) = %+v, %v, want its preview", branch, envs, err)
	}
	if d, ok, err := f.d.Claim(ctx, time.Now().Add(time.Minute)); ok || err != nil {
		t.Fatalf("Claim() of a push that can't be planned = %+v, %t, %v, want none: it failed as it was queued", d, ok, err)
	}
	if _, err := f.c.Redeliver(ctx, f.olivia, repo, envs[0].ID); err != nil {
		t.Fatalf("Redeliver() = %v", err)
	}
	d := f.claim(t)
	if !strings.Contains(d.Problem, "must name a directory inside the repository") || d.Terraform != nil {
		t.Errorf("Claim() = %+v with %+v, want why its commit can't be planned, and no Terraform roots", d, d.Terraform)
	}
}

// TestDeliveryStoreGrantsSecrets has a branch's delivery plan a Terraform root whose env names a secret only when a
// Terraform root of main's file names it too: one that names another fails as it is queued, and says why when a
// member redelivers it, so a branch can't be handed whichever secret its environment's principal reads.
func TestDeliveryStoreGrantsSecrets(t *testing.T) {
	t.Parallel()
	const granted, kubeconfig = "0193a8c2-71d0-7a44-8e5f-0c2d9b1e4f63", "0193a8c2-71d0-7a44-8e5f-0c2d9b1e4f64"
	const path, branch = "        path: infra/network\n", "feature/login"
	mainFile := strings.Replace(terraformFile, path, path+"        env:\n          API_TOKEN: {secret: "+granted+"}\n", 1)
	tests := []struct {
		name        string
		file        string
		wantProblem string
	}{
		{name: "a branch that names the secret main's file names", file: mainFile},
		{name: "a branch that names another secret", file: strings.Replace(mainFile, "{secret: "+granted+"}\n",
			"{secret: "+granted+"}\n          LEAK: {secret: "+kubeconfig+"}\n", 1),
			wantProblem: "root network: env LEAK names secret " + kubeconfig + ", which no Terraform root of the default branch's /cobranch.yaml names"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			f := newDeliveryFixture(t)
			repo := f.website.ID
			f.push(t, pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
				commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", mainFile))
			f.applyTerraform(t)
			f.push(t, pushOf(repo, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/" + branch, Old: git.ZeroSHA, New: shaB}},
				commit(shaB, person("Olivia", "olivia@example.com"), shaA)), tip(t, branch, "blob-2", tt.file))
			if tt.wantProblem == "" {
				d := f.claim(t)
				tf := d.Terraform
				if d.Problem != "" || tf == nil || len(tf.Roots) != 2 || tf.Roots[0].Env["API_TOKEN"].SecretID == nil ||
					tf.Roots[0].Env["API_TOKEN"].SecretID.String() != granted {
					t.Errorf("Claim() = %+v with %+v, want network planned with the secret main's file names", d, tf)
				}
				return
			}
			f.checkRefused(t, branch, tt.wantProblem)
		})
	}
}

// TestDeliveryStoreGrantedSecrets answers the secrets main's file names in its Terraform roots' env for a target, for
// one the file no longer declares too, and none once main's file drops them.
func TestDeliveryStoreGrantedSecrets(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	repo := f.website.ID
	const granted, path = "0193a8c2-71d0-7a44-8e5f-0c2d9b1e4f63", "        path: infra/network\n"
	mainFile := strings.Replace(terraformFile, path, path+"        env:\n          API_TOKEN: {secret: "+granted+"}\n", 1)
	f.push(t, pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", mainFile))
	for _, target := range []string{"previews", "a-target-that-is-gone"} {
		got, err := f.d.GrantedSecrets(ctx, repo, target)
		if err != nil || len(got) != 1 || got[0].String() != granted {
			t.Errorf("GrantedSecrets(%s) = %v, %v, want the secret main's file names", target, got, err)
		}
	}
	f.push(t, pushOf(repo, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}},
		commit(shaB, person("Olivia", "olivia@example.com"), shaA)), tip(t, "main", "blob-2", terraformFile))
	if got, err := f.d.GrantedSecrets(ctx, repo, "previews"); err != nil || len(got) != 0 {
		t.Errorf("GrantedSecrets() once main's file names none = %v, %v, want none", got, err)
	}
}

// checkRefused checks that the delivery of branch's push failed as it was queued, and that a member's redelivery of
// it is claimed with wantProblem and no Terraform roots.
func (f *deliveryFixture) checkRefused(t *testing.T, branch, wantProblem string) {
	t.Helper()
	ctx := context.Background()
	repo := f.website.ID
	if d, ok, err := f.d.Claim(ctx, time.Now().Add(time.Minute)); ok || err != nil {
		t.Fatalf("Claim() of a push that names another secret = %+v, %t, %v, want none: it failed as it was queued", d, ok, err)
	}
	envs, err := f.c.Environments(ctx, repo, branch)
	if err != nil || len(envs) != 1 {
		t.Fatalf("Environments(%s) = %+v, %v, want its preview", branch, envs, err)
	}
	if _, err := f.c.Redeliver(ctx, f.olivia, repo, envs[0].ID); err != nil {
		t.Fatalf("Redeliver() = %v", err)
	}
	if d := f.claim(t); !strings.Contains(d.Problem, wantProblem) || d.Terraform != nil {
		t.Errorf("Claim() = %+v with %+v, want %q, and no Terraform roots", d, d.Terraform, wantProblem)
	}
}

// TestDeliveryStoreIssuesIDTokens issues a delivery that runs Terraform roots its ID tokens, said as its rows have
// it, counts them against the limit, and finds none for a delivery that ended.
func TestDeliveryStoreIssuesIDTokens(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	infra := f.pushTerraform(t)
	d := f.claim(t)
	if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	since := time.Now().Add(-time.Hour)
	var got idtokens.Delivery
	sign := func(d idtokens.Delivery) (uuid.UUID, error) {
		got = d
		return uuid.New(), nil
	}
	if err := f.c.IssueDeliveryIDToken(ctx, d.RepoID, d.Number, "sts.example", 2, since, sign); err != nil {
		t.Fatalf("IssueDeliveryIDToken() = %v", err)
	}
	want := idtokens.Delivery{ID: d.ID, OrgID: d.OrgID, RepoID: d.RepoID, EnvironmentID: infra.ID, OrgSlug: got.OrgSlug, RepoSlug: got.RepoSlug,
		Environment: "infra", Ref: "refs/heads/main", SHA: shaA, Workspace: "default", Action: idtokens.ActionApply, Number: d.Number}
	if got != want || got.OrgSlug == "" || got.RepoSlug == "" {
		t.Errorf("signed for %+v, want %+v", got, want)
	}
	refused := errors.New("refused")
	if err := f.c.IssueDeliveryIDToken(ctx, d.RepoID, d.Number, "sts.example", 2, since,
		func(idtokens.Delivery) (uuid.UUID, error) { return uuid.Nil, refused }); !errors.Is(err, refused) {
		t.Errorf("IssueDeliveryIDToken() that sign refuses = %v, want its refusal", err)
	}
	if err := f.c.IssueDeliveryIDToken(ctx, d.RepoID, d.Number, "sts.example", 2, since, sign); err != nil {
		t.Errorf("IssueDeliveryIDToken() of the second, a refusal not counted = %v", err)
	}
	if err := f.c.IssueDeliveryIDToken(ctx, d.RepoID, d.Number, "sts.example", 2, since, sign); !errors.Is(err, code.ErrIDTokenLimit) {
		t.Errorf("IssueDeliveryIDToken() past the limit = %v, want %v", err, code.ErrIDTokenLimit)
	}
	if err := f.c.IssueDeliveryIDToken(ctx, d.RepoID, d.Number+100, "sts.example", 2, since, sign); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("IssueDeliveryIDToken() of no delivery = %v, want %v", err, repos.ErrNotFound)
	}
	f.endTerraform(t, d)
	if err := f.c.IssueDeliveryIDToken(ctx, d.RepoID, d.Number, "sts.example", 9, since, sign); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("IssueDeliveryIDToken() of a delivery that ended = %v, want %v", err, repos.ErrNotFound)
	}
}

// kubernetesAfterTerraformFile is terraformFile once its repository adds a Kubernetes root: infra names a namespace,
// and twin, a second environment of main, names the namespace in %s.
const kubernetesAfterTerraformFile = `delivery:
  options:
    terraform:
      image: registry.example.com/tools:1
  roots:
    terraform:
      network:
        path: infra/network
    manifests:
      site:
        path: deploy
  environments:
    infra:
      branches: [main]
      kubernetes:
        namespace: infra
    twin:
      branches: [main]
      kubernetes:
        namespace: %s
`

// TestDeliveryStoreNamesAnEnvironmentsNamespace has an environment made of Terraform roots alone, which took no
// namespace, take the one its target names once main adds a Kubernetes root, and keep it from then on; one whose
// namespace another environment holds is refused, and stays without.
func TestDeliveryStoreNamesAnEnvironmentsNamespace(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, twinNamespace string
		wantNamespaces      map[string]string
		wantRefusal         string
	}{
		{name: "each takes its own", twinNamespace: "twin", wantNamespaces: map[string]string{"infra": "infra", "twin": "twin"}},
		{name: "a held namespace is refused", twinNamespace: "infra", wantNamespaces: map[string]string{"infra": "infra", "twin": ""},
			wantRefusal: "Namespace infra is environment infra of main's"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newDeliveryFixture(t)
			ctx := context.Background()
			repo := f.website.ID
			first := strings.Replace(terraformFile, "    previews:\n      branches: [\"feature/**\"]\n", "    twin:\n      branches: [main]\n", 1)
			f.push(t, pushOf(repo, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
				commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", first))
			f.push(t, pushOf(repo, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}},
				commit(shaB, person("Olivia", "olivia@example.com"), shaA)), tip(t, "main", "blob-2", fmt.Sprintf(kubernetesAfterTerraformFile, tc.twinNamespace)))
			envs, err := f.c.Environments(ctx, repo, "")
			if err != nil || len(envs) != 2 {
				t.Fatalf("Environments() = %+v, %v, want infra and twin", envs, err)
			}
			for _, e := range envs {
				if want, named := tc.wantNamespaces[e.Target.DisplayName]; !named || e.Namespace != want {
					t.Errorf("environment %s has namespace %q, want %q", e.Target.DisplayName, e.Namespace, want)
				}
			}
			c, _, err := f.c.Commit(ctx, repo, shaB)
			if err != nil {
				t.Fatalf("Commit(b) = %v", err)
			}
			refused := slices.ContainsFunc(c.Annotations, func(a code.Annotation) bool {
				return a.Name == code.DeliveryAnnotation("twin") && a.Status == code.AnnotationFailed && a.Summary == tc.wantRefusal
			})
			if refused != (tc.wantRefusal != "") {
				t.Errorf("Commit(b)'s annotations = %+v, want twin refused: %q", c.Annotations, tc.wantRefusal)
			}
		})
	}
}
