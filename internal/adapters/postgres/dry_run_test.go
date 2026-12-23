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
	"cobranch.dev/internal/services/idtokens"
)

// dryTerraformFile is terraformFile with both of its environments in dry mode.
var dryTerraformFile = strings.NewReplacer("branches: [main]", "branches: [main]\n      dryRun: true",
	`branches: ["feature/**"]`, "branches: [\"feature/**\"]\n      dryRun: true").Replace(terraformFile)

// observeDry takes the queued delivery that waited longest, which must be dry, through pods that only planned its
// Terraform roots, network's plan holding changes, to its end: succeeded, saying what would change.
func (f *deliveryFixture) observeDry(t *testing.T) deliverer.Delivery {
	t.Helper()
	ctx := context.Background()
	d := f.claim(t)
	if !d.DryRun || d.Kind != code.DeliverCommit || d.Terraform == nil {
		t.Fatalf("Claim() = %+v, want a dry delivery of a commit with its Terraform roots", d)
	}
	if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	f.report(t, d, "network", code.TerraformPlanned)
	f.report(t, d, "dns", code.TerraformUnchanged)
	var action idtokens.Action
	sign := func(d idtokens.Delivery) (uuid.UUID, error) {
		action = d.Action
		return uuid.New(), nil
	}
	if err := f.c.IssueDeliveryIDToken(ctx, d.RepoID, d.Number, "sts.example", 2, time.Now().Add(-time.Hour), sign); err != nil || action != idtokens.ActionPlan {
		t.Fatalf("IssueDeliveryIDToken() = %v, signed for action %q, want %q: a dry delivery only plans", err, action, idtokens.ActionPlan)
	}
	if err := f.c.KeepRender(ctx, d.ID, "", []byte{}); err != nil {
		t.Fatalf("KeepRender() of an empty render = %v", err)
	}
	a, ok, err := f.d.TakeApply(ctx, d.ID, time.Now().Add(time.Hour))
	if err != nil || !ok || !a.DryRun || !slices.Equal(a.PlannedTerraformRoots, []string{"network"}) {
		t.Fatalf("TakeApply() = %+v, %t, %v, want a dry apply whose root network would change", a, ok, err)
	}
	if err := f.d.Record(ctx, deliverer.Outcome{Apply: a, Health: code.Healthy, State: code.DeliverySucceeded, TerraformDrifted: true,
		Reason: "dry run: Terraform root network would change",
		Report: code.AnnotationInput{Status: code.AnnotationSuccessful, Summary: "Dry run: Terraform root network would change"}}); err != nil {
		t.Fatalf("Record() = %v", err)
	}
	return d
}

// TestDeliveryStoreObservesADryEnvironment has an environment in dry mode only observed: its delivery is dry, its
// ID token says it plans, and what it found leaves the environment in drift at its commit, with nothing queued to
// apply it; drift the schedule finds later queues one more dry delivery only as the environment leaves sync.
func TestDeliveryStoreObservesADryEnvironment(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", dryTerraformFile))
	d := f.observeDry(t)
	infra := f.wantState(t, d.EnvironmentID, code.Drift, "after a dry delivery that found differences")
	if infra.Revision != shaA {
		t.Errorf("the environment = %+v, want it at the commit it was compared with", infra)
	}
	if next, ok, err := f.d.Claim(ctx, time.Now().Add(time.Hour)); ok || err != nil {
		t.Fatalf("Claim() after a dry delivery = %+v, %t, %v, want none: nothing applies what it found", next, ok, err)
	}
	if read, err := f.c.Delivery(ctx, d.RepoID, 1); err != nil || !read.DryRun || read.Reason != "dry run: Terraform root network would change" {
		t.Errorf("Delivery(#1) = %+v, %v, want it read as dry, with what would change", read, err)
	}
	if read, err := f.c.Environment(ctx, d.RepoID, d.EnvironmentID); err != nil || !read.DryRun || read.Latest == nil || !read.Latest.DryRun {
		t.Errorf("Environment() = %+v, %v, want it and its newest delivery read as dry", read, err)
	}
	o := deliverer.Observation{Environment: deliverer.Environment{ID: d.EnvironmentID, OrgID: d.OrgID, RepoID: d.RepoID}, Revision: shaA, DryRun: true}
	if queued, err := f.d.Drifted(ctx, o, "drift: ConfigMap/site differs", false); queued || err != nil {
		t.Fatalf("Drifted() of a dry environment already in drift = %t, %v, want nothing queued", queued, err)
	}
	if err := f.d.Matched(ctx, o); err != nil {
		t.Fatalf("Matched() = %v", err)
	}
	f.wantState(t, d.EnvironmentID, code.Drift, "while its Terraform root would still change")
	f.lookDry(t, code.TerraformUnchanged)
	f.wantState(t, d.EnvironmentID, code.InSync, "once neither its roots nor its cluster differ")
	if queued, err := f.d.Drifted(ctx, o, "drift: ConfigMap/site differs", false); !queued || err != nil {
		t.Fatalf("Drifted() of a dry environment in sync = %t, %v, want its next delivery due", queued, err)
	}
	if n, _ := f.schedule(t, time.Hour); n != 1 {
		t.Fatalf("Schedule() queued %d deliveries, want the one that lists what differs", n)
	}
	if again := f.claim(t); !again.DryRun || again.Kind != code.DeliverCommit || again.SHA != shaA {
		t.Errorf("Claim() = %+v, want a dry delivery of the branch's head", again)
	}
}

// lookDry has the schedule look at the Terraform roots of the one environment in dry mode that is due a look, whose
// pod reports root network in state, and ends the look well.
func (f *deliveryFixture) lookDry(t *testing.T, state code.TerraformRootState) deliverer.Delivery {
	t.Helper()
	ctx := context.Background()
	exec(ctx, t, f.pool, "UPDATE environments SET terraform_observed_at = now() - interval '2 days', observed_at = now() - interval '2 days'")
	if n, _ := f.schedule(t, time.Hour); n != 1 {
		t.Fatalf("Schedule() queued %d deliveries, want the look at the environment's Terraform roots", n)
	}
	look := f.claim(t)
	if look.Kind != code.Resync || look.Terraform == nil {
		t.Fatalf("Claim() = %+v, want a look at the environment's Terraform roots", look)
	}
	if marked, err := f.d.MarkRendering(ctx, look.ID); !marked || err != nil {
		t.Fatalf("MarkRendering() = %t, %v", marked, err)
	}
	f.report(t, look, "network", state)
	f.report(t, look, "dns", code.TerraformUnchanged)
	if finished, err := f.d.Finish(ctx, look.ID, code.DeliverySucceeded, ""); !finished || err != nil {
		t.Fatalf("Finish() of the look = %t, %v", finished, err)
	}
	return look
}

// TestDeliveryStoreLooksAtADryEnvironment has the timer's look at the Terraform roots of an environment in dry mode
// that is in sync find a plan with changes: the environment is in drift and due one dry delivery of its branch's
// head, which lists what would change, and a later look that finds none brings it back in sync.
func TestDeliveryStoreLooksAtADryEnvironment(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", dryTerraformFile))
	d := f.observeDry(t)
	f.lookDry(t, code.TerraformUnchanged)
	f.wantState(t, d.EnvironmentID, code.InSync, "after a look that found nothing to change")
	f.lookDry(t, code.TerraformPlanned)
	f.wantState(t, d.EnvironmentID, code.Drift, "after a look whose plan holds changes")
	if n, _ := f.schedule(t, time.Hour); n != 1 {
		t.Fatalf("Schedule() queued %d deliveries, want the dry delivery that lists what the look found", n)
	}
	if again := f.observeDry(t); again.SHA != shaA {
		t.Errorf("the delivery after the look = %+v, want one of the branch's head", again)
	}
	f.wantState(t, d.EnvironmentID, code.Drift, "after the dry delivery that listed the drift")
	f.lookDry(t, code.TerraformPlanned)
	if n, _ := f.schedule(t, time.Hour); n != 0 {
		t.Fatalf("Schedule() queued %d deliveries, want none: the drift was listed already", n)
	}
	f.lookDry(t, code.TerraformUnchanged)
	f.wantState(t, d.EnvironmentID, code.InSync, "after a look that found the drift gone")
}

// TestDeliveryStoreTearsDownADryEnvironment destroys nothing of an environment in dry mode, which applied nothing.
func TestDeliveryStoreTearsDownADryEnvironment(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	ctx := context.Background()
	const branch = "feature/login"
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", dryTerraformFile))
	f.observeDry(t)
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/" + branch, Old: git.ZeroSHA, New: shaB}},
		commit(shaB, person("Olivia", "olivia@example.com"), shaA)), tip(t, branch, "blob-1", dryTerraformFile))
	f.observeDry(t)
	f.deleteBranch(t, branch, shaB)
	d := f.claim(t)
	if d.Kind != code.Teardown {
		t.Fatalf("Claim() = %+v, want the preview's teardown", d)
	}
	if marked, err := f.d.MarkDeleting(ctx, d.ID); !marked || err != nil {
		t.Fatalf("MarkDeleting() = %t, %v", marked, err)
	}
	td, ok, err := f.d.TakeTeardown(ctx, d.ID, time.Now().Add(time.Hour))
	if err != nil || !ok || td.Terraform != nil || len(td.Roots) != 0 || len(td.Inventory) != 0 || td.Environment.Namespace != "" {
		t.Fatalf("TakeTeardown() = %+v, %t, %v, want nothing to destroy or delete", td, ok, err)
	}
}
