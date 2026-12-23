package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/repos"
)

// storedReleaseReport is what a Helm root's pod reported of its release, as delivery_roots.report holds it.
type storedReleaseReport struct {
	Revision     int                   `json:"revision"`
	Status       string                `json:"status"`
	Chart        string                `json:"chart,omitempty"`
	ChartVersion string                `json:"chartVersion,omitempty"`
	Notes        string                `json:"notes,omitempty"`
	ChartDigest  string                `json:"chartDigest"`
	ValuesDigest string                `json:"valuesDigest"`
	Changes      []string              `json:"changes,omitempty"`
	Objects      []storedReleaseObject `json:"objects,omitempty"`
}

// storedReleaseObject is one object a release's report names.
type storedReleaseObject struct {
	Group     string `json:"group"`
	Version   string `json:"version"`
	Kind      string `json:"kind"`
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	Action    string `json:"action,omitempty"`
}

// storedReport is r as delivery_roots.report holds it.
func storedReport(r code.ReleaseReport) storedReleaseReport {
	out := storedReleaseReport{Revision: r.Revision, Status: r.Status, Chart: r.Chart, ChartVersion: r.ChartVersion, Notes: r.Notes,
		ChartDigest: r.ChartDigest, ValuesDigest: r.ValuesDigest, Changes: r.Changes}
	for _, o := range r.Objects {
		out.Objects = append(out.Objects, storedReleaseObject{Group: o.Group, Version: o.Version, Kind: o.Kind, Namespace: o.Namespace, Name: o.Name,
			Action: string(o.Action)})
	}
	return out
}

// reportOf reads a Helm root's report, as delivery_roots.report holds it: nil before its pod reported.
func reportOf(encoded []byte) (*deliverer.ReleaseReport, error) {
	if encoded == nil {
		return nil, nil
	}
	var stored storedReleaseReport
	if err := json.Unmarshal(encoded, &stored); err != nil {
		return nil, fmt.Errorf("reading a release's report: %w", err)
	}
	r := &deliverer.ReleaseReport{Revision: stored.Revision, Status: stored.Status, Chart: stored.Chart, ChartVersion: stored.ChartVersion,
		Notes: stored.Notes, ChartDigest: stored.ChartDigest, ValuesDigest: stored.ValuesDigest, Changes: stored.Changes}
	for _, o := range stored.Objects {
		r.Objects = append(r.Objects, deliverer.Object{Group: o.Group, Version: o.Version, Kind: o.Kind, Namespace: o.Namespace, Name: o.Name,
			Action: code.ObjectAction(o.Action)})
	}
	return r, nil
}

// ReportRelease keeps what a Helm root's pod reported of its release, over what it reported before
// (code.ReleaseStore): code.ErrNotRunningRelease when the delivery has ended or runs no Helm root of that name now.
func (s *CodeStore) ReportRelease(ctx context.Context, deliveryID uuid.UUID, report code.ReleaseReport) error {
	encoded, err := json.Marshal(storedReport(report))
	if err != nil {
		return fmt.Errorf("encoding the report of root %s: %w", report.Root, err)
	}
	n, err := s.db.Of(Deliveries, deliveryID).ReportDeliveryRelease(ctx, encoded, deliveryID, report.Root)
	switch {
	case err != nil:
		return fmt.Errorf("keeping the report of delivery %s's root %s: %w", deliveryID, report.Root, err)
	case n == 0:
		return code.ErrNotRunningRelease
	}
	return nil
}

// releaseChanges lists what a dry delivery's Helm roots' pods reported their releases would change, each naming its
// release.
func releaseChanges(ctx context.Context, q *queries.Queries, deliveryID uuid.UUID) ([]string, error) {
	rows, err := q.DeliveryReleaseReports(ctx, deliveryID)
	if err != nil {
		return nil, fmt.Errorf("listing what delivery %s's releases would change: %w", deliveryID, err)
	}
	var changes []string
	for _, r := range rows {
		report, err := reportOf(r.Report)
		if err != nil {
			return nil, fmt.Errorf("reading delivery %s's root %s: %w", deliveryID, r.Name, err)
		}
		for _, c := range report.Changes {
			changes = append(changes, "release "+derefString(r.ReleaseName)+": "+c)
		}
	}
	return changes, nil
}

// deliveryRelease is a Helm root's release as the Console and the APIs show it: its name and namespace, whether the
// delivery uninstalls it, and what its pod reported, but the objects, as report holds it; nil for another root.
func deliveryRelease(name, namespace *string, dropped bool, report []byte) (*code.DeliveryRelease, error) {
	if name == nil || namespace == nil {
		return nil, nil
	}
	r := &code.DeliveryRelease{Name: *name, Namespace: *namespace, Uninstalled: dropped}
	if report == nil {
		return r, nil
	}
	var stored storedReleaseReport
	if err := json.Unmarshal(report, &stored); err != nil {
		return nil, fmt.Errorf("reading release %s's report: %w", *name, err)
	}
	r.Revision, r.Status, r.Chart, r.ChartVersion, r.Notes, r.Changes = stored.Revision, stored.Status, stored.Chart, stored.ChartVersion,
		stored.Notes, stored.Changes
	return r, nil
}

// EnvironmentReleases lists the Helm releases a live environment holds, by namespace and name, or repos.ErrNotFound
// (code.EnvironmentStore).
func (s *CodeStore) EnvironmentReleases(ctx context.Context, repoID, environmentID uuid.UUID) ([]code.EnvironmentRelease, error) {
	if _, err := s.db.Of(Repositories, repoID).EnvironmentByID(ctx, repoID, environmentID); errors.Is(err, pgx.ErrNoRows) {
		return nil, repos.ErrNotFound
	} else if err != nil {
		return nil, fmt.Errorf("finding environment %s: %w", environmentID, err)
	}
	rows, err := s.db.Of(Repositories, repoID).ReleasesOf(ctx, environmentID)
	if err != nil {
		return nil, fmt.Errorf("listing environment %s's releases: %w", environmentID, err)
	}
	out := make([]code.EnvironmentRelease, 0, len(rows))
	for _, r := range rows {
		release := code.EnvironmentRelease{Name: r.Name, Namespace: r.Namespace, Root: r.Root, Revision: int(r.Revision), Status: r.Status,
			Chart: r.Chart, ChartVersion: r.ChartVersion, Notes: r.Notes}
		if r.DeliveryNumber != nil {
			release.DeliveryNumber = *r.DeliveryNumber
		}
		out = append(out, release)
	}
	return out, nil
}

// releasesOf lists the Helm releases an environment holds.
func releasesOf(ctx context.Context, q *queries.Queries, environmentID uuid.UUID) ([]deliverer.Release, error) {
	rows, err := q.EnvironmentReleases(ctx, environmentID)
	if err != nil {
		return nil, fmt.Errorf("listing environment %s's releases: %w", environmentID, err)
	}
	out := make([]deliverer.Release, 0, len(rows))
	for _, r := range rows {
		out = append(out, heldRelease(r))
	}
	return out, nil
}

// heldRelease is a Helm release an environment holds, as its row keeps it.
func heldRelease(r queries.EnvironmentRelease) deliverer.Release {
	return deliverer.Release{Root: r.Root, Name: r.Name, Namespace: r.Namespace, Revision: int(r.Revision), Status: r.Status,
		Chart: r.Chart, ChartVersion: r.ChartVersion, Notes: r.Notes, ChartDigest: r.ChartDigest, ValuesDigest: r.ValuesDigest,
		Timeout: time.Duration(r.TimeoutSeconds) * time.Second,
		Source:  deliverer.ChartSource{Chart: r.SourceChart, Repository: r.SourceRepository, Version: r.SourceVersion}}
}

// RangeObservations lists the environments in sync, with no delivery working or waiting, neither paused nor being
// deleted, that hold a Helm release of a registry's chart whose root names a range of versions, each with those
// releases alone and without its render (deliverer.Store).
func (s *DeliveryStore) RangeObservations(ctx context.Context) ([]deliverer.Observation, error) {
	rows, err := s.db.Everywhere(controllerQueues).RegistryChartReleases(ctx)
	if err != nil {
		return nil, fmt.Errorf("listing the releases of registries' charts: %w", err)
	}
	var observations []deliverer.Observation
	for _, row := range rows {
		r := row.EnvironmentRelease
		if !code.IsVersionRange(r.SourceVersion) {
			continue
		}
		if n := len(observations); n == 0 || observations[n-1].Environment.ID != r.EnvironmentID {
			observations = append(observations, deliverer.Observation{Environment: deliverer.Environment{ID: r.EnvironmentID, OrgID: r.OrgID,
				RepoID: row.RepoID, TargetID: row.TargetID, Namespace: row.EnvironmentNamespace}, Revision: derefString(row.Revision), DryRun: row.DryRun})
		}
		o := &observations[len(observations)-1]
		o.Releases = append(o.Releases, heldRelease(r))
	}
	return observations, nil
}

// Releases lists the Helm releases an environment holds (deliverer.Store).
func (s *DeliveryStore) Releases(ctx context.Context, environmentID uuid.UUID) ([]deliverer.Release, error) {
	return releasesOf(ctx, s.db.Everywhere(controllerQueues).Queries, environmentID)
}

// RecordRelease ends a Helm root's turn Succeeded and records its release, in one transaction that holds its
// environment: the environment's inventory holds held in place of left, the environment holds the release, and the
// root keeps what the release did to held, and pruned (deliverer.Store).
func (s *DeliveryStore) RecordRelease(ctx context.Context, rootID uuid.UUID, env deliverer.Environment, r deliverer.Release,
	held, left, pruned []deliverer.Object) error {
	return s.db.Everywhere(controllerQueues).Transact(ctx, "recording the release", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		deliveryID, err := s.replaceObjects(ctx, q, rootID, env.ID, held, keyedBy(left))
		if err != nil {
			return err
		}
		if err := q.UpsertEnvironmentRelease(ctx, queries.UpsertEnvironmentReleaseParams{EnvironmentID: env.ID, OrgID: env.OrgID,
			Namespace: r.Namespace, Name: r.Name, Root: r.Root, Revision: int32(r.Revision), Status: r.Status, Chart: r.Chart, //nolint:gosec // Helm keeps far fewer revisions than 2^31
			ChartVersion: r.ChartVersion, Notes: r.Notes, ChartDigest: r.ChartDigest, ValuesDigest: r.ValuesDigest,
			TimeoutSeconds: seconds(r.Timeout), DeliveryID: &deliveryID, SourceChart: r.Source.Chart, SourceRepository: r.Source.Repository,
			SourceVersion: r.Source.Version}); err != nil {
			return fmt.Errorf("recording environment %s's release %s: %w", env.ID, r, err)
		}
		if err := q.SetDeliveryRootObjects(ctx, touched(append(slices.Clone(held), pruned...)), rootID); err != nil {
			return fmt.Errorf("keeping what root %s's release touched: %w", rootID, err)
		}
		return wrapIf(q.EndDeliveryRoot(ctx, string(deliverer.RootSucceeded), "", rootID), "ending root "+rootID.String())
	})
}

// ForgetRelease ends a Helm root's turn Succeeded once its release is uninstalled, in one transaction that holds its
// environment: the environment no longer holds the release, nor left, what the uninstall let go, of what it holds
// under the root a delivery recorded the release of, which a dropped root may no longer be named; an object another
// root's release took is that root's now. Of left, the root keeps those the uninstall deleted (deliverer.Store).
func (s *DeliveryStore) ForgetRelease(ctx context.Context, rootID uuid.UUID, env deliverer.Environment, r deliverer.Release, left []deliverer.Object) error {
	return s.db.Everywhere(controllerQueues).Transact(ctx, "forgetting the release", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		releases, err := releasesOf(ctx, q, env.ID)
		if err != nil {
			return err
		}
		recordedRoot := r.Root
		if i := slices.IndexFunc(releases, func(e deliverer.Release) bool { return e.Name == r.Name && e.Namespace == r.Namespace }); i >= 0 {
			recordedRoot = releases[i].Root
		}
		isLeft := keyedBy(left)
		gone := func(o deliverer.Object) bool { return o.Root == recordedRoot && isLeft(o) }
		if _, err := s.replaceObjects(ctx, q, rootID, env.ID, nil, gone); err != nil {
			return err
		}
		if err := q.DeleteEnvironmentRelease(ctx, env.ID, r.Namespace, r.Name); err != nil {
			return fmt.Errorf("forgetting environment %s's release %s: %w", env.ID, r, err)
		}
		if err := q.SetDeliveryRootObjects(ctx, touched(left), rootID); err != nil {
			return fmt.Errorf("keeping what root %s's uninstall deleted: %w", rootID, err)
		}
		return wrapIf(q.EndDeliveryRoot(ctx, string(deliverer.RootSucceeded), "", rootID), "ending root "+rootID.String())
	})
}

// replaceObjects has environment environmentID's inventory hold held in place of the objects gone names, once it
// holds the environment, and answers the delivery root rootID is of.
func (s *DeliveryStore) replaceObjects(ctx context.Context, q *queries.Queries, rootID, environmentID uuid.UUID, held []deliverer.Object,
	gone func(deliverer.Object) bool) (uuid.UUID, error) {
	if err := q.LockEnvironment(ctx, environmentID); err != nil {
		return uuid.Nil, fmt.Errorf("holding environment %s: %w", environmentID, err)
	}
	deliveryID, err := q.DeliveryOfRoot(ctx, rootID)
	if err != nil {
		return uuid.Nil, fmt.Errorf("finding root %s's delivery: %w", rootID, err)
	}
	inventory, err := objectsOf(ctx, q, environmentID)
	if err != nil {
		return uuid.Nil, err
	}
	kept := slices.DeleteFunc(inventory, gone)
	return deliveryID, setInventory(ctx, q, environmentID, deliveryID, deliverer.Merge(kept, held))
}

// keyedBy reports whether an object is one of objects, by its key.
func keyedBy(objects []deliverer.Object) func(deliverer.Object) bool {
	keys := map[string]bool{}
	for _, o := range objects {
		keys[objectKey(o)] = true
	}
	return func(o deliverer.Object) bool { return keys[objectKey(o)] }
}

// objectKey is what makes an object the same one across renders, as deliverer.Object's key is.
func objectKey(o deliverer.Object) string {
	return o.Group + "/" + o.Kind + "/" + o.Namespace + "/" + o.Name
}

// seconds is d in whole seconds, at least one.
func seconds(d time.Duration) int32 {
	return int32(max(d/time.Second, 1)) //nolint:gosec // a root's timeout is at most an hour
}
