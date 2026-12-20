package code

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/orgs"
)

// ImageRootState is where a delivery stands with one of its image roots, as its pod last reported it.
type ImageRootState string

// The states of a delivery's image root. Its pod copies the source to the destinations that lack it (copying), and
// ends having copied to at least one (published) or having found the source's digest at every one (unchanged). A dry
// delivery's pod only looks, and is pending when a destination lacks it. A root whose copy failed is failed.
const (
	ImageCopying   ImageRootState = "copying"
	ImagePublished ImageRootState = "published"
	ImageUnchanged ImageRootState = "unchanged"
	ImagePending   ImageRootState = "pending"
	ImageFailed    ImageRootState = "failed"
)

// imageRootStates are the states a pod may report.
var imageRootStates = []ImageRootState{ImageCopying, ImagePublished, ImageUnchanged, ImagePending, ImageFailed}

// ImageDestinationState is what a delivery's pod did, or found, at one destination of an image root.
type ImageDestinationState string

// What a pod did at a destination: it copied the source there (copied), found the source's digest there already
// (present), or, looking for a dry delivery, found no image (missing) or another digest (differs).
const (
	ImageCopied  ImageDestinationState = "copied"
	ImagePresent ImageDestinationState = "present"
	ImageMissing ImageDestinationState = "missing"
	ImageDiffers ImageDestinationState = "differs"
)

// imageDestinationStates are the states a pod may report of a destination.
var imageDestinationStates = []ImageDestinationState{ImageCopied, ImagePresent, ImageMissing, ImageDiffers}

// ImageDestination is one destination of an image root, as its pod reported it: its reference, the digest it holds
// now, empty for one that holds no image, and what the pod did or found there. ReplacedDigest is the digest a copy found
// there and wrote over, empty when it found no image or copied nothing: what a tag that drifted held.
type ImageDestination struct {
	Reference      string                `json:"reference"`
	Digest         string                `json:"digest"`
	State          ImageDestinationState `json:"state"`
	ReplacedDigest string                `json:"replacedDigest,omitempty"`
}

// ImageRootReport is what a delivery's pod reports of one of its image roots: where it stands, the source it copies,
// the digest the source's registry answered for it, empty until it did, and its destinations.
type ImageRootReport struct {
	Name         string
	State        ImageRootState
	Source       string
	SourceDigest string
	Destinations []ImageDestination
	// ReportedAt is when the pod last reported it; the store sets it.
	ReportedAt time.Time
}

// ErrNotCopyingImage is a report of an image root for a delivery that copies none now, or not that root.
var ErrNotCopyingImage = errors.New("the delivery copies no such image root now")

// imageDigest is a manifest's digest, as registries name one.
var imageDigest = regexp.MustCompile(`^sha256:[a-f0-9]{64}$`)

// maxImageReferenceLength is the longest reference a report names.
const maxImageReferenceLength = 512

// ImageStore keeps what deliveries' pods report of their image roots.
type ImageStore interface {
	// ReportImageRoot keeps what a delivery's pod reported of one of its image roots, over what it reported before:
	// ErrNotCopyingImage when the delivery no longer renders or copies no root of that name.
	ReportImageRoot(ctx context.Context, deliveryID uuid.UUID, report ImageRootReport) error
	// ImageRoots lists what a delivery's pods reported of its image roots, in the order it planned them.
	ImageRoots(ctx context.Context, deliveryID uuid.UUID) ([]ImageRootReport, error)
}

// ReportImageRoot keeps what the pod of one of the repository's deliveries reports of one of its image roots, with
// the delivery's own token: ErrForbidden under any other credential, ErrNotCopyingImage when the delivery copies no
// such root now, and an orgs.ValidationError for a report that names an unknown state or holds too much. The
// delivery's page shows it.
func (s *Service) ReportImageRoot(ctx context.Context, v Viewer, repoID uuid.UUID, number int64, report ImageRootReport) error {
	ctx, span := tracer.Start(ctx, "code.Service.ReportImageRoot")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.delivery.number", number),
		attribute.String("cobranch.image.root", report.Name), attribute.String("cobranch.image.state", string(report.State)))
	if err := s.requireRead(ctx, v, repoID); err != nil {
		return recordFailure(span, "reporting the image root", err)
	}
	d, err := s.store.Delivery(ctx, repoID, number)
	if err != nil {
		return recordFailure(span, "reporting the image root", err)
	}
	if err := s.authz.Renders(ctx, d.ID); err != nil {
		return recordFailure(span, "reporting the image root", err)
	}
	if err := checkImageReport(report); err != nil {
		return recordFailure(span, "reporting the image root", err)
	}
	if err := s.store.ReportImageRoot(ctx, d.ID, report); err != nil {
		return recordFailure(span, "reporting the image root", err)
	}
	return nil
}

// ImageRoots lists what the pods of one of the repository's deliveries reported of its image roots, in the order it
// planned them; it takes repo.read, as reading the delivery does. A visitor reads none: the reports name registries,
// and their table is closed to visitors.
func (s *Service) ImageRoots(ctx context.Context, v Viewer, repoID uuid.UUID, number int64) ([]ImageRootReport, error) {
	ctx, span := tracer.Start(ctx, "code.Service.ImageRoots")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.delivery.number", number))
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return nil, recordFailure(span, "listing the delivery's image roots", err)
	}
	d, err := s.store.Delivery(ctx, repoID, number)
	if err != nil {
		return nil, recordFailure(span, "listing the delivery's image roots", err)
	}
	if visiting {
		return nil, nil
	}
	reports, err := s.store.ImageRoots(ctx, d.ID)
	if err != nil {
		return nil, recordFailure(span, "listing the delivery's image roots", err)
	}
	return reports, nil
}

// checkImageReport refuses a report the store would not keep as it is: an unknown state, a digest that is none, or
// more destinations or text than a report holds.
func checkImageReport(r ImageRootReport) error {
	digest := func(d string) bool { return d == "" || imageDigest.MatchString(d) }
	switch {
	case r.Name == "":
		return &orgs.ValidationError{Field: "name", Code: "name.invalid", Message: "A report names its image root."}
	case !slices.Contains(imageRootStates, r.State):
		return &orgs.ValidationError{Field: "state", Code: "state.invalid", Message: fmt.Sprintf("%q is not a state of an image root.", r.State)}
	case r.Source == "" || len(r.Source) > maxImageReferenceLength:
		return &orgs.ValidationError{Field: "source", Code: "source.invalid", Message: "A report names its source, in at most 512 bytes."}
	case !digest(r.SourceDigest):
		return &orgs.ValidationError{Field: "sourceDigest", Code: "sourceDigest.invalid", Message: "A digest is sha256: and 64 hexadecimal digits."}
	case len(r.Destinations) > MaxImageTags:
		return &orgs.ValidationError{Field: "destinations", Code: "destinations.invalid", Message: fmt.Sprintf("A report names at most %d destinations.", MaxImageTags)}
	}
	for _, d := range r.Destinations {
		if d.Reference == "" || len(d.Reference) > maxImageReferenceLength || !digest(d.Digest) || !digest(d.ReplacedDigest) ||
			!slices.Contains(imageDestinationStates, d.State) {
			return &orgs.ValidationError{Field: "destinations", Code: "destinations.invalid",
				Message: "A destination has a reference of at most 512 bytes, a digest or none, and a state: copied, present, missing or differs."}
		}
	}
	return nil
}
