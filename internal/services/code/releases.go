package code

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/orgs"
)

// The most a report of a Helm release holds: objects in its manifest, differences a dry run found, and bytes of its
// chart's notes. A release with more objects or differences is refused, as a render of more objects would be; the pod
// cuts longer notes to MaxReleaseNotes.
const (
	MaxReleaseObjects  = 5000
	MaxReleaseChanges  = 500
	MaxReleaseNotes    = 64 << 10
	maxReleaseText     = 1024
	maxReleaseStatus   = 32
	maxReleaseDigest   = 128
	maxReleaseRevision = 1 << 30
)

// ObjectAction is what a delivery's apply did to an object.
type ObjectAction string

// What an apply did to an object: made it (created), changed it (configured), found it as the render holds it
// (unchanged), or deleted it once the render held it no longer (pruned).
const (
	ActionCreated    ObjectAction = "created"
	ActionConfigured ObjectAction = "configured"
	ActionUnchanged  ObjectAction = "unchanged"
	ActionPruned     ObjectAction = "pruned"
)

// objectActions are the actions a pod may report.
var objectActions = []ObjectAction{"", ActionCreated, ActionConfigured, ActionUnchanged, ActionPruned}

// ReleaseObject is an object a Helm release's manifest holds, with what the revision the pod made did to it, or
// pruned for one its uninstall deleted; no action from a pod that made none.
type ReleaseObject struct {
	Group     string
	Version   string
	Kind      string
	Namespace string
	Name      string
	Action    ObjectAction
}

// ReleaseReport is what a Helm root's pod reports of its release once Helm is done: the revision it reached and
// Helm's status of it, the name and version of that revision's chart and the notes Helm rendered from it, the digests
// of the chart and the merged values it installed, which the controller compares with the next commit's without
// rendering, the objects its manifest holds, which the delivery's health and inventory follow, and, from a dry run,
// the differences an upgrade would make.
type ReleaseReport struct {
	Root         string
	Revision     int
	Status       string
	Chart        string
	ChartVersion string
	Notes        string
	ChartDigest  string
	ValuesDigest string
	Changes      []string
	Objects      []ReleaseObject
}

// DeliveryRelease is the Helm release one of a delivery's Helm roots installs, upgrades or uninstalls, with what its
// pod reported of it once Helm was done, which is empty before then and when its pod ended without reporting.
type DeliveryRelease struct {
	Name, Namespace string
	// Uninstalled is whether the delivery uninstalls it, as its commit no longer declares its root.
	Uninstalled bool
	// Revision is the revision it reached, or for an uninstall or a dry run the one it was at; 0 for none.
	Revision int
	// Status is Helm's status of that revision, such as deployed, failed or uninstalled.
	Status string
	// Chart and ChartVersion name the chart that revision was made from, and Notes are what Helm rendered from its
	// NOTES.txt, as Helm stores them with the revision.
	Chart, ChartVersion, Notes string
	// Changes are what a dry run found an install, upgrade or uninstall would change.
	Changes []string
}

// EnvironmentRelease is a Helm release an environment holds, as the delivery that last installed or upgraded it
// recorded it.
type EnvironmentRelease struct {
	Name, Namespace string
	// Root is the root of /cobranch.yaml that delivers it.
	Root     string
	Revision int
	Status   string
	// Chart and ChartVersion name the chart that revision was made from, and Notes are what Helm rendered from its
	// NOTES.txt; empty for a release recorded before deliveries reported them.
	Chart, ChartVersion, Notes string
	// DeliveryNumber is the number of the delivery that recorded it; 0 once that delivery is gone.
	DeliveryNumber int64
}

// ErrNotRunningRelease is a report of a Helm root for a delivery that runs none now, or not that root.
var ErrNotRunningRelease = errors.New("the delivery runs no such Helm root now")

// ReleaseStore keeps what deliveries' pods report of their Helm releases.
type ReleaseStore interface {
	// ReportRelease keeps what a delivery's pod reported of one of its Helm roots' releases, over what it reported
	// before: ErrNotRunningRelease when the delivery has ended or runs no Helm root of that name now.
	ReportRelease(ctx context.Context, deliveryID uuid.UUID, report ReleaseReport) error
}

// ReportRelease keeps what the pod of one of the repository's deliveries reports of one of its Helm roots' releases,
// with the delivery's own token: ErrForbidden under any other credential, ErrNotRunningRelease when the delivery runs
// no such root now, and an orgs.ValidationError for a report that holds too much. The controller records the release
// from it once the pod ends.
func (s *Service) ReportRelease(ctx context.Context, v Viewer, repoID uuid.UUID, number int64, report ReleaseReport) error {
	ctx, span := tracer.Start(ctx, "code.Service.ReportRelease")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.delivery.number", number),
		attribute.String("cobranch.delivery.root", report.Root), attribute.Int("cobranch.release.revision", report.Revision))
	if err := s.requireRead(ctx, v, repoID); err != nil {
		return recordFailure(span, "reporting the release", err)
	}
	d, err := s.store.Delivery(ctx, repoID, number)
	if err != nil {
		return recordFailure(span, "reporting the release", err)
	}
	if err := s.authz.Renders(ctx, d.ID); err != nil {
		return recordFailure(span, "reporting the release", err)
	}
	if err := checkReleaseReport(report); err != nil {
		return recordFailure(span, "reporting the release", err)
	}
	if err := s.store.ReportRelease(ctx, d.ID, report); err != nil {
		return recordFailure(span, "reporting the release", err)
	}
	return nil
}

// checkReleaseReport refuses a report the store would not keep as it is: one that names no root, a revision out of
// range, or more objects, differences, notes or text than a report holds.
func checkReleaseReport(r ReleaseReport) error {
	switch {
	case r.Root == "" || len(r.Root) > maxReleaseText:
		return &orgs.ValidationError{Field: "root", Code: "root.invalid", Message: "A report names its Helm root."}
	case r.Revision < 0 || r.Revision > maxReleaseRevision:
		return &orgs.ValidationError{Field: "revision", Code: "revision.invalid", Message: "A release's revision is a positive number."}
	case len(r.Status) > maxReleaseStatus || len(r.ChartDigest) > maxReleaseDigest || len(r.ValuesDigest) > maxReleaseDigest:
		return &orgs.ValidationError{Field: "status", Code: "status.invalid", Message: "A release's status and digests are short."}
	case len(r.Chart) > maxReleaseText || len(r.ChartVersion) > maxReleaseText:
		return &orgs.ValidationError{Field: "chart", Code: "chart.invalid", Message: "A chart's name and version are at most 1024 bytes each."}
	case len(r.Notes) > MaxReleaseNotes:
		return &orgs.ValidationError{Field: "notes", Code: "notes.invalid", Message: fmt.Sprintf("A chart's notes are at most %d bytes.", MaxReleaseNotes)}
	case len(r.Objects) > MaxReleaseObjects:
		return &orgs.ValidationError{Field: "objects", Code: "objects.invalid", Message: fmt.Sprintf("A release holds at most %d objects.", MaxReleaseObjects)}
	case len(r.Changes) > MaxReleaseChanges:
		return &orgs.ValidationError{Field: "changes", Code: "changes.invalid", Message: fmt.Sprintf("A report names at most %d differences.", MaxReleaseChanges)}
	case slices.ContainsFunc(r.Changes, func(c string) bool { return len(c) > maxReleaseText }):
		return &orgs.ValidationError{Field: "changes", Code: "changes.invalid", Message: "A difference is at most 1024 bytes."}
	}
	for _, o := range r.Objects {
		if o.Version == "" || o.Kind == "" || o.Name == "" || len(o.Group)+len(o.Version)+len(o.Kind)+len(o.Namespace)+len(o.Name) > maxReleaseText ||
			!slices.Contains(objectActions, o.Action) {
			return &orgs.ValidationError{Field: "objects", Code: "objects.invalid",
				Message: "An object names its version, kind and name, in at most 1024 bytes, and an action or none: created, configured, unchanged or pruned."}
		}
	}
	return nil
}
