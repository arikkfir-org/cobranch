package deliverer_test

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/runner"
	"cobranch.dev/internal/services/secrets"
)

var now = time.Date(2026, 11, 2, 9, 0, 0, 0, time.UTC)

// world is the deliveries, the job namespaces' render pods and the cluster in memory, and what the Service did to
// them, in order.
type world struct {
	events []string
	// listedRepositoryIDs are the repositories the operator lets into the installation's own cluster.
	listedRepositoryIDs []uuid.UUID
	// doing is what SayDoing last said a delivery's roots are doing.
	doing string
	// moveRefusal is why MoveToOwnCluster moves no environment, empty when it does.
	moveRefusal string
	// The store's: the queued deliveries, those that work, the applies TakeApply answers, where each stands, the
	// tokens, the Progressing environments and their objects, and what was recorded.
	queued   []deliverer.Delivery
	working  []deliverer.Working
	applies  map[uuid.UUID]deliverer.Apply
	standing map[uuid.UUID]deliverer.Standing
	tokens   map[uuid.UUID]time.Time
	// tokenRoots are the roots whose pods hold each token, by its hash, and routes the Helm roots that run, by ID.
	tokenRoots  map[string]uuid.UUID
	routes      map[uuid.UUID]deliverer.Route
	progressing []deliverer.Environment
	objects     map[uuid.UUID][]deliverer.Object
	recorded    []deliverer.Outcome
	// pruned are the objects RecordRelease was told its release's root pruned.
	pruned []deliverer.Object
	// held are the rendering deliveries HoldRoots answers, with their roots as they stand, rootApplies the applies
	// TakeRootApply answers, by root, and joinWhy why JoinRenders can't.
	held map[uuid.UUID]*deliverer.Held
	// keeper is the run that keeps the artifact an image root takes, and keptImages the image roots kept since.
	keeper      runner.Keeper
	keptImages  map[uuid.UUID]deliverer.Images
	keptBuckets map[uuid.UUID]deliverer.Buckets
	rootApplies map[uuid.UUID]deliverer.RootApply
	joinWhy     string
	// startedElsewhere are the roots another controller starts once HoldRoots answered, keepLost whether KeepLease
	// finds another controller holding the delivery, and routesClosedAt when ReleaseRoutesClosed answers the release's
	// earlier roots lost the cluster route, zero when one may still reach it.
	startedElsewhere []string
	keepLost         bool
	routesClosedAt   time.Time
	// superseded is a delivery that ended while its pod was made: MarkRendering finds it no longer queued, and Drifted
	// an environment a delivery waits for.
	superseded bool
	// observations are the environments Schedule answers to be compared, scheduleErr what it fails with, and
	// differences what the cluster answers for each namespace: an error for one that is "unreachable".
	observations []deliverer.Observation
	scheduleErr  error
	differences  map[string][]string
	// The pods': each organization's render pods, what was started, and what starting answers.
	pods     map[uuid.UUID]map[uuid.UUID]runner.Pod
	started  []deliverer.Render
	startErr error
	// namespaceErr is what preparing an organization's job namespace fails with, and failedStarts the failed starts
	// the Service kept, in order.
	namespaceErr error
	failedStarts []jobs.FailedStart
	logs         map[string][]byte
	// The cluster's: what each call answers.
	prepareErr, applyErr, pruneErr, healthErr, capErr error
	applied                                           []deliverer.Object
	// applyTakes is how long Apply takes, unless its context ends first.
	applyTakes time.Duration
	health     code.Health
	healths    map[string]code.Health
	// The teardowns': those TakeTeardown answers, what their environment holds, what of it the cluster no longer
	// holds and what remains, and whether the namespace is gone.
	teardowns   map[uuid.UUID]deliverer.Teardown
	inventory   []deliverer.Object
	gone        []deliverer.Object
	remaining   []deliverer.Object
	teardownErr error
	released    bool
	releaseErr  error
	// The other clusters': the kubeconfigs targets read, what reading one answers, and what opening one does.
	kubeconfigs map[uuid.UUID][]byte
	secretErr   error
	openErr     error
	// The Helm releases each environment holds, by its ID, and how the cluster differs from each, by its name.
	releases           map[uuid.UUID][]deliverer.Release
	releaseDifferences map[string][]string
	// The charts': the newest version each chart's range admits, by its chart, what reading one fails with, and the
	// charts whose reads hang until their context ends; and the environments the look at version ranges reads.
	newestCharts      map[string]string
	chartsErr         error
	hangingCharts     map[string]bool
	rangeObservations []deliverer.Observation

	// mu guards events, which the controller's lease keeper adds to while a pass works.
	mu sync.Mutex
}

func newWorld() *world {
	return &world{applies: map[uuid.UUID]deliverer.Apply{}, standing: map[uuid.UUID]deliverer.Standing{}, tokens: map[uuid.UUID]time.Time{},
		objects: map[uuid.UUID][]deliverer.Object{}, pods: map[uuid.UUID]map[uuid.UUID]runner.Pod{}, health: code.Healthy,
		logs:      map[string][]byte{"checkout": []byte("Checked out.\n"), "render": []byte("Rendering chart.\n")},
		teardowns: map[uuid.UUID]deliverer.Teardown{}, released: true, kubeconfigs: map[uuid.UUID][]byte{},
		held: map[uuid.UUID]*deliverer.Held{}, rootApplies: map[uuid.UUID]deliverer.RootApply{}, tokenRoots: map[string]uuid.UUID{},
		routes: map[uuid.UUID]deliverer.Route{}, releases: map[uuid.UUID][]deliverer.Release{}, keptImages: map[uuid.UUID]deliverer.Images{},
		keptBuckets: map[uuid.UUID]deliverer.Buckets{}}
}

func (w *world) log(format string, args ...any) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.events = append(w.events, fmt.Sprintf(format, args...))
}

// store is the world's deliverer.Store.
type store struct{ *world }

func (s store) Claim(_ context.Context, leaseUntil time.Time) (deliverer.Delivery, bool, error) {
	if len(s.queued) == 0 {
		return deliverer.Delivery{}, false, nil
	}
	d := s.queued[0]
	s.queued = s.queued[1:]
	s.log("claimed #%d until %s", d.Number, leaseUntil.Format(time.TimeOnly))
	return d, true, nil
}

func (s store) Token(_ context.Context, deliveryID, rootID uuid.UUID, hash []byte, hint string, expiresAt time.Time) error {
	if len(hash) == 0 || hint == "" || rootID == uuid.Nil {
		return errors.New("no delivery token")
	}
	s.tokens[deliveryID] = expiresAt
	s.tokenRoots[string(hash)] = rootID
	return nil
}

func (s store) Route(_ context.Context, tokenHash []byte) (deliverer.Route, bool, error) {
	r, ok := s.routes[s.tokenRoots[string(tokenHash)]]
	return r, ok, nil
}

func (s store) RouteOpen(_ context.Context, _, rootID uuid.UUID) (bool, error) {
	_, ok := s.routes[rootID]
	return ok, nil
}

func (s store) HoldRoots(_ context.Context, deliveryID uuid.UUID, leaseUntil time.Time) (deliverer.Held, bool, error) {
	h, ok := s.held[deliveryID]
	if !ok {
		return deliverer.Held{}, false, nil
	}
	s.log("holding #%d's roots until %s", h.Delivery.Number, leaseUntil.Format(time.TimeOnly))
	held := deliverer.Held{Delivery: h.Delivery, Roots: slices.Clone(h.Roots)}
	for i := range h.Roots {
		if slices.Contains(s.startedElsewhere, h.Roots[i].Name) {
			h.Roots[i].State = deliverer.RootRunning
		}
	}
	return held, true, nil
}

func (s store) KeepLease(_ context.Context, _ uuid.UUID, heldUntil, leaseUntil time.Time) (bool, error) {
	if s.keepLost {
		return false, nil
	}
	s.log("kept the lease until %s, held until %s", leaseUntil.Format(time.TimeOnly), heldUntil.Format(time.TimeOnly))
	return true, nil
}

func (s store) ReleaseRoots(_ context.Context, _ uuid.UUID, heldUntil time.Time) error {
	s.log("let go of the roots held until %s", heldUntil.Format(time.TimeOnly))
	return nil
}

func (s store) ReleaseRoutesClosed(context.Context, uuid.UUID, deliverer.Release, uuid.UUID) (time.Time, bool, error) {
	return s.routesClosedAt, !s.routesClosedAt.IsZero(), nil
}

// root is the root with the ID id among those the world holds, as it stands.
func (w *world) root(id uuid.UUID) *deliverer.Root {
	for _, h := range w.held {
		for i := range h.Roots {
			if h.Roots[i].ID == id {
				return &h.Roots[i]
			}
		}
	}
	for _, t := range w.teardowns {
		for i := range t.Roots {
			if t.Roots[i].ID == id {
				return &t.Roots[i]
			}
		}
	}
	return &deliverer.Root{}
}

func (s store) StartRoot(_ context.Context, rootID uuid.UUID) (bool, error) {
	r := s.root(rootID)
	if r.State != deliverer.RootWaiting {
		return false, nil
	}
	r.State, r.StartedAt = deliverer.RootRunning, now
	s.log("root %s running", r.Name)
	return true, nil
}

func (s store) WaitRoot(_ context.Context, rootID uuid.UUID, reason string) error {
	s.root(rootID).Reason = reason
	s.log("root %s waits: %s", s.root(rootID).Name, reason)
	return nil
}

func (s store) FailStart(_ context.Context, _ uuid.UUID, failed jobs.FailedStart) error {
	// The store keeps it only on a delivery that is still queued, so it is no event of the delivery's.
	s.failedStarts = append(s.failedStarts, failed)
	return nil
}

func (s store) FailRootStart(_ context.Context, rootID uuid.UUID, failed jobs.FailedStart) error {
	r := s.root(rootID)
	r.Reason, r.StartFailedAt, r.StartAttemptCount, r.StartRetryAt = failed.Reason, &failed.Since, failed.AttemptCount, &failed.RetryAt
	s.failedStarts = append(s.failedStarts, failed)
	s.log("root %s can't start: %s", r.Name, failed.Reason)
	return nil
}

func (s store) KeepRootPodWait(_ context.Context, rootID uuid.UUID, failed *jobs.FailedStart) error {
	r := s.root(rootID)
	if failed == nil {
		r.PodWait = nil
		s.log("root %s's pod no longer waits", r.Name)
		return nil
	}
	r.PodWait = &failed.StartProblem
	s.log("root %s's pod waits, stalled %t: %s (%s)", r.Name, failed.Stalled, failed.Reason, failed.Error)
	return nil
}

func (s store) ForgetRootStart(_ context.Context, rootID uuid.UUID) error {
	r := s.root(rootID)
	r.StartFailedAt, r.StartAttemptCount, r.StartRetryAt = nil, 0, nil
	s.log("root %s forgot its failed start", r.Name)
	return nil
}

func (s store) KeepBuckets(_ context.Context, deliveryID uuid.UUID, buckets deliverer.Buckets) error {
	s.keptBuckets[deliveryID] = buckets
	return nil
}

func (s store) KeepImages(_ context.Context, deliveryID uuid.UUID, images deliverer.Images) error {
	s.keptImages[deliveryID] = images
	return nil
}

// Keeper answers the world's keeper, as deliverer.Artifacts does.
func (s store) Keeper(_ context.Context, _ uuid.UUID, sha, job, artifact string) (runner.Keeper, error) {
	s.log("keeper of %s by %s at %s", artifact, job, sha[:4])
	return s.keeper, nil
}

func (s store) UnstartRoot(_ context.Context, rootID uuid.UUID) error {
	r := s.root(rootID)
	r.State = deliverer.RootWaiting
	s.log("root %s waiting again", r.Name)
	return nil
}

func (s store) EndRoot(_ context.Context, rootID uuid.UUID, state deliverer.RootState, reason string) error {
	r := s.root(rootID)
	r.State, r.Reason = state, reason
	s.log("root %s %s: %s", r.Name, state, reason)
	return nil
}

func (s store) KeepRootObjects(_ context.Context, rootID uuid.UUID, objects []deliverer.Object) error {
	kept := make([]string, 0, len(objects))
	for _, o := range objects {
		kept = append(kept, o.String()+" "+string(o.Action))
	}
	s.log("root %s keeps %q", s.root(rootID).Name, kept)
	return nil
}

func (s store) TakeRootApply(_ context.Context, rootID uuid.UUID, leaseUntil time.Time) (deliverer.RootApply, bool, error) {
	a, ok := s.rootApplies[rootID]
	if ok {
		s.log("applying root %s until %s", s.root(rootID).Name, leaseUntil.Format(time.TimeOnly))
	}
	return a, ok, nil
}

func (s store) RecordRoot(_ context.Context, rootID uuid.UUID, _ deliverer.RootApply, applied []deliverer.Object, state deliverer.RootState, reason string) error {
	r := s.root(rootID)
	r.State, r.Reason = state, reason
	s.log("recorded root %s %s, holding %q: %s", r.Name, state, inventory(applied), reason)
	return nil
}

func (s store) JoinRenders(context.Context, uuid.UUID) (string, error) {
	s.log("joined the roots' renders")
	return s.joinWhy, nil
}

func (s store) MoveToOwnCluster(context.Context, uuid.UUID) (string, error) {
	if s.moveRefusal != "" {
		return s.moveRefusal, nil
	}
	s.log("moved the environment to the installation's cluster")
	return "", nil
}

func (s store) MarkRendering(context.Context, uuid.UUID) (bool, error) {
	if s.superseded {
		return false, nil
	}
	s.log("rendering")
	return true, nil
}

func (s store) SayDoing(_ context.Context, _ uuid.UUID, doing string) error {
	s.doing = doing
	return nil
}

func (s store) MarkDeleting(context.Context, uuid.UUID) (bool, error) {
	s.log("deleting")
	return true, nil
}

func (s store) Working(context.Context) ([]deliverer.Working, error) { return s.working, nil }

func (s store) TakeTeardown(_ context.Context, deliveryID uuid.UUID, leaseUntil time.Time) (deliverer.Teardown, bool, error) {
	t, ok := s.teardowns[deliveryID]
	if ok {
		s.log("holding teardown #%d until %s", t.Number, leaseUntil.Format(time.TimeOnly))
	}
	return t, ok, nil
}

func (s store) LookAgain(_ context.Context, _ uuid.UUID, at time.Time) error {
	s.log("looking again at %s", at.Format(time.TimeOnly))
	return nil
}

func (s store) EndTeardown(_ context.Context, _ deliverer.Teardown, remaining []deliverer.Object, state code.DeliveryState, reason string) error {
	s.log("teardown %s %q, holding %q", state, reason, inventory(remaining))
	return nil
}

func (s store) Schedule(_ context.Context, every time.Duration) (int, []deliverer.Observation, error) {
	s.log("scheduled every %s", every)
	return 2, s.observations, s.scheduleErr
}

func (s store) Drifted(_ context.Context, o deliverer.Observation, differences string, releasesDrifted bool) (bool, error) {
	if releasesDrifted {
		differences += " (a release drifted)"
	}
	s.log("%s at %s drifted: %s", o.Environment.Namespace, o.Revision, differences)
	return !s.superseded, nil
}

func (s store) Releases(_ context.Context, environmentID uuid.UUID) ([]deliverer.Release, error) {
	return s.releases[environmentID], nil
}

func (s store) RecordRelease(_ context.Context, rootID uuid.UUID, _ deliverer.Environment, r deliverer.Release, held, left, pruned []deliverer.Object) error {
	root := s.root(rootID)
	s.pruned = append(s.pruned, pruned...)
	root.State, root.Reason = deliverer.RootSucceeded, ""
	s.log("recorded release %s at revision %d (%s, chart %s %s, notes %q) of %s and %s, holding %q, letting go of %q", r, r.Revision, r.Status,
		r.Chart, r.ChartVersion, r.Notes, r.ChartDigest, r.ValuesDigest, inventory(held), inventory(left))
	return nil
}

func (s store) ForgetRelease(_ context.Context, rootID uuid.UUID, _ deliverer.Environment, r deliverer.Release, left []deliverer.Object) error {
	root := s.root(rootID)
	root.State, root.Reason = deliverer.RootSucceeded, ""
	s.log("forgot release %s, letting go of %q", r, inventory(left))
	return nil
}

func (s store) Matched(_ context.Context, o deliverer.Observation) error {
	s.log("%s at %s matches", o.Environment.Namespace, o.Revision)
	return nil
}

func (s store) RangeObservations(context.Context) ([]deliverer.Observation, error) {
	return s.rangeObservations, nil
}

func (s store) TakeApply(_ context.Context, deliveryID uuid.UUID, leaseUntil time.Time) (deliverer.Apply, bool, error) {
	a, ok := s.applies[deliveryID]
	if ok {
		s.log("applying #%d until %s", a.Number, leaseUntil.Format(time.TimeOnly))
	}
	return a, ok, nil
}

func (s store) Record(_ context.Context, o deliverer.Outcome) error {
	s.recorded = append(s.recorded, o)
	s.log("recorded %s, %s: %s %q", o.State, o.Health, o.Report.Status, o.Report.Summary)
	return nil
}

func (s store) Finish(_ context.Context, _ uuid.UUID, state code.DeliveryState, reason string) (bool, error) {
	s.log("%s: %s", state, reason)
	return true, nil
}

func (s store) Deliveries(_ context.Context, ids []uuid.UUID) (map[uuid.UUID]deliverer.Standing, error) {
	out := map[uuid.UUID]deliverer.Standing{}
	for _, id := range ids {
		if st, ok := s.standing[id]; ok {
			out[id] = st
		}
	}
	return out, nil
}

func (s store) DropTokens(context.Context) (int64, error) {
	s.log("dropped dead tokens")
	return 1, nil
}

func (s store) DropRenders(_ context.Context, keep int) (int64, error) {
	s.log("dropped renders past %d", keep)
	return 1, nil
}

func (s store) Progressing(context.Context) ([]deliverer.Environment, error) {
	return s.progressing, nil
}

func (s store) Objects(_ context.Context, environmentID uuid.UUID) ([]deliverer.Object, error) {
	return s.objects[environmentID], nil
}

func (s store) SetHealth(_ context.Context, environmentID uuid.UUID, _ []deliverer.Object, health code.Health, report code.AnnotationInput) error {
	s.log("environment %s %s: %s %q", environmentID.String()[:4], health, report.Status, report.Summary)
	return nil
}

// pods is the world's deliverer.Pods.
type pods struct{ *world }

func (p pods) Prepare(_ context.Context, orgID uuid.UUID) error {
	p.log("prepared job namespace %s", orgID.String()[:4])
	return p.namespaceErr
}

func (p pods) StartRender(_ context.Context, r deliverer.Render) error {
	if p.startErr != nil {
		return p.startErr
	}
	p.started = append(p.started, r)
	p.log("started render pod")
	return nil
}

func (p pods) Renders(_ context.Context, orgID uuid.UUID) (map[uuid.UUID]runner.Pod, error) {
	return p.pods[orgID], nil
}

func (p pods) RenderLogs(context.Context, uuid.UUID, uuid.UUID, int64) (map[string][]byte, error) {
	return p.logs, nil
}

func (p pods) RemoveRender(_ context.Context, _, deliveryID uuid.UUID) error {
	p.log("removed render pod %s", deliveryID.String()[:4])
	return nil
}

func (p pods) Namespaces(context.Context) ([]uuid.UUID, error) {
	out := make([]uuid.UUID, 0, len(p.pods))
	for id := range p.pods {
		out = append(out, id)
	}
	slices.SortFunc(out, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	return out, nil
}

// target is the world's deliverer.Target.
// ownCluster is the installation's own cluster, which takes every repository, or, when onlyListed, the world's listed
// ones.
type ownCluster struct {
	*world
	onlyListed bool
}

func (c ownCluster) Lists(repoID uuid.UUID) bool {
	return !c.onlyListed || slices.Contains(c.listedRepositoryIDs, repoID)
}

func (c ownCluster) Target(deliverer.Environment) (deliverer.Target, error) {
	return target{c.world}, nil
}

type target struct{ *world }

func (t target) Capabilities(context.Context) (string, []string, error) {
	if t.capErr != nil {
		return "", nil, t.capErr
	}
	return "v1.34.1", []string{"v1", "v1/ConfigMap", "apps/v1"}, nil
}

func (t target) Prepare(_ context.Context, env deliverer.Environment) error {
	if t.prepareErr != nil {
		return t.prepareErr
	}
	t.log("prepared namespace %s", env.Namespace)
	return nil
}

func (t target) Apply(ctx context.Context, env deliverer.Environment, manifests []byte) ([]deliverer.Object, error) {
	if t.applyTakes > 0 {
		select {
		case <-ctx.Done():
			t.log("stopped applying %q to %s", manifests, env.Namespace)
			return nil, fmt.Errorf("applying to %s: %w", env.Namespace, ctx.Err())
		case <-time.After(t.applyTakes):
		}
	}
	t.log("applied %q to %s", manifests, env.Namespace)
	return t.applied, t.applyErr
}

func (t target) Drift(_ context.Context, env deliverer.Environment, manifests []byte) ([]string, error) {
	t.log("compared %s with %q", env.Namespace, manifests)
	if env.Namespace == "unreachable" {
		return nil, errors.New("no route to host")
	}
	return t.differences[env.Namespace], nil
}

func (t target) Prune(_ context.Context, _ deliverer.Environment, previous, current []deliverer.Object) ([]deliverer.Object, error) {
	t.log("pruned %d against %d", len(previous), len(current))
	held := map[string]bool{}
	for _, o := range current {
		held[o.Kind+"/"+o.Name] = true
	}
	var pruned []deliverer.Object
	for _, o := range previous {
		if !held[o.Kind+"/"+o.Name] {
			pruned = append(pruned, deliverer.Object{Group: o.Group, Version: o.Version, Kind: o.Kind, Namespace: o.Namespace, Name: o.Name})
		}
	}
	return pruned, t.pruneErr
}

func (t target) Health(_ context.Context, objects []deliverer.Object) ([]deliverer.Object, code.Health, error) {
	if t.healthErr != nil {
		return nil, "", t.healthErr
	}
	out := slices.Clone(objects)
	for i := range out {
		out[i].Health = code.Healthy
		if h, ok := t.healths[out[i].Name]; ok {
			out[i].Health, out[i].Message = h, "waits for its pods"
		}
	}
	return out, t.health, nil
}

func (t target) Teardown(_ context.Context, env deliverer.Environment, objects []deliverer.Object) ([]deliverer.Object, []deliverer.Object, error) {
	t.log("deleted %d from %s", len(objects), env.Namespace)
	var gone []deliverer.Object
	for _, o := range objects {
		if slices.ContainsFunc(t.gone, func(g deliverer.Object) bool { return g.String() == o.String() }) {
			gone = append(gone, o)
		}
	}
	return gone, t.remaining, t.teardownErr
}

func (t target) Release(_ context.Context, env deliverer.Environment) (bool, error) {
	t.log("released namespace %s: %t", env.Namespace, t.released)
	return t.released, t.releaseErr
}

func (t target) ReleaseDrift(_ context.Context, r deliverer.Release) ([]string, error) {
	t.log("compared release %s", r)
	return t.releaseDifferences[r.Name], nil
}

func (t target) Disown(_ context.Context, env deliverer.Environment, objects []deliverer.Object) error {
	t.log("disowned %q in %s", inventory(objects), env.Namespace)
	return nil
}

func (t target) API() (*url.URL, http.RoundTripper) {
	return &url.URL{Scheme: "https", Host: "cluster.example"}, http.DefaultTransport
}

// chartSources is the world's deliverer.Charts.
type chartSources struct{ *world }

func (c chartSources) Newest(ctx context.Context, source deliverer.ChartSource) (string, error) {
	c.log("read the versions of %s in range %s", source.Chart, source.Version)
	if c.hangingCharts[source.Chart] {
		<-ctx.Done()
	}
	if err := ctx.Err(); err != nil {
		return "", fmt.Errorf("reading the versions of %s: %w", source.Chart, err)
	}
	return c.newestCharts[source.Chart], c.chartsErr
}

// clusters is the world's deliverer.Clusters: each kubeconfig opens the world's target.
type clusters struct{ *world }

func (c clusters) Open(_ context.Context, kubeconfig []byte) (deliverer.Target, error) {
	if c.openErr != nil {
		return nil, c.openErr
	}
	c.log("opened %q", kubeconfig)
	return target(c), nil
}

// vault is the world's deliverer.Secrets.
type vault struct{ *world }

func (v vault) Receive(_ context.Context, _ uuid.UUID, ids []uuid.UUID) (map[uuid.UUID]secrets.Received, error) {
	if v.secretErr != nil {
		return nil, v.secretErr
	}
	out := map[uuid.UUID]secrets.Received{}
	for _, id := range ids {
		out[id] = secrets.Received{Label: secrets.Label{ID: id, Name: "preview-kubeconfig", Repo: "api"}, Value: v.kubeconfigs[id]}
	}
	return out, nil
}

// archive is the world's deliverer.Archive.
type archive struct{ *world }

func (a archive) Put(_ context.Context, _, deliveryID uuid.UUID, container string, log []byte) error {
	a.log("kept %s's %s log, %d bytes", deliveryID.String()[:4], container, len(log))
	return nil
}

var settings = deliverer.Settings{RunsPods: true, Lease: 2 * time.Minute, Timeout: 10 * time.Minute,
	RESTURL: "http://rest", GitURL: "http://git/", LogLimit: 1 << 20, VanishGrace: time.Minute, HealthEvery: 15 * time.Second,
	KeepRenders: 10, DriftInterval: 10 * time.Minute, TeardownTimeout: 10 * time.Minute, TerraformTimeout: time.Hour, ImageTimeout: 30 * time.Minute}

// service is a Service over w, at now, whose operator listed every repository for its own cluster, or, when
// noCluster, only w's listed ones, and which delivers into others.
func service(w *world, s deliverer.Settings, noCluster bool) *deliverer.Service {
	svc := deliverer.NewService(deliverer.Ports{Store: store{w}, Pods: pods{w}, Own: ownCluster{world: w, onlyListed: noCluster},
		Clusters: clusters{w}, Secrets: vault{w}, Archive: archive{w}, Charts: chartSources{w}, Artifacts: store{w}}, s)
	svc.SetClock(func() time.Time { return now })
	return svc
}

// delivery is a queued delivery of acme/site's preview to namespace website-x.
func delivery() deliverer.Delivery {
	return deliverer.Delivery{ID: uuid.New(), OrgID: uuid.New(), RepoID: uuid.New(), EnvironmentID: uuid.New(), TargetID: uuid.New(), Number: 7,
		Kind: code.DeliverCommit, Target: "preview", Branch: "feature/x", SHA: strings.Repeat("a", 40), OrgSlug: "acme", RepoSlug: "site",
		Namespace: "website-x"}
}

// hold puts d among the deliveries that render, its roots planned as roots, each waiting unless it says otherwise.
func hold(w *world, d deliverer.Delivery, roots ...deliverer.Root) {
	for i := range roots {
		if roots[i].State == "" {
			roots[i].State = deliverer.RootWaiting
		}
	}
	w.working = append(w.working, deliverer.Working{ID: d.ID, OrgID: d.OrgID, RepoID: d.RepoID, Number: d.Number, Kind: d.Kind,
		State: code.DeliveryRendering, StartedAt: now, Terraform: d.Terraform != nil, Images: d.Images != nil, Buckets: d.Buckets != nil,
		Namespace: d.Namespace, RootsPlanned: true})
	w.held[d.ID] = &deliverer.Held{Delivery: d, Roots: roots}
}

// everyRoot is the one root of a delivery to a target that lists none.
func everyRoot() deliverer.Root { return deliverer.Root{ID: uuid.New(), Name: deliverer.EveryRoot} }

// TestDispatch marks a claimed delivery rendering, for Follow to run its roots, ends it, saying why it can't
// render, or leaves one that waits for its commit's jobs as its claim put it back.
func TestDispatch(t *testing.T) {
	tests := []struct {
		name     string
		settings func(*deliverer.Settings)
		problem  string
		awaits   string
		want     []string
	}{
		{name: "a commit whose jobs haven't ended", awaits: "waits for job ci/build", want: []string{"claimed #7 until 09:02:00"}},
		{name: "a commit its claim couldn't plan", problem: "root network: it is a Terraform root, and branch Default's workspace would be default",
			want: []string{"claimed #7 until 09:02:00", "failed: root network: it is a Terraform root, and branch Default's workspace would be default"}},
		{name: "a queued delivery", want: []string{"claimed #7 until 09:02:00", "prepared job namespace", "rendering"}},
		{name: "no pods", settings: func(s *deliverer.Settings) { s.RunsPods = false },
			want: []string{"claimed #7 until 09:02:00", "failed: this installation runs no pods, and a delivery renders in one"}},
		{name: "no Git", settings: func(s *deliverer.Settings) { s.GitURL = "" },
			want: []string{"claimed #7 until 09:02:00", "failed: this installation serves no Git over HTTPS to check the commit out from"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w, s := newWorld(), settings
			if tt.settings != nil {
				tt.settings(&s)
			}
			d := delivery()
			d.Problem, d.Awaits = tt.problem, tt.awaits
			w.queued = []deliverer.Delivery{d}
			started, err := service(w, s, false).Dispatch(context.Background())
			if err != nil || !started {
				t.Fatalf("Dispatch() = %t, %v", started, err)
			}
			if got := trimmed(w.events); !slices.Equal(got, tt.want) {
				t.Errorf("events = %q, want %q", got, tt.want)
			}
		})
	}
}

// TestDispatchFailedStart keeps a start that failed on the way on its delivery, which stays queued: what members read
// names the step and never the error, which operators read; it is tried again later each time, and is stalled once it
// has failed for ten minutes.
func TestDispatchFailedStart(t *testing.T) {
	forbidden := errors.New(`namespaces "cobranch-jobs-0001" is forbidden: admission webhook "pss.internal.example" denied the request`)
	ago := func(d time.Duration) *time.Time { at := now.Add(-d); return &at }
	tests := []struct {
		name         string
		since        *time.Time
		attemptCount int
		moveErr      bool
		want         jobs.StartProblem
	}{
		{name: "a first failure", want: jobs.StartProblem{Reason: jobs.CouldNotPrepareNamespace, Since: now, AttemptCount: 1, RetryAt: now.Add(15 * time.Second)}},
		{name: "a fourth failure waits two minutes", since: ago(105 * time.Second), attemptCount: 3,
			want: jobs.StartProblem{Reason: jobs.CouldNotPrepareNamespace, Since: now.Add(-105 * time.Second), AttemptCount: 4, RetryAt: now.Add(2 * time.Minute)}},
		{name: "ten minutes of failures stall it", since: ago(10 * time.Minute), attemptCount: 6,
			want: jobs.StartProblem{Reason: jobs.CouldNotPrepareNamespace, Since: now.Add(-10 * time.Minute), AttemptCount: 7, RetryAt: now.Add(16 * time.Minute),
				Stalled: true}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := newWorld()
			w.namespaceErr = forbidden
			d := delivery()
			d.StartFailedAt, d.StartAttemptCount = tt.since, tt.attemptCount
			w.queued = []deliverer.Delivery{d}
			started, err := service(w, settings, false).Dispatch(context.Background())
			if !started || err == nil {
				t.Fatalf("Dispatch() = %t, %v, want the failure", started, err)
			}
			if len(w.failedStarts) != 1 || w.failedStarts[0].StartProblem != tt.want {
				t.Fatalf("kept failed starts %+v, want %+v", w.failedStarts, tt.want)
			}
			if kept := w.failedStarts[0]; kept.Error != err.Error() || !strings.Contains(kept.Error, forbidden.Error()) ||
				strings.Contains(kept.Reason, "forbidden") {
				t.Errorf("members read %q and operators %q, of %v", kept.Reason, kept.Error, err)
			}
		})
	}
}

// TestDispatchNoneWaits reports that no delivery waited.
func TestDispatchNoneWaits(t *testing.T) {
	w := newWorld()
	if started, err := service(w, settings, false).Dispatch(context.Background()); started || err != nil || len(w.events) > 0 {
		t.Errorf("Dispatch() = %t, %v, with %q, want nothing", started, err, w.events)
	}
}

// object is a ConfigMap of name, as an inventory holds it.
func object(name string) deliverer.Object {
	return deliverer.Object{Version: "v1", Kind: "ConfigMap", Namespace: "website-x", Name: name, UID: "uid-" + name, Health: code.Unknown}
}

// TestFollowApplies applies an uploaded render, or an apply a controller left, prunes and records it, and records
// how far an apply that fails got.
func TestFollowApplies(t *testing.T) {
	rendered := func(w *deliverer.Working) { w.Rendered = true }
	tests := []followCase{
		{name: "an uploaded render", working: rendered, taken: true, want: applied(`recorded succeeded, healthy: successful "Healthy"`),
			inventory: []string{"ConfigMap/site:healthy", "ConfigMap/settings:healthy"}},
		{name: "a render of objects that roots applied keeps which did", working: rendered, taken: true,
			world: func(w *world) {
				for id, a := range w.applies {
					a.Inventory[0].Root = "app"
					w.applies[id] = a
				}
			},
			want:      applied(`recorded succeeded, healthy: successful "Healthy"`),
			inventory: []string{"ConfigMap/site:healthy@app", "ConfigMap/settings:healthy"}},
		{name: "an apply a controller left", working: func(w *deliverer.Working) { w.State = code.DeliveryApplying }, taken: true,
			want: applied(`recorded succeeded, healthy: successful "Healthy"`), inventory: []string{"ConfigMap/site:healthy", "ConfigMap/settings:healthy"}},
		{name: "a render that progresses", working: rendered, taken: true,
			world: func(w *world) {
				w.health, w.healths = code.Progressing, map[string]code.Health{"settings": code.Progressing}
			},
			want:      applied(`recorded succeeded, progressing: in_progress "Progressing"`),
			inventory: []string{"ConfigMap/site:healthy", "ConfigMap/settings:progressing"}},
		{name: "a degraded render", working: rendered, taken: true,
			world:     func(w *world) { w.health, w.healths = code.Degraded, map[string]code.Health{"settings": code.Degraded} },
			want:      applied(`recorded succeeded, degraded: failed "Degraded: ConfigMap/settings: waits for its pods"`),
			inventory: []string{"ConfigMap/site:healthy", "ConfigMap/settings:degraded"}},
		{name: "health that can't be read", working: rendered, taken: true, world: func(w *world) { w.healthErr = errors.New("forbidden") },
			want: applied(`recorded succeeded, unknown: in_progress "Unknown"`), inventory: []string{"ConfigMap/site:unknown", "ConfigMap/settings:unknown"}},
		{name: "a render the cluster refuses", working: rendered, taken: true,
			world: func(w *world) {
				w.applied, w.applyErr = nil, fmt.Errorf("%w: ConfigMap/site: rendered twice", deliverer.ErrRefused)
			},
			want: applying("prepared namespace website-x", `applied "kind: ConfigMap" to website-x`,
				`recorded failed, healthy: failed "The cluster refused the render: ConfigMap/site: rendered twice"`),
			inventory: []string{"ConfigMap/site:unknown", "ConfigMap/old:unknown"}},
		{name: "an apply that fails partway", working: rendered, taken: true,
			world: func(w *world) { w.applied, w.applyErr = w.applied[:1], errors.New("the API server went away") },
			want: applying("prepared namespace website-x", `applied "kind: ConfigMap" to website-x`,
				`recorded failed, healthy: failed "Applying failed: the API server went away"`),
			inventory: []string{"ConfigMap/site:unknown", "ConfigMap/old:unknown"}},
		{name: "a prune that fails", working: rendered, taken: true, world: func(w *world) { w.pruneErr = errors.New("deleting ConfigMap/old: forbidden") },
			want:      applied(`recorded failed, healthy: failed "Applied, but deleting what the render no longer holds failed: deleting ConfigMap/old: forbidden"`),
			inventory: []string{"ConfigMap/site:unknown", "ConfigMap/settings:unknown", "ConfigMap/old:unknown"}},
		{name: "a namespace the cluster refuses", working: rendered, taken: true,
			world: func(w *world) {
				w.prepareErr = fmt.Errorf("%w: namespace website-x exists, and isn't this environment's", deliverer.ErrRefused)
			},
			want:      applying(`recorded failed, healthy: failed "Preparing namespace website-x failed: namespace website-x exists, and isn't this environment's"`),
			inventory: []string{"ConfigMap/site:unknown", "ConfigMap/old:unknown"}},
		{name: "no cluster any more", noCluster: true, working: rendered, taken: true,
			want:      applying(`recorded failed, healthy: failed "This installation requires a clusterSecretID on every target"`),
			inventory: []string{"ConfigMap/site:unknown", "ConfigMap/old:unknown"}},
		{name: "a listed repository, where no other delivers into the installation's cluster", noCluster: true, listed: true, working: rendered, taken: true,
			want: applied(`recorded succeeded, healthy: successful "Healthy"`), inventory: []string{"ConfigMap/site:healthy", "ConfigMap/settings:healthy"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, tt.run)
	}
}

// TestFollowObservesDry compares a dry delivery's render with its cluster and applies nothing: it succeeds saying
// what would change, with the Terraform roots whose plans hold changes, and fails when the cluster can't be compared.
func TestFollowObservesDry(t *testing.T) {
	rendered := func(w *deliverer.Working) { w.Rendered = true }
	tests := []followCase{
		{name: "a dry delivery that finds nothing to change", working: rendered, taken: true, world: dry(nil, nil),
			want:      applying(`compared website-x with "kind: ConfigMap"`, `recorded succeeded, healthy: successful "Dry run: nothing would change"`),
			inventory: []string{"ConfigMap/site:unknown", "ConfigMap/old:unknown"}},
		{name: "a dry delivery that finds differences", working: rendered, taken: true,
			world: dry([]string{"network"}, []string{"ConfigMap/site differs", "ConfigMap/settings is missing"}),
			want: applying(`compared website-x with "kind: ConfigMap"`,
				`recorded succeeded, healthy: successful "Dry run: Terraform root network would change; ConfigMap/site differs; ConfigMap/settings is missing"`),
			inventory: []string{"ConfigMap/site:unknown", "ConfigMap/old:unknown"}},
		{name: "a dry delivery whose cluster can't be compared", working: rendered, taken: true,
			world: func(w *world) {
				dry(nil, nil)(w)
				for id, a := range w.applies {
					a.Namespace = "unreachable"
					w.applies[id] = a
				}
			},
			want: applying(`compared unreachable with "kind: ConfigMap"`,
				`recorded failed, healthy: failed "Comparing the render with the cluster failed: no route to host"`),
			inventory: []string{"ConfigMap/site:unknown", "ConfigMap/old:unknown"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, tt.run)
	}
}

// dry makes the world's applies dry: their Terraform roots named planned hold changes, and the cluster differs from
// their render by differences.
func dry(planned, differences []string) func(*world) {
	return func(w *world) {
		for id, a := range w.applies {
			a.DryRun, a.PlannedTerraformRoots = true, planned
			w.applies[id] = a
		}
		w.differences = map[string][]string{"website-x": differences}
	}
}

// applying is what following a delivery whose apply it takes does: steps, then keeping its render pod's logs and
// removing the pod.
func applying(steps ...string) []string {
	return slices.Concat([]string{"applying #7 until 09:02:00"}, steps, []string{"kept checkout log", "kept render log", "removed render pod"})
}

// applied is what following a delivery whose render applies whole does, recording record.
func applied(record string) []string {
	return applying("prepared namespace website-x", `applied "kind: ConfigMap" to website-x`, "pruned 2 against 2", record)
}

// TestFollowEndsRenders fails a delivery whose render pod failed, vanished, timed out or ended without uploading,
// keeping its logs and removing its pod, and leaves one whose pod runs.
func TestFollowEndsRenders(t *testing.T) {
	failed := runner.Pod{Outcome: runner.Failed, Reason: "container render exited with 1"}
	ended := func(reason string) []string {
		return []string{"kept checkout log", "kept render log", "failed: " + reason, "removed render pod"}
	}
	tests := []followCase{
		{name: "a pod that ended without uploading", pod: &runner.Pod{Outcome: runner.Succeeded},
			want: ended("its pod ended without uploading a render")},
		{name: "a pod that failed", pod: &failed, world: func(w *world) {
			w.logs["render"] = []byte("Rendering chart.\ncobranch render: root web: chart.yaml not found\n")
		}, want: ended("rendering failed: root web: chart.yaml not found")},
		{name: "a pod that failed without a log", pod: &failed, world: func(w *world) { w.logs = map[string][]byte{} },
			want: []string{"failed: rendering failed: container render exited with 1", "removed render pod"}},
		{name: "a pod that runs", pod: &runner.Pod{Outcome: runner.Pending}},
		{name: "a pod that ran past its timeout", pod: &runner.Pod{Outcome: runner.Pending},
			working: func(w *deliverer.Working) { w.StartedAt = now.Add(-16 * time.Minute) },
			want:    ended("its pod timed out after 10m0s without running")},
		{name: "a pod not seen yet"},
		{name: "a pod that vanished", working: func(w *deliverer.Working) { w.StartedAt = now.Add(-2 * time.Minute) },
			want: ended("its pod vanished")},
	}
	for _, tt := range tests {
		t.Run(tt.name, tt.run)
	}
}

// followCase is a delivery that works, as Follow finds it: its render pod, whether its apply is to be taken, and
// the world it is followed in; and what following it does, and the inventory it records.
type followCase struct {
	name      string
	working   func(*deliverer.Working)
	pod       *runner.Pod
	noCluster bool
	// listed is whether the operator listed the delivery's repository.
	listed    bool
	taken     bool
	world     func(*world)
	want      []string
	inventory []string
}

// run follows the case's delivery once and checks what it did.
func (tt followCase) run(t *testing.T) {
	w, d := newWorld(), delivery()
	w.applied = []deliverer.Object{object("site"), object("settings")}
	work := deliverer.Working{ID: d.ID, OrgID: d.OrgID, RepoID: d.RepoID, Number: 7, Kind: code.DeliverCommit, State: code.DeliveryRendering,
		StartedAt: now.Add(-30 * time.Second), Namespace: "website-x"}
	if tt.working != nil {
		tt.working(&work)
	}
	w.working = []deliverer.Working{work}
	if tt.taken {
		w.applies[d.ID] = deliverer.Apply{ID: d.ID, OrgID: d.OrgID, RepoID: d.RepoID, EnvironmentID: d.EnvironmentID, Number: 7,
			Kind: code.DeliverCommit, Target: "preview", SHA: d.SHA, Namespace: "website-x", Health: code.Healthy,
			Manifests: []byte("kind: ConfigMap"), Rendered: true, Inventory: []deliverer.Object{object("site"), object("old")}}
	}
	w.pods[d.OrgID] = map[uuid.UUID]runner.Pod{}
	if tt.pod != nil {
		w.pods[d.OrgID][d.ID] = *tt.pod
	}
	if tt.world != nil {
		tt.world(w)
	}
	if tt.listed {
		w.listedRepositoryIDs = []uuid.UUID{d.RepoID}
	}
	if err := service(w, settings, tt.noCluster).Follow(context.Background()); err != nil {
		t.Fatalf("Follow() = %v", err)
	}
	if got := trimmed(w.events); !slices.Equal(got, tt.want) {
		t.Errorf("events = %q, want %q", got, tt.want)
	}
	if tt.inventory == nil {
		return
	}
	if got := inventory(w.recorded[0].Inventory); !slices.Equal(got, tt.inventory) {
		t.Errorf("inventory = %q, want %q", got, tt.inventory)
	}
}

// TestFollowReadsHealth reads a Progressing environment's health again every HealthEvery, and not between.
func TestFollowReadsHealth(t *testing.T) {
	w, env := newWorld(), deliverer.Environment{ID: uuid.New(), OrgID: uuid.New(), RepoID: uuid.New(), Namespace: "website-x"}
	w.progressing, w.objects[env.ID] = []deliverer.Environment{env}, []deliverer.Object{object("site")}
	clock := now
	svc := service(w, settings, false)
	svc.SetClock(func() time.Time { return clock })
	ctx := context.Background()
	for _, after := range []time.Duration{0, 10 * time.Second, 6 * time.Second} {
		clock = clock.Add(after)
		if err := svc.Follow(ctx); err != nil {
			t.Fatal(err)
		}
	}
	read := "environment " + env.ID.String()[:4] + ` healthy: successful "Healthy"`
	if want := []string{read, read}; !slices.Equal(w.events, want) {
		t.Errorf("events = %q, want %q", w.events, want)
	}
	if err := service(w, settings, true).Follow(ctx); err != nil || len(w.events) != 2 {
		t.Errorf("Follow() without a cluster = %v, with %q, want nothing read", err, w.events)
	}
}

// TestSweep removes the render pods of deliveries that ended, keeping their logs, and of those that are gone, and
// leaves those of deliveries that are queued or render, and of a teardown that destroys Terraform roots.
func TestSweep(t *testing.T) {
	w, org := newWorld(), uuid.New()
	queued, rendering, ended, gone, deleting := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	w.pods[org] = map[uuid.UUID]runner.Pod{queued: {}, rendering: {}, ended: {Outcome: runner.Succeeded}, gone: {Outcome: runner.Failed},
		deleting: {Outcome: runner.Succeeded}}
	w.standing = map[uuid.UUID]deliverer.Standing{queued: {State: code.DeliveryQueued}, rendering: {State: code.DeliveryRendering},
		ended: {State: code.DeliveryCancelled}, deleting: {State: code.DeliveryDeleting}}
	if err := service(w, settings, false).Sweep(context.Background()); err != nil {
		t.Fatal(err)
	}
	var want []string
	for _, id := range sorted(queued, rendering, ended, gone, deleting) {
		switch id {
		case ended:
			want = append(want, "kept "+id.String()[:4]+"'s checkout log, 13 bytes", "kept "+id.String()[:4]+"'s render log, 17 bytes",
				"removed render pod "+id.String()[:4])
		case gone:
			want = append(want, "removed render pod "+id.String()[:4])
		}
	}
	if want = append([]string{"dropped dead tokens", "dropped renders past 10"}, want...); !slices.Equal(w.events, want) {
		t.Errorf("events = %q, want %q", w.events, want)
	}
}

// TestNoPods sweeps nothing and renders nothing: deliveries fail, saying why.
func TestNoPods(t *testing.T) {
	w := newWorld()
	svc := deliverer.NewService(deliverer.Ports{Store: store{w}, Pods: deliverer.NoPods{}, Archive: archive{w}}, deliverer.Settings{})
	ctx := context.Background()
	if err := svc.Sweep(ctx); err != nil {
		t.Errorf("Sweep() = %v", err)
	}
	if err := svc.Follow(ctx); err != nil {
		t.Errorf("Follow() = %v", err)
	}
	if want := []string{"dropped dead tokens", "dropped renders past 0"}; !slices.Equal(w.events, want) {
		t.Errorf("events = %q, want %q", w.events, want)
	}
}

// trimmed is events without the IDs some end with, which differ from run to run.
func trimmed(events []string) []string {
	out := make([]string, 0, len(events))
	for _, e := range events {
		switch {
		case strings.HasPrefix(e, "prepared job namespace "), strings.HasPrefix(e, "removed render pod "):
			e = e[:strings.LastIndex(e, " ")]
		case strings.HasPrefix(e, "kept "):
			e = "kept " + strings.SplitN(strings.TrimPrefix(e, "kept "), "'s ", 2)[1]
			e = e[:strings.Index(e, ",")]
		}
		out = append(out, e)
	}
	return out
}

// inventory is objects as kind/name:health.
func inventory(objects []deliverer.Object) []string {
	out := make([]string, 0, len(objects))
	for _, o := range objects {
		held := o.String() + ":" + string(o.Health)
		if o.Root != "" {
			held += "@" + o.Root
		}
		out = append(out, held)
	}
	return out
}

// sorted is ids in the order Sweep takes them.
func sorted(ids ...uuid.UUID) []uuid.UUID {
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(a.String(), b.String()) })
	return ids
}
