package deliverer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/runner"
)

// runRoots moves a rendering delivery's roots on, while it holds the delivery: it settles the roots whose pods
// ended, applying a Kubernetes root's render as it comes in, skips the roots that depend on one that didn't succeed,
// and starts the pod of each root whose dependencies all succeeded. Once every root ended, it ends the delivery:
// failed, naming the roots that failed and those it skipped, or, when all succeeded, applied as one whole
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery-reconciliation.mdx, "Roots as a
// graph"). pods are the organization's pods, by their keys. It keeps its hold on the delivery while it works, and
// stops once another controller holds it.
func (s *Service) runRoots(ctx context.Context, w Working, pods map[uuid.UUID]runner.Pod) error {
	leaseUntil := s.leaseUntil()
	held, ok, err := s.store.HoldRoots(ctx, w.ID, leaseUntil)
	if err != nil {
		return fmt.Errorf("holding delivery %s's roots: %w", w.ID, err)
	}
	if !ok {
		return nil
	}
	roots := held.Roots
	heldUntil, err := s.keepLease(ctx, w.ID, leaseUntil, func(ctx context.Context) error {
		err := s.advance(ctx, held.Delivery, roots, pods)
		return errors.Join(err, wrapIf(s.store.SayDoing(ctx, w.ID, doing(roots, held.Delivery.DryRun)), "saying what delivery "+w.ID.String()+"'s roots are doing"))
	})
	if err == nil && !slices.ContainsFunc(roots, func(r Root) bool { return !r.State.ended() }) {
		// The delivery's own apply keeps a lease of its own.
		err = s.endRoots(ctx, w, roots)
	}
	return errors.Join(err, wrapIf(s.store.ReleaseRoots(ctx, w.ID, heldUntil), "letting go of delivery "+w.ID.String()+"'s roots"))
}

// doing says what a rendering delivery's roots are doing, for someone watching it: what those that run do, each
// said once in the roots' order, or, while none runs, what those still waiting will. It is empty when that is
// rendering alone, which the delivery's state says already. A dry delivery's roots only look.
func doing(roots []Root, dry bool) string {
	for _, states := range [][]RootState{{RootRunning, RootApplying}, {RootWaiting}} {
		var said []string
		for _, r := range roots {
			if does := r.does(dry); slices.Contains(states, r.State) && !slices.Contains(said, does) {
				said = append(said, does)
			}
		}
		if len(said) > 0 && !slices.Equal(said, []string{"rendering"}) {
			return strings.Join(said, ", ")
		}
		if len(said) > 0 {
			return ""
		}
	}
	return ""
}

// does is what r's pod does, or the controller with its render; in a dry delivery, what it looks at.
func (r Root) does(dry bool) string {
	switch {
	case r.State == RootApplying:
		return "applying"
	case r.Bucket && dry:
		return "comparing files"
	case r.Bucket:
		return "publishing files"
	case r.Image && dry:
		return "comparing images"
	case r.Image:
		return "copying images"
	case r.Terraform && dry:
		return "planning with Terraform"
	case r.Terraform:
		return "running Terraform"
	case r.Helm:
		return "running Helm"
	}
	return "rendering"
}

// advance is runRoots for a delivery d it holds, whose roots are roots, which it moves on in place. A root it fails to
// move on stays as it is for the next pass, and the others go on.
func (s *Service) advance(ctx context.Context, d Delivery, roots []Root, pods map[uuid.UUID]runner.Pod) error {
	var errs []error
	for i := range roots {
		if roots[i].State != RootRunning && roots[i].State != RootApplying {
			continue
		}
		pod, ok := pods[roots[i].ID]
		if err := s.settle(ctx, d, &roots[i], pod, ok); err != nil {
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
		if err := s.next(ctx, d, &roots[i], states); err != nil {
			errs = append(errs, err)
		}
		states[roots[i].Name] = roots[i].State
	}
	return errors.Join(errs...)
}

// next starts a waiting root whose dependencies all succeeded, once the artifact it takes is kept, skips one that
// depends on a root that didn't, and leaves any other waiting. states is where each of the delivery's roots stands, by name.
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
	if !ready || (root.StartRetryAt != nil && s.now().Before(*root.StartRetryAt)) {
		return nil
	}
	err := s.tryRoot(ctx, d, root)
	if err == nil || ctx.Err() != nil || root.State != RootWaiting {
		return err
	}
	// It waits still, and is tried again later each time, saying so once it is stalled (jobs.NextStart).
	failed := jobs.NextStart(err, s.now(), root.StartFailedAt, root.StartAttemptCount)
	return errors.Join(err, wrapIf(s.store.FailRootStart(ctx, root.ID, failed), "keeping the failed start of delivery "+d.ID.String()+"'s root "+root.Name))
}

// tryRoot starts a waiting root whose dependencies all succeeded, once the artifact it takes is kept, and forgets a
// start of it that failed before, now that this one didn't.
func (s *Service) tryRoot(ctx context.Context, d Delivery, root *Root) error {
	if taken, err := s.takeArtifact(ctx, d, root); err != nil || !taken {
		return err
	}
	if err := s.startRoot(ctx, d, root); err != nil || root.StartFailedAt == nil {
		return err
	}
	return wrapIf(s.store.ForgetRootStart(ctx, root.ID), "forgetting the failed start of delivery "+d.ID.String()+"'s root "+root.Name)
}

// startRoot marks a root running and starts its pod, unless another controller started it first: a root runs once. A
// pod the quota refuses, or that failed to start, puts the root back to waiting for the next pass; one that can't be
// made, or that the cluster refuses, fails it, saying why.
func (s *Service) startRoot(ctx context.Context, d Delivery, root *Root) error {
	pod, why, err := s.rootPod(ctx, d, *root)
	switch {
	case err != nil:
		return err
	case why != "":
		return s.endRoot(ctx, d, root, RootFailed, because(why), false)
	}
	started, err := s.store.StartRoot(ctx, root.ID)
	switch {
	case err != nil:
		return fmt.Errorf("marking delivery %s's root %s running: %w", d.ID, root.Name, err)
	case !started:
		// Another controller started it, or the delivery ended, since this pass read it: its pod is that controller's.
		root.State = RootRunning
		return nil
	}
	root.State, root.StartedAt = RootRunning, s.now()
	switch err := s.pods.StartRender(ctx, pod); {
	case errors.Is(err, runner.ErrRefused):
		return s.endRoot(ctx, d, root, RootFailed, because("the cluster refused its pod: "+strings.TrimPrefix(err.Error(), runner.ErrRefused.Error()+": ")), false)
	case errors.Is(err, runner.ErrNoRoom):
		return s.unstartRoot(ctx, d, root, nil)
	case err != nil:
		return s.unstartRoot(ctx, d, root, &jobs.StartError{Reason: jobs.CouldNotCreatePod,
			Err: fmt.Errorf("starting the pod of delivery %s's root %s: %w", d.ID, root.Name, err)})
	}
	return nil
}

// unstartRoot puts a root whose pod didn't start, for startErr, nil when the quota had no room, back to waiting: also
// when the pass stops, which may be why it didn't, or the root would wait for a pod that never comes.
func (s *Service) unstartRoot(ctx context.Context, d Delivery, root *Root, startErr error) error {
	if err := s.store.UnstartRoot(context.WithoutCancel(ctx), root.ID); err != nil {
		return errors.Join(startErr, fmt.Errorf("putting delivery %s's root %s back to waiting: %w", d.ID, root.Name, err))
	}
	root.State = RootWaiting
	return startErr
}

// settle moves on a root that runs or applies, as its pod, which ok says it has, stands: a Kubernetes root is applied
// once its render is in, a Terraform root, an image root and a bucket root succeed with their pods, a Helm root's release is recorded as its pod reported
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
	case pod.Outcome == runner.Succeeded && (root.Terraform || root.Image || root.Bucket):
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
	failed, changed := jobs.NextPodWait(pod.Wait, root.PodWait, s.now(), root.StartedAt.Add(timeout+lateSlack))
	if !changed {
		return nil
	}
	return wrapIf(s.store.KeepRootPodWait(ctx, root.ID, failed), "keeping what the pod of delivery "+d.ID.String()+"'s root "+root.Name+" waits for")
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
// root succeeded. It keeps the root's pod's logs before it records the apply, and removes the pod last.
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
	// The logs are kept before the root ends. A delivery's page reads an ended root's logs from the archive.
	if _, err := s.keepLogs(ctx, Working{ID: root.ID, OrgID: d.OrgID, RepoID: d.RepoID}); err != nil {
		return true, err
	}
	if err := s.store.RecordRoot(ctx, root.ID, a, applied, state, reason); err != nil {
		return true, fmt.Errorf("recording the apply of delivery %s's root %s: %w", d.ID, root.Name, err)
	}
	root.State, root.Reason = state, reason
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
