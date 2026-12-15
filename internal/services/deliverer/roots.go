package deliverer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/runner"
)

// runRoots moves a rendering delivery's roots on, while it holds the delivery: it settles the roots whose pods
// ended, applying a Kubernetes root's render as it comes in, skips the roots that depend on one that didn't succeed,
// and starts the pod of each root whose dependencies all succeeded. Once every root ended, it ends the delivery:
// failed, naming the roots that failed and those it skipped, or, when all succeeded, applied as one whole
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery-reconciliation.md, "Roots as a
// graph"). pods are the organization's pods, by their keys.
func (s *Service) runRoots(ctx context.Context, w Working, pods map[uuid.UUID]runner.Pod) error {
	held, ok, err := s.store.HoldRoots(ctx, w.ID, s.now().Add(s.settings.Lease))
	if err != nil {
		return fmt.Errorf("holding delivery %s's roots: %w", w.ID, err)
	}
	if !ok {
		return nil
	}
	err = s.advance(ctx, w, held, pods)
	return errors.Join(err, wrapIf(s.store.ReleaseRoots(ctx, w.ID), "letting go of delivery "+w.ID.String()+"'s roots"))
}

// advance is runRoots for a delivery it holds. A root it fails to move on stays as it is for the next pass, and the
// others go on.
func (s *Service) advance(ctx context.Context, w Working, held Held, pods map[uuid.UUID]runner.Pod) error {
	var errs []error
	roots := held.Roots
	for i := range roots {
		if roots[i].State != RootRunning && roots[i].State != RootApplying {
			continue
		}
		pod, ok := pods[roots[i].ID]
		if err := s.settle(ctx, held.Delivery, &roots[i], pod, ok); err != nil {
			errs = append(errs, err)
		}
	}
	states := map[string]RootState{}
	for _, r := range roots {
		states[r.Name] = r.State
	}
	for i := range roots {
		if roots[i].State != RootWaiting {
			continue
		}
		if err := s.next(ctx, held.Delivery, &roots[i], states); err != nil {
			errs = append(errs, err)
		}
		states[roots[i].Name] = roots[i].State
	}
	if err := errors.Join(errs...); err != nil {
		return err
	}
	if slices.ContainsFunc(roots, func(r Root) bool { return !r.State.ended() }) {
		return nil
	}
	return s.endRoots(ctx, w, roots)
}

// next starts a waiting root whose dependencies all succeeded, skips one that depends on a root that didn't, and
// leaves any other waiting. states is where each of the delivery's roots stands, by name.
func (s *Service) next(ctx context.Context, d Delivery, root *Root, states map[string]RootState) error {
	ready := true
	for _, name := range root.DependsOn {
		switch state, planned := states[name]; {
		case !planned:
			return s.endRoot(ctx, d, root, RootSkipped, because("it depends on root "+name+", which the delivery doesn't run"), false)
		case state == RootFailed || state == RootSkipped:
			return s.endRoot(ctx, d, root, RootSkipped, because("it depends on root "+name+", which didn't succeed"), false)
		case state != RootSucceeded:
			ready = false
		}
	}
	if !ready {
		return nil
	}
	return s.startRoot(ctx, d, root)
}

// startRoot starts a root's pod and marks the root running. A pod the quota refuses leaves it waiting for the next
// pass; one that can't be made, or that the cluster refuses, fails it, saying why.
func (s *Service) startRoot(ctx context.Context, d Delivery, root *Root) error {
	pod, why, err := s.rootPod(ctx, d, *root)
	switch {
	case err != nil:
		return err
	case why != "":
		return s.endRoot(ctx, d, root, RootFailed, because(why), false)
	}
	switch err := s.pods.StartRender(ctx, pod); {
	case errors.Is(err, runner.ErrNoRoom):
		return nil
	case errors.Is(err, runner.ErrRefused):
		return s.endRoot(ctx, d, root, RootFailed, because("the cluster refused its pod: "+strings.TrimPrefix(err.Error(), runner.ErrRefused.Error()+": ")), false)
	case err != nil:
		return fmt.Errorf("starting the pod of delivery %s's root %s: %w", d.ID, root.Name, err)
	}
	if err := s.store.StartRoot(ctx, root.ID); err != nil {
		return fmt.Errorf("marking delivery %s's root %s running: %w", d.ID, root.Name, err)
	}
	root.State = RootRunning
	return nil
}

// settle moves on a root that runs or applies, as its pod, which ok says it has, stands: a Kubernetes root is applied
// once its render is in, a Terraform root succeeds with its pod, a Helm root's release is recorded as its pod reported
// it, and any fails with its pod, or when the pod vanished, outlived its timeout or ended without uploading.
func (s *Service) settle(ctx context.Context, d Delivery, root *Root, pod runner.Pod, ok bool) error {
	elapsed := s.now().Sub(root.StartedAt)
	timeout := s.rootTimeout(*root)
	switch {
	case root.Rendered || root.State == RootApplying:
		_, err := s.applyRoot(ctx, d, root)
		return err
	case !ok && elapsed < s.settings.VanishGrace:
		return nil
	case !ok:
		return s.endRoot(ctx, d, root, RootFailed, because("its pod vanished"), false)
	case pod.Outcome == runner.Succeeded && root.Terraform:
		return s.endRoot(ctx, d, root, RootSucceeded, because(""), true)
	case pod.Outcome == runner.Succeeded && root.Helm:
		return s.settleRelease(ctx, d, root)
	case pod.Outcome == runner.Succeeded:
		// It may have uploaded since HoldRoots read: apply, and fail it only when it didn't.
		applied, err := s.applyRoot(ctx, d, root)
		if err != nil || applied {
			return err
		}
		return s.endRoot(ctx, d, root, RootFailed, because("its pod ended without uploading a render"), true)
	case pod.Outcome == runner.Failed:
		return s.endRoot(ctx, d, root, RootFailed, func(logs map[string][]byte) string { return podFailure(logs, pod.Reason) }, true)
	case elapsed > timeout+lateSlack:
		return s.endRoot(ctx, d, root, RootFailed, because("its pod timed out after "+timeout.String()+" without running"), true)
	}
	return nil
}

// endRoot ends a root in state, for the reason its pod's logs give, if it had a pod, whose logs it keeps and which
// it removes.
func (s *Service) endRoot(ctx context.Context, d Delivery, root *Root, state RootState, why func(logs map[string][]byte) string, hadPod bool) error {
	var logs map[string][]byte
	if hadPod {
		var err error
		if logs, err = s.keepLogs(ctx, Working{ID: root.ID, OrgID: d.OrgID, RepoID: d.RepoID}); err != nil {
			return err
		}
	}
	reason := why(logs)
	if err := s.store.EndRoot(ctx, root.ID, state, reason); err != nil {
		return fmt.Errorf("ending delivery %s's root %s: %w", d.ID, root.Name, err)
	}
	root.State, root.Reason = state, reason
	if !hadPod {
		return nil
	}
	return wrapIf(s.pods.RemoveRender(ctx, d.OrgID, root.ID), "removing the pod of delivery "+d.ID.String()+"'s root "+root.Name)
}

// applyRoot takes a Kubernetes root's apply and applies its render to its environment's namespace, answering
// whether it took it: it doesn't when the root's render isn't in. What it applied joins the environment's inventory
// whether the apply succeeded or failed partway, so nothing applied is forgotten; the delivery prunes once every
// root succeeded. Then it keeps the root's pod's logs and removes the pod.
func (s *Service) applyRoot(ctx context.Context, d Delivery, root *Root) (bool, error) {
	a, ok, err := s.store.TakeRootApply(ctx, root.ID, s.now().Add(s.settings.Lease))
	if err != nil {
		return false, fmt.Errorf("taking the apply of delivery %s's root %s: %w", d.ID, root.Name, err)
	}
	if !ok {
		return false, nil
	}
	var applied []Object
	reason := ""
	if !d.DryRun {
		// A dry delivery applies nothing: its whole render is compared with the cluster once every root rendered.
		if applied, reason, err = s.deliverRoot(ctx, a); err != nil {
			return true, err
		}
	}
	if err := ctx.Err(); err != nil {
		// The controller stops: whoever takes the apply once its lease lapses applies it again.
		return true, fmt.Errorf("applying delivery %s's root %s: %w", d.ID, root.Name, err)
	}
	state := RootSucceeded
	if reason != "" {
		state = RootFailed
	}
	for i := range applied {
		applied[i].Root = root.Name
	}
	if err := s.store.RecordRoot(ctx, root.ID, a, applied, state, reason); err != nil {
		return true, fmt.Errorf("recording the apply of delivery %s's root %s: %w", d.ID, root.Name, err)
	}
	root.State, root.Reason = state, reason
	if _, err := s.keepLogs(ctx, Working{ID: root.ID, OrgID: d.OrgID, RepoID: d.RepoID}); err != nil {
		return true, err
	}
	return true, wrapIf(s.pods.RemoveRender(ctx, d.OrgID, root.ID), "removing the pod of delivery "+d.ID.String()+"'s root "+root.Name)
}

// deliverRoot applies a's render to its environment's namespace, which it prepares first, and answers what it
// applied, on a failure partway too, and why it failed, if it did.
func (s *Service) deliverRoot(ctx context.Context, a RootApply) ([]Object, string, error) {
	target, why, err := s.open(ctx, a.Environment)
	switch {
	case err != nil:
		// Whoever takes the apply once its lease lapses tries again.
		return nil, "", err
	case why != "":
		return nil, why, nil
	}
	if err := target.Prepare(ctx, a.Environment); err != nil {
		return nil, "preparing namespace " + a.Environment.Namespace + " failed: " + unrefused(err), nil
	}
	applied, err := target.Apply(ctx, a.Environment, a.Manifests)
	switch {
	case errors.Is(err, ErrRefused):
		return applied, "the cluster refused the render: " + unrefused(err), nil
	case err != nil:
		return applied, "applying failed: " + err.Error(), nil
	}
	return applied, "", nil
}

// endRoots ends a delivery whose roots all ended. With one that failed, the delivery fails, naming it and why, and
// the roots skipped for it. A look whose roots all succeeded ends, the store putting the environment in drift where
// a plan held changes; a delivery of a commit joins its roots' renders into its own, which the controller then
// applies as it does any render, pruning what the commit stopped holding.
func (s *Service) endRoots(ctx context.Context, w Working, roots []Root) error {
	if reason := failedRoots(roots); reason != "" {
		return s.fail(ctx, w.ID, reason)
	}
	if w.Kind == code.Resync {
		_, err := s.store.Finish(ctx, w.ID, code.DeliverySucceeded, "")
		return wrapIf(err, "ending delivery "+w.ID.String())
	}
	why, err := s.store.JoinRenders(ctx, w.ID)
	switch {
	case err != nil:
		return fmt.Errorf("joining delivery %s's roots' renders: %w", w.ID, err)
	case why != "":
		return s.fail(ctx, w.ID, why)
	}
	_, err = s.apply(ctx, w)
	return err
}

// failedRoots is why a delivery whose roots are roots failed: each root that failed with its reason, then the roots
// skipped for them; empty when none failed or was skipped. The one root of a target that lists none goes unnamed.
func failedRoots(roots []Root) string {
	var failed, skipped []string
	for _, r := range roots {
		switch {
		case r.State == RootFailed && r.Name == EveryRoot:
			failed = append(failed, r.Reason)
		case r.State == RootFailed:
			failed = append(failed, "root "+r.Name+": "+r.Reason)
		case r.State == RootSkipped:
			skipped = append(skipped, r.Name)
		}
	}
	reason := strings.Join(failed, "; ")
	if len(skipped) > 0 {
		if reason != "" {
			reason += "; "
		}
		reason += "didn't run: " + strings.Join(skipped, ", ")
	}
	return reason
}
