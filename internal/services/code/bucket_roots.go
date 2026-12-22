package code

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/orgs"
)

// BucketRootState is where a delivery stands with one of its bucket roots, as its pod last reported it.
type BucketRootState string

// The states of a delivery's bucket root. Its pod writes the files whose objects are missing or differ
// (publishing), and ends having written at least one (published) or none (unchanged). A dry delivery's pod only
// looks, and is pending when it would write one. A root whose upload failed is failed: what it wrote stays.
const (
	BucketPublishing BucketRootState = "publishing"
	BucketPublished  BucketRootState = "published"
	BucketUnchanged  BucketRootState = "unchanged"
	BucketPending    BucketRootState = "pending"
	BucketFailed     BucketRootState = "failed"
)

// bucketRootStates are the states a pod may report.
var bucketRootStates = []BucketRootState{BucketPublishing, BucketPublished, BucketUnchanged, BucketPending, BucketFailed}

// ObjectState is what a delivery's pod did, or found, at one object of a bucket root.
type ObjectState string

// What a pod did at an object: it wrote the file there (written), found it there as the file is, content and
// headers (unchanged), deleted one the artifact holds no file for (deleted), or, looking for a dry delivery, found
// none (missing), another (differs) or one the artifact holds no file for (extra).
const (
	ObjectWritten   ObjectState = "written"
	ObjectUnchanged ObjectState = "unchanged"
	ObjectDeleted   ObjectState = "deleted"
	ObjectMissing   ObjectState = "missing"
	ObjectDiffers   ObjectState = "differs"
	ObjectExtra     ObjectState = "extra"
)

// objectStates are the states a pod may report of an object.
var objectStates = []ObjectState{ObjectWritten, ObjectUnchanged, ObjectDeleted, ObjectMissing, ObjectDiffers, ObjectExtra}

// BucketObject is one object of a bucket root, as its pod reported it: its key, and what the pod did or found there.
type BucketObject struct {
	Key   string      `json:"key"`
	State ObjectState `json:"state"`
}

// MaxReportedObjects is the most objects a report lists; Counts counts them all.
const MaxReportedObjects = 1000

// BucketRootReport is what a delivery's pod reports of one of its bucket roots: where it stands, the artifact it
// publishes, the bucket and prefix it publishes to, how many objects it found in each state, and the objects, the
// first MaxReportedObjects of them, those it wrote or would write first.
type BucketRootReport struct {
	Name   string
	State  BucketRootState
	Source string
	// Bucket is the bucket's name among its environment's; empty in a report from when an environment named one alone.
	Bucket      string
	Destination string
	Counts      map[ObjectState]int
	Objects     []BucketObject
	// ReportedAt is when the pod last reported it; the store sets it.
	ReportedAt time.Time
}

// ErrNotPublishingBucket is a report of a bucket root for a delivery that publishes none now, or not that root.
var ErrNotPublishingBucket = errors.New("the delivery publishes no such bucket root now")

// maxObjectKeyLength is the longest key a report names, and the longest source or destination.
const maxObjectKeyLength = 1024

// BucketStore keeps what deliveries' pods report of their bucket roots.
type BucketStore interface {
	// ReportBucketRoot keeps what a delivery's pod reported of one of its bucket roots, over what it reported
	// before: ErrNotPublishingBucket when the delivery no longer renders or publishes no root of that name.
	ReportBucketRoot(ctx context.Context, deliveryID uuid.UUID, report BucketRootReport) error
	// BucketRoots lists what a delivery's pods reported of its bucket roots, in the order it planned them.
	BucketRoots(ctx context.Context, deliveryID uuid.UUID) ([]BucketRootReport, error)
}

// ReportBucketRoot keeps what the pod of one of the repository's deliveries reports of one of its bucket roots,
// with the delivery's own token: ErrForbidden under any other credential, ErrNotPublishingBucket when the delivery
// publishes no such root now, and an orgs.ValidationError for a report that names an unknown state or holds too
// much. The delivery's page shows it.
func (s *Service) ReportBucketRoot(ctx context.Context, v Viewer, repoID uuid.UUID, number int64, report BucketRootReport) error {
	ctx, span := tracer.Start(ctx, "code.Service.ReportBucketRoot")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.delivery.number", number),
		attribute.String("cobranch.bucket.root", report.Name), attribute.String("cobranch.bucket.state", string(report.State)))
	deliveryID, err := s.reportingDelivery(ctx, v, repoID, number)
	if err != nil {
		return recordFailure(span, "reporting the bucket root", err)
	}
	if err := checkBucketReport(report); err != nil {
		return recordFailure(span, "reporting the bucket root", err)
	}
	if err := s.store.ReportBucketRoot(ctx, deliveryID, report); err != nil {
		return recordFailure(span, "reporting the bucket root", err)
	}
	return nil
}

// BucketRoots lists what the pods of one of the repository's deliveries reported of its bucket roots, in the order
// it planned them; it takes repo.read, as reading the delivery does. A visitor reads none: the reports name buckets,
// and their table is closed to visitors.
func (s *Service) BucketRoots(ctx context.Context, v Viewer, repoID uuid.UUID, number int64) ([]BucketRootReport, error) {
	ctx, span := tracer.Start(ctx, "code.Service.BucketRoots")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.delivery.number", number))
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return nil, recordFailure(span, "listing the delivery's bucket roots", err)
	}
	d, err := s.store.Delivery(ctx, repoID, number)
	if err != nil {
		return nil, recordFailure(span, "listing the delivery's bucket roots", err)
	}
	if visiting {
		return nil, nil
	}
	reports, err := s.store.BucketRoots(ctx, d.ID)
	if err != nil {
		return nil, recordFailure(span, "listing the delivery's bucket roots", err)
	}
	return reports, nil
}

// reportingDelivery is the ID of the repository's delivery whose pod, v, reports one of its roots with the
// delivery's own token: ErrForbidden under any other credential.
func (s *Service) reportingDelivery(ctx context.Context, v Viewer, repoID uuid.UUID, number int64) (uuid.UUID, error) {
	if err := s.requireRead(ctx, v, repoID); err != nil {
		return uuid.Nil, err
	}
	d, err := s.store.Delivery(ctx, repoID, number)
	if err != nil {
		return uuid.Nil, fmt.Errorf("reading delivery %d: %w", number, err)
	}
	if err := s.authz.Renders(ctx, d.ID); err != nil {
		return uuid.Nil, fmt.Errorf("checking the token of delivery %d: %w", number, err)
	}
	return d.ID, nil
}

// checkBucketReport refuses a report the store would not keep as it is: an unknown state, or more objects or text
// than a report holds.
func checkBucketReport(r BucketRootReport) error {
	text := func(s string) bool { return s != "" && len(s) <= maxObjectKeyLength }
	switch {
	case r.Name == "":
		return &orgs.ValidationError{Field: "name", Code: "name.invalid", Message: "A report names its bucket root."}
	case !slices.Contains(bucketRootStates, r.State):
		return &orgs.ValidationError{Field: "state", Code: "state.invalid", Message: fmt.Sprintf("%q is not a state of a bucket root.", r.State)}
	case !text(r.Source):
		return &orgs.ValidationError{Field: "source", Code: "source.invalid", Message: "A report names its source, in at most 1024 bytes."}
	case len(r.Bucket) > 40:
		return &orgs.ValidationError{Field: "bucket", Code: "bucket.invalid", Message: "A report names its bucket in at most 40 bytes."}
	case !text(r.Destination):
		return &orgs.ValidationError{Field: "destination", Code: "destination.invalid", Message: "A report names its destination, in at most 1024 bytes."}
	case len(r.Objects) > MaxReportedObjects:
		return &orgs.ValidationError{Field: "objects", Code: "objects.invalid", Message: fmt.Sprintf("A report lists at most %d objects.", MaxReportedObjects)}
	}
	for state, count := range r.Counts {
		if !slices.Contains(objectStates, state) || count < 0 {
			return &orgs.ValidationError{Field: "counts", Code: "counts.invalid", Message: "Counts are of objects by state: written, unchanged, deleted, missing, differs or extra."}
		}
	}
	for _, o := range r.Objects {
		if !text(o.Key) || !slices.Contains(objectStates, o.State) {
			return &orgs.ValidationError{Field: "objects", Code: "objects.invalid",
				Message: "An object has a key of at most 1024 bytes and a state: written, unchanged, deleted, missing, differs or extra."}
		}
	}
	return nil
}
