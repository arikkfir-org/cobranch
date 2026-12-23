package deliverer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
)

// apply takes w's apply and delivers it, answering whether it took it: it doesn't when w neither rendered, nor is a
// queued resync, nor had its apply left by a controller. It keeps its lease on the apply while it delivers, and stops
// once another controller holds it. Then, for a commit's, it keeps w's render pod's logs and removes the pod, which
// Sweep does later when that fails.
func (s *Service) apply(ctx context.Context, w Working) (bool, error) {
	leaseUntil := s.leaseUntil()
	a, ok, err := s.store.TakeApply(ctx, w.ID, leaseUntil)
	if err != nil {
		return false, fmt.Errorf("taking delivery %s's apply: %w", w.ID, err)
	}
	if !ok {
		return false, nil
	}
	var o Outcome
	_, err = s.keepLease(ctx, w.ID, leaseUntil, func(ctx context.Context) (err error) {
		if o, err = s.outcome(ctx, a); err != nil {
			return err
		}
		// The controller stops, or another holds the apply: whoever takes it once its lease lapses applies it again.
		return wrapIf(ctx.Err(), "applying delivery "+w.ID.String())
	})
	if err != nil {
		return true, err
	}
	o.Inventory = rooted(o.Inventory, a.Inventory)
	if err := s.store.Record(ctx, o); err != nil {
		return true, fmt.Errorf("recording delivery %s's apply: %w", w.ID, err)
	}
	if a.Kind == code.Resync {
		return true, nil
	}
	if _, err := s.keepLogs(ctx, w); err != nil {
		return true, err
	}
	return true, wrapIf(s.pods.RemoveRender(ctx, w.OrgID, w.ID), "removing delivery "+w.ID.String()+"'s render pod")
}

// outcome opens a's cluster and delivers a there, or fails it, saying why it can't: a resync that finds no render, or
// a cluster the controller can't reach.
func (s *Service) outcome(ctx context.Context, a Apply) (Outcome, error) {
	if !a.Rendered {
		return failure(a, a.Inventory, "no delivery of a commit to this environment succeeded, so there is no render to apply again"), nil
	}
	if a.DryRun {
		return s.observed(ctx, a)
	}
	if a.Namespace == "" {
		// An environment of Terraform roots alone renders nothing: its pod applied them, and there is no cluster to open.
		return Outcome{Apply: a, Inventory: a.Inventory, Health: code.Healthy, State: code.DeliverySucceeded,
			Report: code.AnnotationInput{Status: code.AnnotationSuccessful, Summary: "Applied"}}, nil
	}
	target, why, err := s.open(ctx, a.environment())
	switch {
	case err != nil:
		// Whoever takes the apply once its lease lapses tries again.
		return Outcome{}, err
	case why != "":
		return failure(a, a.Inventory, why), nil
	}
	return s.deliver(ctx, target, a), nil
}

// observed is the outcome of a dry delivery, which applies nothing: it compares a's render with its environment's
// cluster, as the schedule does, and succeeds saying what an apply would change, with the Terraform roots whose plans
// hold changes, the tags its image roots would copy to, the objects its bucket roots would write and what its Helm roots' dry runs would change; the
// environment then keeps what it held. A cluster it can't open or compare with fails it.
func (s *Service) observed(ctx context.Context, a Apply) (Outcome, error) {
	differences := make([]string, 0, len(a.PlannedTerraformRoots)+len(a.ImageChanges)+len(a.BucketChanges))
	for _, name := range a.PlannedTerraformRoots {
		differences = append(differences, "Terraform root "+name+" would change")
	}
	o := Outcome{Apply: a, Inventory: a.Inventory, Health: code.Healthy, State: code.DeliverySucceeded, TerraformDrifted: len(differences) > 0,
		ImagesDrifted: len(a.ImageChanges) > 0, BucketsDrifted: len(a.BucketChanges) > 0,
		Report: code.AnnotationInput{Status: code.AnnotationSuccessful, Summary: "Dry run: nothing would change"}}
	differences = append(append(differences, a.ImageChanges...), a.BucketChanges...)
	if a.Namespace != "" {
		o.Health = a.Health
		target, why, err := s.open(ctx, a.environment())
		switch {
		case err != nil:
			return Outcome{}, err
		case why != "":
			return failure(a, a.Inventory, why), nil
		}
		found, err := target.Drift(ctx, a.environment(), a.Manifests)
		if err != nil {
			return failure(a, a.Inventory, "comparing the render with the cluster failed: "+err.Error()), nil
		}
		o.KubernetesDrifted = len(found) > 0 || len(a.ReleaseChanges) > 0
		differences = append(differences, found...)
		differences = append(differences, a.ReleaseChanges...)
	}
	if len(differences) > 0 {
		o.Reason = "dry run: " + strings.TrimPrefix(driftReason(differences), "drift: ")
		o.Report.Summary = capitalize(o.Reason)
	}
	return o, nil
}

// deliver applies a's render to its environment's namespace, which it prepares first, prunes what the render stopped
// holding, and reads the health of what it applied and of what the environment's Helm releases hold, which it keeps
// and never prunes: Helm deletes what a release stops holding. An apply that fails partway adds what it applied to the
// environment's inventory and prunes nothing, and a prune that fails keeps what it didn't delete there, so nothing
// applied is ever forgotten.
func (s *Service) deliver(ctx context.Context, target Target, a Apply) Outcome {
	env := a.environment()
	released, previous := releaseObjects(a.Inventory, a.Releases)
	if err := target.Prepare(ctx, env); err != nil {
		return failure(a, a.Inventory, "preparing namespace "+a.Namespace+" failed: "+unrefused(err))
	}
	appliedObjects, err := target.Apply(ctx, env, a.Manifests)
	switch {
	case errors.Is(err, ErrRefused):
		return failure(a, Merge(a.Inventory, appliedObjects), "the cluster refused the render: "+unrefused(err))
	case err != nil:
		return failure(a, Merge(a.Inventory, appliedObjects), "applying failed: "+err.Error())
	}
	pruned, err := target.Prune(ctx, env, previous, appliedObjects)
	pruned = prunedOf(previous, pruned)
	if err != nil {
		o := failure(a, Merge(appliedObjects, a.Inventory), "applied, but deleting what the render no longer holds failed: "+err.Error())
		o.Pruned = pruned
		return o
	}
	held := Merge(appliedObjects, released)
	liveObjects, health, err := target.Health(ctx, held)
	if err != nil {
		liveObjects, health = held, code.Unknown
	}
	return Outcome{Apply: a, Inventory: liveObjects, Pruned: pruned, Health: health, State: code.DeliverySucceeded, Report: report(health, liveObjects)}
}

// prunedOf is pruned as a delivery records it: each object pruned, under the root previous holds it under.
func prunedOf(previous, pruned []Object) []Object {
	roots := map[string]string{}
	for _, o := range previous {
		roots[o.key()] = o.Root
	}
	for i := range pruned {
		pruned[i].Root, pruned[i].Action = roots[pruned[i].key()], code.ActionPruned
	}
	return pruned
}

// unrefused is err's message without ErrRefused's name, which the reason says in its own words.
func unrefused(err error) string {
	return strings.TrimPrefix(err.Error(), ErrRefused.Error()+": ")
}

// failure is the outcome of a delivery that failed for reason, its environment then holding inventory.
func failure(a Apply, inventory []Object, reason string) Outcome {
	return Outcome{Apply: a, Inventory: inventory, Health: a.Health, State: code.DeliveryFailed, Reason: reason,
		Report: code.AnnotationInput{Status: code.AnnotationFailed, Summary: capitalize(reason)}}
}

// Merge is first, each object as later holds it where later has it too, and then what later holds that first
// doesn't, in order: an inventory with what an apply added to it.
func Merge(first, later []Object) []Object {
	out := make([]Object, 0, len(first)+len(later))
	at := map[string]int{}
	for _, o := range first {
		at[o.key()] = len(out)
		out = append(out, o)
	}
	for _, o := range later {
		if i, ok := at[o.key()]; ok {
			out[i] = o
			continue
		}
		at[o.key()] = len(out)
		out = append(out, o)
	}
	return out
}

// rooted is objects, each that names no root with the root earlier's object of its key names: an apply of a whole
// render keeps which root applied each object.
func rooted(objects, earlier []Object) []Object {
	roots := map[string]string{}
	for _, o := range earlier {
		roots[o.key()] = o.Root
	}
	out := slices.Clone(objects)
	for i := range out {
		if out[i].Root == "" {
			out[i].Root = roots[out[i].key()]
		}
	}
	return out
}

// report is the annotation of a delivery that succeeded, as its environment's health stands: Successful once Healthy,
// Failed with the first degraded object's message once Degraded, and In progress until either.
func report(health code.Health, objects []Object) code.AnnotationInput {
	switch health {
	case code.Healthy:
		return code.AnnotationInput{Status: code.AnnotationSuccessful, Summary: "Healthy"}
	case code.Degraded:
		summary := "Degraded"
		for _, o := range objects {
			if o.Health == code.Degraded {
				summary += ": " + o.String()
				if o.Message != "" {
					summary += ": " + o.Message
				}
				break
			}
		}
		return code.AnnotationInput{Status: code.AnnotationFailed, Summary: summary}
	}
	return code.AnnotationInput{Status: code.AnnotationInProgress, Summary: capitalize(string(health))}
}

// readHealth reads again the health of each environment that is Progressing and wasn't read within HealthEvery, and
// records it, its revision's annotation following it. It goes on past an environment it fails to read, and leaves one
// whose cluster it can't open as it stands.
func (s *Service) readHealth(ctx context.Context) error {
	envs, err := s.store.Progressing(ctx)
	if err != nil {
		return fmt.Errorf("listing the environments that are progressing: %w", err)
	}
	s.keepRead(envs)
	var errs []error
	for _, env := range envs {
		if !s.due(env.ID) {
			continue
		}
		if err := s.readEnvironment(ctx, env); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// readEnvironment reads one environment's health and records it.
func (s *Service) readEnvironment(ctx context.Context, env Environment) error {
	target, why, err := s.open(ctx, env)
	switch {
	case err != nil:
		return err
	case why != "":
		s.markRead(env.ID)
		return nil
	}
	objects, err := s.store.Objects(ctx, env.ID)
	if err != nil {
		return fmt.Errorf("listing environment %s's objects: %w", env.ID, err)
	}
	liveObjects, health, err := target.Health(ctx, objects)
	if err != nil {
		return fmt.Errorf("reading environment %s's health: %w", env.ID, err)
	}
	if err := s.store.SetHealth(ctx, env.ID, liveObjects, health, report(health, liveObjects)); err != nil {
		return fmt.Errorf("recording environment %s's health: %w", env.ID, err)
	}
	s.markRead(env.ID)
	return nil
}

// markRead records that the environment's health was just read, or looked at.
func (s *Service) markRead(id uuid.UUID) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.lastHealthRead[id] = s.now()
}

// due reports whether the environment's health wasn't read within HealthEvery.
func (s *Service) due(id uuid.UUID) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	at, ok := s.lastHealthRead[id]
	return !ok || s.now().Sub(at) >= s.settings.HealthEvery
}

// keepRead forgets when it read the environments that are no longer Progressing.
func (s *Service) keepRead(envs []Environment) {
	s.mu.Lock()
	defer s.mu.Unlock()
	live := make(map[uuid.UUID]bool, len(envs))
	for _, e := range envs {
		live[e.ID] = true
	}
	for id := range s.lastHealthRead {
		if !live[id] {
			delete(s.lastHealthRead, id)
		}
	}
}

// capitalize starts s with a capital letter, as an annotation's summary does.
func capitalize(s string) string {
	r, size := utf8.DecodeRuneInString(s)
	if r == utf8.RuneError {
		return s
	}
	return string(unicode.ToUpper(r)) + s[size:]
}
