package deliverer

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/runner"
)

// remainingShown is how many of what a teardown left a reason names.
const remainingShown = 5

// startTeardown marks a claimed teardown deleting and deletes for it at once; Follow looks at it again until what its
// environment held is gone (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.md,
// "Teardown").
func (s *Service) startTeardown(ctx context.Context, d Delivery) error {
	marked, err := s.store.MarkDeleting(ctx, d.ID)
	if err != nil || !marked {
		return wrapIf(err, "marking teardown "+d.ID.String()+" deleting")
	}
	return s.tearDown(ctx, d.ID)
}

// tearDown takes a teardown that deletes, unless another controller holds it, and deletes what its environment still
// holds: the objects first, then its namespace if Cobranch made it, and then what its Terraform roots manage, which a
// pod destroys. It ends Succeeded once all is gone, and Failed once TeardownTimeout passed with something left, when
// the environment's cluster can't be opened, or when the pod fails; until then the controller looks again after
// HealthEvery.
func (s *Service) tearDown(ctx context.Context, deliveryID uuid.UUID) (err error) {
	ctx, span := tracer.Start(ctx, "deliverer.Service.tearDown")
	defer span.End()
	defer func() { record(span, err) }()
	t, ok, err := s.store.TakeTeardown(ctx, deliveryID, s.now().Add(s.settings.Lease))
	if err != nil || !ok {
		return wrapIf(err, "taking teardown "+deliveryID.String())
	}
	span.SetAttributes(deliveryAttrs(t.ID, t.OrgID, t.RepoID, t.Number)...)
	span.SetAttributes(attribute.String("cobranch.environment.id", t.Environment.ID.String()))
	if t.Environment.Namespace != "" || len(t.Inventory) > 0 {
		gone, err := s.deleteObjects(ctx, t)
		if err != nil || !gone {
			return err
		}
	}
	if t.Terraform != nil && len(t.Terraform.Roots) > 0 {
		return s.destroy(ctx, t)
	}
	return s.endTeardown(ctx, t, nil, code.DeliverySucceeded, "")
}

// deleteObjects deletes what t's environment still holds in its cluster, the objects first and then its namespace if
// Cobranch made it, and reports whether all of it is gone. While it isn't, it has held the teardown for the
// controller to look again, or ended it Failed.
func (s *Service) deleteObjects(ctx context.Context, t Teardown) (bool, error) {
	target, why, err := s.open(ctx, t.Environment)
	switch {
	case err != nil:
		return false, err
	case why == noCluster && len(t.Inventory) == 0:
		// Nothing was ever applied where this installation no longer reaches: there is nothing to delete.
		return true, nil
	case why != "":
		return false, s.endTeardown(ctx, t, t.Inventory, code.DeliveryFailed, why)
	}
	remaining, err := target.Teardown(ctx, t.Environment, t.Inventory)
	if len(remaining) > 0 {
		return false, s.lookAgain(ctx, t, remaining, wrapIf(err, "deleting environment "+t.Environment.ID.String()+"'s objects"))
	}
	// A failure that left nothing behind changes nothing: what it failed to delete is gone all the same.
	gone, err := target.Release(ctx, t.Environment)
	switch {
	case err != nil:
		return false, s.lookAgain(ctx, t, nil, fmt.Errorf("deleting environment %s's namespace: %w", t.Environment.ID, err))
	case !gone:
		return false, s.lookAgain(ctx, t, nil, nil)
	}
	return true, nil
}

// destroy follows the pod that destroys what t's Terraform roots manage, last root first, each with its workspace,
// at the commit the environment last delivered: it starts the pod when there is none, ends t Succeeded once the pod
// did, and Failed, with why, once the pod failed or outlived TerraformTimeout. A pod that vanished is started again:
// destroying what is gone already changes nothing.
func (s *Service) destroy(ctx context.Context, t Teardown) error {
	pods, err := s.pods.Renders(ctx, t.OrgID)
	if err != nil {
		return fmt.Errorf("listing organization %s's pods: %w", t.OrgID, err)
	}
	pod, ok := pods[t.ID]
	w := Working{ID: t.ID, OrgID: t.OrgID, RepoID: t.RepoID, Number: t.Number, Kind: code.Teardown, State: code.DeliveryDeleting}
	timeout := s.settings.TeardownTimeout + s.settings.TerraformTimeout + lateSlack
	switch {
	case !ok:
		return s.startDestroy(ctx, t)
	case pod.Outcome == runner.Succeeded:
		return s.endDestroy(ctx, t, w, code.DeliverySucceeded, because(""))
	case pod.Outcome == runner.Failed:
		return s.endDestroy(ctx, t, w, code.DeliveryFailed, func(logs map[string][]byte) string { return podFailure(logs, pod.Reason) })
	case s.now().Sub(t.StartedAt) > timeout:
		return s.endDestroy(ctx, t, w, code.DeliveryFailed, because("destroying its Terraform roots timed out after "+s.settings.TerraformTimeout.String()))
	}
	return wrapIf(s.store.LookAgain(ctx, t.ID, s.now().Add(s.settings.HealthEvery)), "holding teardown "+t.ID.String())
}

// startDestroy starts the pod that destroys t's Terraform roots, and holds t until the controller looks again. A pod
// the installation can't run, or the cluster refuses, ends t Failed, saying why; one the quota refuses waits.
func (s *Service) startDestroy(ctx context.Context, t Teardown) error {
	switch {
	case !s.settings.RunsPods:
		return s.endTeardown(ctx, t, nil, code.DeliveryFailed, noPods)
	case s.settings.GitURL == "":
		return s.endTeardown(ctx, t, nil, code.DeliveryFailed, noGit)
	}
	pod, masked, why, err := s.terraformPod(ctx, t.Environment, *t.Terraform, delivery.TerraformDestroy, s.deliveryURL(t.OrgSlug, t.RepoSlug, t.Number))
	switch {
	case err != nil:
		return err
	case why != "":
		return s.endTeardown(ctx, t, nil, code.DeliveryFailed, why)
	}
	pod.Alone = true
	token, err := s.token(ctx, t.ID, s.settings.TerraformTimeout)
	if err != nil {
		return err
	}
	env := map[string]string{"COBRANCH_TOKEN": token, "COBRANCH_SHA": t.Terraform.Commit, "COBRANCH_GIT_URL": s.gitURL(t.OrgSlug, t.RepoSlug)}
	if err := s.pods.Prepare(ctx, t.OrgID); err != nil {
		return fmt.Errorf("preparing teardown %s's job namespace: %w", t.ID, err)
	}
	d := Delivery{ID: t.ID, OrgID: t.OrgID, RepoID: t.RepoID, EnvironmentID: t.Environment.ID, TargetID: t.Environment.TargetID, Number: t.Number,
		Kind: code.Teardown, Target: t.Environment.Target, Branch: t.Branch, OrgSlug: t.OrgSlug, RepoSlug: t.RepoSlug, Terraform: t.Terraform}
	err = s.pods.StartRender(ctx, Render{Delivery: d, Env: env, MaskedValues: append(masked, token), Timeout: s.settings.TerraformTimeout, Terraform: pod})
	switch {
	case errors.Is(err, runner.ErrRefused):
		return s.endTeardown(ctx, t, nil, code.DeliveryFailed, "the cluster refused its pod: "+strings.TrimPrefix(err.Error(), runner.ErrRefused.Error()+": "))
	case err != nil && !errors.Is(err, runner.ErrNoRoom):
		return fmt.Errorf("starting teardown %s's pod: %w", t.ID, err)
	}
	return wrapIf(s.store.LookAgain(ctx, t.ID, s.now().Add(s.settings.HealthEvery)), "holding teardown "+t.ID.String())
}

// endDestroy keeps the logs of the pod that destroyed t's Terraform roots, ends t in state with the reason they
// give, and removes the pod, which Sweep does later when that fails.
func (s *Service) endDestroy(ctx context.Context, t Teardown, w Working, state code.DeliveryState, reason func(map[string][]byte) string) error {
	logs, err := s.keepLogs(ctx, w)
	if err != nil {
		return err
	}
	if err := s.endTeardown(ctx, t, nil, state, reason(logs)); err != nil {
		return err
	}
	return wrapIf(s.pods.RemoveRender(ctx, t.OrgID, t.ID), "removing teardown "+t.ID.String()+"'s pod")
}

// lookAgain fails t once TeardownTimeout passed, naming what remains, or the namespace when nothing else does, and
// otherwise holds it until the controller looks again; failed is why this pass didn't finish, if it failed.
func (s *Service) lookAgain(ctx context.Context, t Teardown, remaining []Object, lastErr error) error {
	if s.now().Sub(t.StartedAt) < s.settings.TeardownTimeout {
		if err := s.store.LookAgain(ctx, t.ID, s.now().Add(s.settings.HealthEvery)); err != nil {
			return fmt.Errorf("holding teardown %s: %w", t.ID, err)
		}
		return lastErr
	}
	reason := "namespace " + t.Environment.Namespace + " is still there after " + s.settings.TeardownTimeout.String()
	if len(remaining) > 0 {
		names := make([]string, 0, remainingShown)
		for _, o := range remaining[:min(len(remaining), remainingShown)] {
			names = append(names, o.String())
		}
		if len(remaining) > remainingShown {
			names = append(names, fmt.Sprintf("and %d more", len(remaining)-remainingShown))
		}
		remain := fmt.Sprintf("%d objects remain", len(remaining))
		if len(remaining) == 1 {
			remain = "1 object remains"
		}
		reason = fmt.Sprintf("%s after %s: %s", remain, s.settings.TeardownTimeout, strings.Join(names, ", "))
	}
	if lastErr != nil {
		reason += "; the last attempt failed: " + lastErr.Error()
	}
	return s.endTeardown(ctx, t, remaining, code.DeliveryFailed, reason)
}

// endTeardown ends t in state with reason, its environment holding remaining.
func (s *Service) endTeardown(ctx context.Context, t Teardown, remaining []Object, state code.DeliveryState, reason string) error {
	if err := s.store.EndTeardown(ctx, t, remaining, state, reason); err != nil {
		return fmt.Errorf("ending teardown %s: %w", t.ID, err)
	}
	return nil
}
