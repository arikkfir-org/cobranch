package deliverer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/delivery"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/runner"
)

// remainingShown is how many of what a teardown left a reason names.
const remainingShown = 5

// startTeardown marks a claimed teardown deleting and deletes for it at once; Follow looks at it again until what its
// environment held is gone (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery.mdx,
// "Teardown").
func (s *Service) startTeardown(ctx context.Context, d Delivery) error {
	marked, err := s.store.MarkDeleting(ctx, d.ID)
	if err != nil || !marked {
		return wrapIf(err, "marking teardown "+d.ID.String()+" deleting")
	}
	return s.tearDown(ctx, d.ID)
}

// tearDown takes a teardown that deletes, unless another controller holds it, and takes its environment's roots
// apart one at a time, in the reverse of the order they deliver in: a Kubernetes root by deleting the objects it
// applied, a Helm root in a pod that uninstalls its release, and a Terraform root in a pod that destroys what it
// manages
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/delivery-reconciliation.mdx, "Roots as a
// graph"). The environment's namespace, if Cobranch made it, goes with the last of its Kubernetes roots. It ends
// Succeeded once every root is gone, Failed at a root that failed, and Failed once a root's objects outlived TeardownTimeout, when the
// environment's cluster can't be opened, or when a pod fails; until then the controller looks again after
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
	var pods map[uuid.UUID]runner.Pod
	if slices.ContainsFunc(t.Roots, func(r Root) bool { return r.Terraform || r.Helm }) {
		if pods, err = s.pods.Renders(ctx, t.OrgID); err != nil {
			return fmt.Errorf("listing organization %s's pods: %w", t.OrgID, err)
		}
		if waits, err := s.earlierDestroy(ctx, t, pods); err != nil || waits {
			return err
		}
	}
	for i := range t.Roots {
		root := &t.Roots[i]
		switch {
		case root.State == RootSucceeded:
			continue
		case root.State.ended():
			// A root that failed, whose teardown a controller didn't get to end: nothing goes on past it.
			return s.endTeardown(ctx, t, t.holding(root, nil), code.DeliveryFailed, rootFailure(*root))
		}
		gone := false
		switch {
		case root.Terraform:
			gone, err = s.destroyRoot(ctx, t, root, pods)
		case root.Helm:
			gone, err = s.uninstallRoot(ctx, t, root, pods)
		default:
			gone, err = s.deleteRoot(ctx, t, root)
		}
		if err != nil || !gone {
			return err
		}
	}
	return s.endTeardown(ctx, t, nil, code.DeliverySucceeded, "")
}

// earlierDestroy waits for the pod of t's own key, in which a controller of an earlier version destroys all of t's
// Terraform roots at once, and answers whether t waits for it: two pods must not destroy one root at once. Once
// that pod ended, it keeps its logs and removes it, and t's roots go on one at a time: destroying what is gone
// already changes nothing.
func (s *Service) earlierDestroy(ctx context.Context, t Teardown, pods map[uuid.UUID]runner.Pod) (bool, error) {
	pod, ok := pods[t.ID]
	switch {
	case !ok:
		return false, nil
	case pod.Outcome != runner.Succeeded && pod.Outcome != runner.Failed:
		return true, wrapIf(s.store.LookAgain(ctx, t.ID, s.now().Add(s.settings.HealthEvery)), "holding teardown "+t.ID.String())
	}
	w := Working{ID: t.ID, OrgID: t.OrgID, RepoID: t.RepoID, Number: t.Number, Kind: code.Teardown, State: code.DeliveryDeleting}
	if _, err := s.keepLogs(ctx, w); err != nil {
		return false, err
	}
	return false, wrapIf(s.pods.RemoveRender(ctx, t.OrgID, t.ID), "removing teardown "+t.ID.String()+"'s pod")
}

// deleteRoot deletes what a Kubernetes root of t's environment applied and the cluster still holds, and then, for
// the last of t's Kubernetes roots, the environment's namespace if Cobranch made it. It reports whether all of that
// is gone, the root then succeeded. While it isn't, it has held the teardown for the controller to look again, or
// ended it Failed. Each look, the root keeps those of its objects the cluster no longer holds, pruned.
func (s *Service) deleteRoot(ctx context.Context, t Teardown, root *Root) (bool, error) {
	objects := t.objectsOf(root.Name)
	target, why, err := s.open(ctx, t.Environment)
	switch {
	case err != nil:
		return false, err
	case why == noCluster && len(objects) == 0:
		// Nothing was ever applied where this installation no longer reaches: there is nothing to delete.
		return true, s.endRoot(ctx, t.delivery(), root, RootSucceeded, because(""), false)
	case why != "":
		return false, s.endTeardown(ctx, t, t.holding(root, objects), code.DeliveryFailed, why)
	}
	if root.State == RootWaiting {
		// A teardown is one controller's while it holds it: the root is this pass's to take apart, whether or not it
		// marked it running.
		if _, err := s.store.StartRoot(ctx, root.ID); err != nil {
			return false, fmt.Errorf("marking teardown %s's root %s running: %w", t.ID, root.Name, err)
		}
		root.State, root.StartedAt = RootRunning, s.now()
	}
	gone, remaining, err := target.Teardown(ctx, t.Environment, objects)
	// Each look adds those it finds gone to what the looks before found: one deleted stays listed, though a later look
	// can't read it or someone recreated it since.
	if len(gone) > 0 {
		if keepErr := s.store.KeepRootObjects(ctx, root.ID, prunedOf(objects, gone)); keepErr != nil {
			return false, fmt.Errorf("keeping what teardown %s's root %s deleted: %w", t.ID, root.Name, keepErr)
		}
	}
	if len(remaining) > 0 {
		return false, s.lookAgain(ctx, t, root, remaining, wrapIf(err, "deleting environment "+t.Environment.ID.String()+"'s objects"))
	}
	// A failure that left nothing behind changes nothing: what it failed to delete is gone all the same.
	if t.lastKubernetes(root) {
		gone, err := target.Release(ctx, t.Environment)
		switch {
		case err != nil:
			return false, s.lookAgain(ctx, t, root, nil, fmt.Errorf("deleting environment %s's namespace: %w", t.Environment.ID, err))
		case !gone:
			return false, s.lookAgain(ctx, t, root, nil, nil)
		}
	}
	return true, s.endRoot(ctx, t.delivery(), root, RootSucceeded, because(""), false)
}

// destroyRoot follows the pod that destroys what a Terraform root of t's environment manages, in the environment's
// workspace, at the commit the environment last delivered, and reports whether it is destroyed, the root then
// succeeded. It starts the pod when there is none: one that vanished is started again, as destroying what is gone
// already changes nothing. A pod that failed, or outlived TerraformTimeout, fails the root and ends t Failed,
// saying why.
func (s *Service) destroyRoot(ctx context.Context, t Teardown, root *Root, pods map[uuid.UUID]runner.Pod) (bool, error) {
	pod, ok := pods[root.ID]
	switch {
	case root.State == RootWaiting || !ok:
		return false, s.startDestroy(ctx, t, root)
	case pod.Outcome == runner.Succeeded:
		return true, s.endRoot(ctx, t.delivery(), root, RootSucceeded, because(""), true)
	case pod.Outcome == runner.Failed:
		return false, s.failRoot(ctx, t, root, func(logs map[string][]byte) string { return podFailure(logs, pod.Reason) }, true)
	case s.now().Sub(root.StartedAt) > s.settings.TerraformTimeout+lateSlack:
		return false, s.failRoot(ctx, t, root, because("destroying it timed out after "+s.settings.TerraformTimeout.String()), true)
	}
	return false, wrapIf(s.store.LookAgain(ctx, t.ID, s.now().Add(s.settings.HealthEvery)), "holding teardown "+t.ID.String())
}

// uninstallRoot follows the pod that uninstalls the release of a Helm root of t's environment, and reports whether
// the release is gone, the root then succeeded, with the environment's namespace when the root is the last of its
// Kubernetes roots and Cobranch made it. It starts the pod when there is none: one that vanished is started again, as
// uninstalling a release that is gone changes nothing. A pod that failed, or outlived its timeout, fails the root and
// ends t Failed, saying why.
func (s *Service) uninstallRoot(ctx context.Context, t Teardown, root *Root, pods map[uuid.UUID]runner.Pod) (bool, error) {
	pod, ok := pods[root.ID]
	timeout := s.rootTimeout(*root)
	switch {
	case root.State == RootWaiting || !ok:
		return false, s.startUninstall(ctx, t, root, timeout)
	case pod.Outcome == runner.Failed:
		return false, s.failRoot(ctx, t, root, func(logs map[string][]byte) string { return podFailure(logs, pod.Reason) }, true)
	case pod.Outcome != runner.Succeeded && s.now().Sub(root.StartedAt) > timeout+lateSlack:
		return false, s.failRoot(ctx, t, root, because("uninstalling its release timed out after "+timeout.String()), true)
	case pod.Outcome != runner.Succeeded:
		return false, wrapIf(s.store.LookAgain(ctx, t.ID, s.now().Add(s.settings.HealthEvery)), "holding teardown "+t.ID.String())
	}
	if t.lastKubernetes(root) {
		target, why, err := s.open(ctx, t.Environment)
		switch {
		case err != nil:
			return false, err
		case why != "":
			return false, s.endTeardown(ctx, t, t.holding(root, nil), code.DeliveryFailed, why)
		}
		gone, err := target.Release(ctx, t.Environment)
		switch {
		case err != nil:
			return false, s.lookAgain(ctx, t, root, nil, fmt.Errorf("deleting environment %s's namespace: %w", t.Environment.ID, err))
		case !gone:
			return false, s.lookAgain(ctx, t, root, nil, nil)
		}
	}
	var left []Object
	if root.Report != nil {
		left = root.Report.Objects
	}
	// The logs are kept before the root ends. A delivery's page reads an ended root's logs from the archive.
	if _, err := s.keepLogs(ctx, Working{ID: root.ID, OrgID: t.OrgID, RepoID: t.RepoID}); err != nil {
		return false, err
	}
	if err := s.store.ForgetRelease(ctx, root.ID, t.Environment, root.Release, left); err != nil {
		return false, fmt.Errorf("forgetting teardown %s's release %s: %w", t.ID, root.Release, err)
	}
	root.State = RootSucceeded
	return true, wrapIf(s.pods.RemoveRender(ctx, t.OrgID, root.ID), "removing the pod of teardown "+t.ID.String()+"'s root "+root.Name)
}

// startUninstall starts the pod that uninstalls the release of a Helm root of t's, marks the root running, and holds
// t until the controller looks again. A pod the installation can't run, or the cluster refuses, fails the root and
// ends t Failed, saying why; one the quota refuses waits.
func (s *Service) startUninstall(ctx context.Context, t Teardown, root *Root, timeout time.Duration) error {
	switch {
	case !s.settings.RunsPods:
		return s.failRoot(ctx, t, root, because(noPods), false)
	case s.settings.ClusterRouteURL == "":
		return s.failRoot(ctx, t, root, because(noRoute), false)
	}
	token, err := s.token(ctx, t.ID, root.ID, timeout)
	if err != nil {
		return err
	}
	env := s.helmEnv(s.deliveryURL(t.OrgSlug, t.RepoSlug, t.Number))
	env["COBRANCH_TOKEN"] = token
	if err := s.pods.Prepare(ctx, t.OrgID); err != nil {
		return &jobs.StartError{Reason: jobs.CouldNotPrepareNamespace, Err: fmt.Errorf("preparing teardown %s's job namespace: %w", t.ID, err)}
	}
	err = s.pods.StartRender(ctx, Render{ID: root.ID, OrgID: t.OrgID, Args: uninstallArgs(*root, false), Env: env,
		MaskedValues: []string{token}, Timeout: timeout, Subject: t.subject(*root)})
	return s.started(ctx, t, root, err)
}

// started follows the start of the pod that takes a root of t's apart, as err says it went: a pod the cluster refuses
// fails the root and ends t Failed, one the quota refuses waits, and one that started marks the root running. Then it
// holds t until the controller looks again.
func (s *Service) started(ctx context.Context, t Teardown, root *Root, err error) error {
	switch {
	case errors.Is(err, runner.ErrRefused):
		return s.failRoot(ctx, t, root, because("the cluster refused its pod: "+strings.TrimPrefix(err.Error(), runner.ErrRefused.Error()+": ")), false)
	case errors.Is(err, runner.ErrNoRoom):
	case err != nil:
		return fmt.Errorf("starting the pod of teardown %s's root %s: %w", t.ID, root.Name, err)
	case root.State == RootWaiting:
		if _, err := s.store.StartRoot(ctx, root.ID); err != nil {
			return fmt.Errorf("marking teardown %s's root %s running: %w", t.ID, root.Name, err)
		}
	}
	return wrapIf(s.store.LookAgain(ctx, t.ID, s.now().Add(s.settings.HealthEvery)), "holding teardown "+t.ID.String())
}

// startDestroy starts the pod that destroys a Terraform root of t's, marks the root running, and holds t until the
// controller looks again. A pod the installation can't run, or the cluster refuses, fails the root and ends t
// Failed, saying why; one the quota refuses waits.
func (s *Service) startDestroy(ctx context.Context, t Teardown, root *Root) error {
	one, planned := terraformRoot(t.Terraform, root.Name)
	switch {
	case !s.settings.RunsPods:
		return s.failRoot(ctx, t, root, because(noPods), false)
	case s.settings.GitURL == "":
		return s.failRoot(ctx, t, root, because(noGit), false)
	case !planned:
		return s.failRoot(ctx, t, root, because("the environment holds no Terraform root of that name"), false)
	}
	pod, masked, why, err := s.terraformPod(ctx, t.Environment, one, delivery.TerraformDestroy, s.deliveryURL(t.OrgSlug, t.RepoSlug, t.Number))
	switch {
	case err != nil:
		return err
	case why != "":
		return s.failRoot(ctx, t, root, because(why), false)
	}
	token, err := s.token(ctx, t.ID, root.ID, s.settings.TerraformTimeout)
	if err != nil {
		return err
	}
	env := map[string]string{"COBRANCH_TOKEN": token, "COBRANCH_SHA": t.Terraform.Commit, "COBRANCH_GIT_URL": s.gitURL(t.OrgSlug, t.RepoSlug)}
	if err := s.pods.Prepare(ctx, t.OrgID); err != nil {
		return &jobs.StartError{Reason: jobs.CouldNotPrepareNamespace, Err: fmt.Errorf("preparing teardown %s's job namespace: %w", t.ID, err)}
	}
	subject := t.subject(*root)
	subject.SHA = t.Terraform.Commit
	err = s.pods.StartRender(ctx, Render{ID: root.ID, OrgID: t.OrgID, Env: env, MaskedValues: append(masked, token), Timeout: s.settings.TerraformTimeout,
		Checkout: true, Terraform: pod, Subject: subject})
	return s.started(ctx, t, root, err)
}

// failRoot fails a Terraform or Helm root of t's for the reason its pod's logs give, if it had a pod, and ends t Failed,
// naming the root and the reason, its environment holding what the roots not yet taken apart applied.
func (s *Service) failRoot(ctx context.Context, t Teardown, root *Root, why func(logs map[string][]byte) string, hadPod bool) error {
	if err := s.endRoot(ctx, t.delivery(), root, RootFailed, why, hadPod); err != nil {
		return err
	}
	return s.endTeardown(ctx, t, t.holding(root, nil), code.DeliveryFailed, rootFailure(*root))
}

// rootFailure is why a teardown failed with root: the root's reason, after its name unless the reason names it, as
// that of a pod that failed does in its own words.
func rootFailure(root Root) string {
	if strings.Contains(root.Reason, "root "+root.Name+":") {
		return root.Reason
	}
	return "root " + root.Name + ": " + root.Reason
}

// lookAgain fails t once a Kubernetes root's objects outlived TeardownTimeout, naming what remains of them, or the
// namespace when nothing else does, and otherwise holds it until the controller looks again; lastErr is why this
// pass didn't finish, if it failed.
func (s *Service) lookAgain(ctx context.Context, t Teardown, root *Root, remaining []Object, lastErr error) error {
	if s.now().Sub(root.StartedAt) < s.settings.TeardownTimeout {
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
	return s.endTeardown(ctx, t, t.holding(root, remaining), code.DeliveryFailed, reason)
}

// endTeardown ends t in state with reason, its environment holding remaining.
func (s *Service) endTeardown(ctx context.Context, t Teardown, remaining []Object, state code.DeliveryState, reason string) error {
	if err := s.store.EndTeardown(ctx, t, remaining, state, reason); err != nil {
		return fmt.Errorf("ending teardown %s: %w", t.ID, err)
	}
	return nil
}

// delivery is t as the delivery its roots are of.
func (t Teardown) delivery() Delivery {
	return Delivery{ID: t.ID, OrgID: t.OrgID, RepoID: t.RepoID, Number: t.Number, Kind: code.Teardown}
}

// kubernetesRoot is the one of t's roots that deletes o: the Kubernetes root that applied it, or the one without a
// name for an object no root of t's did; false when t has neither.
func (t Teardown) kubernetesRoot(o Object) (Root, bool) {
	unnamed, ok := Root{}, false
	for _, r := range t.Roots {
		switch {
		case r.Terraform:
		case r.Name == o.Root:
			return r, true
		case r.Name == "":
			unnamed, ok = r, true
		}
	}
	return unnamed, ok
}

// objectsOf is what t's environment holds that the Kubernetes root named name deletes.
func (t Teardown) objectsOf(name string) []Object {
	var objects []Object
	for _, o := range t.Inventory {
		if r, ok := t.kubernetesRoot(o); ok && r.Name == name {
			objects = append(objects, o)
		}
	}
	return objects
}

// lastKubernetes is whether root is the last of t's Kubernetes roots, with which the environment's namespace goes.
func (t Teardown) lastKubernetes(root *Root) bool {
	last := uuid.Nil
	for _, r := range t.Roots {
		if !r.Terraform {
			last = r.ID
		}
	}
	return last == root.ID
}

// holding is what t's environment still holds while root is taken apart: remaining of root's own objects, and all
// that the Kubernetes roots not yet taken apart applied.
func (t Teardown) holding(root *Root, remaining []Object) []Object {
	left := map[string]bool{}
	for _, o := range remaining {
		left[o.key()] = true
	}
	var objects []Object
	for _, o := range t.Inventory {
		r, ok := t.kubernetesRoot(o)
		switch {
		case ok && r.ID == root.ID:
			ok = left[o.key()]
		case ok:
			ok = r.State != RootSucceeded
		default:
			ok = true
		}
		if ok {
			objects = append(objects, o)
		}
	}
	return objects
}

// TeardownRoots plans the roots a teardown takes apart, in order: the reverse of the order they deliver in, so that
// what depends on a root goes before it. They are the Terraform roots the environment holds, terraform's, the Helm
// roots of the releases it holds, releases, and the Kubernetes roots that applied what it holds, inventory, each
// depending on what dependsOn says by its name. The objects no Kubernetes root applied go first, under a root without
// a name, which also stands for the namespace of an environment that holds no object.
func TeardownRoots(inventory []Object, terraform *Terraform, releases []Release, namespace string, dependsOn map[string][]string) []Root {
	var roots []Root
	names := map[string]bool{}
	if terraform != nil {
		for _, r := range terraform.Roots {
			roots, names[r.Name] = append(roots, Root{Name: r.Name, Terraform: true, DependsOn: r.DependsOn}), true
		}
	}
	for _, r := range releases {
		if !names[r.Root] {
			roots, names[r.Root] = append(roots, Root{Name: r.Root, Helm: true, Release: r, DependsOn: dependsOn[r.Root]}), true
		}
	}
	unnamed, kubernetes := false, len(releases) > 0
	for _, o := range inventory {
		switch {
		case o.Root == "" || slices.ContainsFunc(roots, func(r Root) bool { return r.Terraform && r.Name == o.Root }):
			unnamed = true
		case !names[o.Root]:
			roots, names[o.Root], kubernetes = append(roots, Root{Name: o.Root, DependsOn: dependsOn[o.Root]}), true, true
		}
	}
	roots = InDependencyOrder(roots, func(r Root) string { return r.Name }, func(r Root) []string { return r.DependsOn })
	slices.Reverse(roots)
	if unnamed || (!kubernetes && namespace != "") {
		roots = slices.Insert(roots, 0, Root{})
	}
	for i := range roots {
		roots[i].DependsOn, roots[i].State = nil, RootWaiting
	}
	return roots
}

// InDependencyOrder is items with each after those it depends on, by name, and otherwise in the order they came.
// Items that depend on each other in a circle keep their order, last.
func InDependencyOrder[T any](items []T, name func(T) string, dependsOn func(T) []string) []T {
	ordered, placed, listed := make([]T, 0, len(items)), map[string]bool{}, map[string]bool{}
	for _, item := range items {
		listed[name(item)] = true
	}
	for len(ordered) < len(items) {
		before := len(ordered)
		for _, item := range items {
			ready := !slices.ContainsFunc(dependsOn(item), func(n string) bool { return listed[n] && !placed[n] })
			if !placed[name(item)] && ready {
				ordered, placed[name(item)] = append(ordered, item), true
			}
		}
		if len(ordered) == before {
			for _, item := range items {
				if !placed[name(item)] {
					ordered, placed[name(item)] = append(ordered, item), true
				}
			}
		}
	}
	return ordered
}
