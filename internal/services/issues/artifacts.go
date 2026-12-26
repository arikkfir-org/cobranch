package issues

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

// The errors about an issue's artifacts; an adapter maps each to its status.
var (
	// ErrArtifactNotFound is an artifact that isn't there, isn't on the issue, or that the viewer may not see.
	ErrArtifactNotFound = errors.New("artifact not found")
	// ErrArtifactAttached is an artifact that is on the issue already.
	ErrArtifactAttached = errors.New("the artifact is on the issue already")
	// ErrArtifactChanged is a change that names a version of the artifact's place on the issue it no longer is.
	ErrArtifactChanged = errors.New("the artifact's place on the issue changed since it was read")
)

// AttachedArtifact is an artifact on an issue, as the issue's readers see it
// (https://cobranch.app/kfirs/cobranch/blob/main/docs/cobranch/designs/issue-files.mdx).
type AttachedArtifact struct {
	ID    uuid.UUID
	Title string
	Kind  artifacts.Kind
	// Head is its newest version's number, and MediaType and Size that version's format and length in bytes.
	Head      int32
	MediaType string
	Size      int64
	// OpenToReaders is whether whoever reads the issue may read the artifact, through this issue.
	OpenToReaders bool
	// Readable and Manageable are whether the viewer holds artifacts.read and artifacts.manage on it, whatever gives it.
	Readable   bool
	Manageable bool
	// AttachedBy is who attached it. It is nil once they are gone.
	AttachedBy *Principal
	AttachedAt time.Time
	// Version counts the changes of its place on the issue: its ETag.
	Version int64
}

// EventArtifact is the artifact an issue.artifact_added, issue.artifact_opened, issue.artifact_closed or
// issue.artifact_removed event names. Title is empty once it isn't on the issue.
type EventArtifact struct {
	ID    uuid.UUID
	Title string
}

// ArtifactStore is what the database keeps of the artifacts on issues. Each write is one transaction that acts for
// actor, and appends the issue's event.
type ArtifactStore interface {
	// Artifacts lists the artifacts on the issue, the first attached first, without what the viewer holds on them.
	Artifacts(ctx context.Context, issueID uuid.UUID) ([]AttachedArtifact, error)
	// ArtifactsWith lists the IDs of the artifacts on the issue where the principal's grants, its own and those of the
	// issues they are open on, give it permission.
	ArtifactsWith(ctx context.Context, principalID, issueID uuid.UUID, permission string) ([]uuid.UUID, error)
	// Attach puts an artifact of the issue's organization on it. ErrArtifactNotFound when it isn't there, and
	// ErrArtifactAttached when it is on the issue already.
	Attach(ctx context.Context, actor uuid.UUID, issue Issue, artifactID uuid.UUID, openToReaders bool) error
	// AddFile makes an artifact of a file whose bytes are stored and puts it on the issue, or does neither: a
	// *limits.ExceededError when it brings the organization's artifacts over limit bytes (0 caps nothing).
	AddFile(ctx context.Context, actor uuid.UUID, issue Issue, file artifacts.NewArtifact, limit int64, openToReaders bool) error
	// SetArtifactOpen opens an artifact to the issue's readers, or closes it, and changes nothing when it is so already.
	// ErrArtifactChanged when its place on the issue is at another version now (any with 0), and ErrArtifactNotFound
	// when it isn't on the issue.
	SetArtifactOpen(ctx context.Context, actor, issueID, artifactID uuid.UUID, version int64, openToReaders bool) error
	// Detach takes an artifact off the issue, with SetArtifactOpen's errors.
	Detach(ctx context.Context, actor, issueID, artifactID uuid.UUID, version int64) error
}

// Files stores the bytes of a file and answers the artifact to write for them, with the most bytes the organization's
// artifacts may take: *artifacts.Service. CheckFile refuses what StoreFile would, before there are bytes.
type Files interface {
	CheckFile(ctx context.Context, v artifacts.Viewer, orgID uuid.UUID, name string) error
	StoreFile(ctx context.Context, v artifacts.Viewer, orgID uuid.UUID, up artifacts.Upload) (artifacts.NewArtifact, int64, error)
}

// WithFiles has AddFile store files through files.
func (s *Service) WithFiles(files Files) *Service {
	s.files = files
	return s
}

// errOpenToReadersRequired is an artifact put on an issue without saying who opens it, which has no default.
func errOpenToReadersRequired() error {
	return &orgs.ValidationError{Field: "openToReaders", Code: "artifact.open_to_readers_required",
		Message: "say whether everyone who can read the issue may open the artifact"}
}

// Artifacts lists the artifacts on one of the organization's issues, the first attached first; it takes issues.read. It
// says which of them v may read. A visitor gets only those.
func (s *Service) Artifacts(ctx context.Context, v Viewer, orgID uuid.UUID, number int) ([]AttachedArtifact, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.Artifacts")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.Int("cobranch.issue.number", number))
	issue, err := s.get(ctx, v, orgID, number)
	if err != nil {
		return nil, recordFailure(span, "listing the issue's artifacts", err)
	}
	list, err := s.attached(ctx, v, issue)
	return list, recordFailure(span, "listing the issue's artifacts", err)
}

// attached lists the artifacts on issue, which v reads, with what v holds on each. An outsider of the organization gets
// only those they may read, so nothing tells them of the others.
func (s *Service) attached(ctx context.Context, v Viewer, issue Issue) ([]AttachedArtifact, error) {
	list, err := s.store.Artifacts(ctx, issue.ID)
	if err != nil {
		return nil, fmt.Errorf("reading the artifacts on the issue: %w", err)
	}
	if len(list) == 0 {
		return nil, nil
	}
	readableIDs, err := s.artifactsWith(ctx, v, issue, artifacts.PermRead)
	if err != nil {
		return nil, err
	}
	manageableIDs, err := s.artifactsWith(ctx, v, issue, artifacts.PermManage)
	if err != nil {
		return nil, err
	}
	for i, a := range list {
		list[i].Readable, list[i].Manageable = slices.Contains(readableIDs, a.ID), slices.Contains(manageableIDs, a.ID)
	}
	outsider, err := s.authz.Outsider(ctx, v.ID, issue.OrgID)
	if err != nil {
		return nil, fmt.Errorf("reading whether the viewer is an outsider: %w", err)
	}
	if outsider {
		list = slices.DeleteFunc(list, func(a AttachedArtifact) bool { return !a.Readable })
	}
	return list, nil
}

// artifactsWith lists the IDs of the artifacts on issue where v holds permission, its own or everyone's. The IDs of
// other artifacts may be among them.
func (s *Service) artifactsWith(ctx context.Context, v Viewer, issue Issue, permission string) ([]uuid.UUID, error) {
	ids, err := s.authz.Among(ctx, v.ID, issue.OrgID, permission, func(ctx context.Context, principalID uuid.UUID) ([]uuid.UUID, error) {
		return s.store.ArtifactsWith(ctx, principalID, issue.ID, permission)
	})
	if err != nil {
		return nil, fmt.Errorf("listing the issue's artifacts where the viewer holds %s: %w", permission, err)
	}
	publicIDs, err := s.authz.PublicArtifacts(ctx, issue.OrgID, uuid.Nil, permission)
	if err != nil {
		return nil, fmt.Errorf("listing the artifacts where everyone holds %s: %w", permission, err)
	}
	return append(ids, publicIDs...), nil
}

// attachedArtifact finds one of the artifacts on issue as v sees it, or ErrArtifactNotFound.
func (s *Service) attachedArtifact(ctx context.Context, v Viewer, issue Issue, artifactID uuid.UUID) (AttachedArtifact, error) {
	list, err := s.attached(ctx, v, issue)
	if err != nil {
		return AttachedArtifact{}, err
	}
	i := slices.IndexFunc(list, func(a AttachedArtifact) bool { return a.ID == artifactID })
	if i < 0 {
		return AttachedArtifact{}, ErrArtifactNotFound
	}
	return list[i], nil
}

// writable finds the issue for v, who must read it and hold issues.write on it.
func (s *Service) writable(ctx context.Context, v Viewer, orgID uuid.UUID, number int) (Issue, error) {
	if _, _, err := s.allowed(ctx, v, orgID, number, PermWrite); err != nil {
		return Issue{}, err
	}
	return s.get(ctx, v, orgID, number)
}

// Attach puts one of the organization's artifacts on one of its issues for v, open to the issue's readers or not, and
// answers it. It takes issues.write, and artifacts.read on the artifact, or artifacts.manage to attach it open.
// openToReaders has no default: without it, it is a *orgs.ValidationError.
func (s *Service) Attach(ctx context.Context, v Viewer, orgID uuid.UUID, number int, artifactID uuid.UUID, openToReaders *bool) (AttachedArtifact, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.Attach")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.Int("cobranch.issue.number", number),
		attribute.String("cobranch.artifact.id", artifactID.String()))
	issue, err := s.writable(ctx, v, orgID, number)
	if err != nil {
		return AttachedArtifact{}, recordFailure(span, "attaching the artifact", err)
	}
	if openToReaders == nil {
		return AttachedArtifact{}, errOpenToReadersRequired()
	}
	permissions, err := s.authz.Holds(ctx, v.ID, auth.ScopeArtifact, artifactID)
	switch {
	case err != nil:
		return AttachedArtifact{}, recordFailure(span, "attaching the artifact", fmt.Errorf("reading the viewer's permissions on the artifact: %w", err))
	case !slices.Contains(permissions, artifacts.PermRead):
		return AttachedArtifact{}, ErrArtifactNotFound
	case *openToReaders && !slices.Contains(permissions, artifacts.PermManage):
		return AttachedArtifact{}, fmt.Errorf("%w: %s on the artifact, to open it to the issue's readers", auth.ErrForbidden, artifacts.PermManage)
	}
	if err := s.store.Attach(ctx, v.ID, issue, artifactID, *openToReaders); err != nil {
		return AttachedArtifact{}, recordFailure(span, "attaching the artifact", err)
	}
	a, err := s.attachedArtifact(ctx, v, issue, artifactID)
	return a, recordFailure(span, "reading the attached artifact", err)
}

// AddFile makes a file an artifact that v owns on one of the organization's issues, open to the issue's readers or not,
// and answers it. It takes issues.write, which it checks, as it does the answer, before it reads a byte of the file.
// openToReaders has no default, as Attach's.
func (s *Service) AddFile(ctx context.Context, v Viewer, orgID uuid.UUID, number int, up artifacts.Upload, openToReaders *bool) (AttachedArtifact, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.AddFile")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.Int("cobranch.issue.number", number))
	issue, err := s.writable(ctx, v, orgID, number)
	switch {
	case err != nil:
		return AttachedArtifact{}, recordFailure(span, "adding the file", err)
	case openToReaders == nil:
		return AttachedArtifact{}, errOpenToReadersRequired()
	case s.files == nil:
		return AttachedArtifact{}, artifacts.ErrFilesUnavailable
	}
	file, limit, err := s.files.StoreFile(ctx, v, orgID, up)
	if err != nil {
		return AttachedArtifact{}, recordFailure(span, "storing the file", err)
	}
	span.SetAttributes(attribute.String("cobranch.artifact.id", file.Artifact.ID.String()))
	if err := s.store.AddFile(ctx, v.ID, issue, file, limit, *openToReaders); err != nil {
		return AttachedArtifact{}, recordFailure(span, "adding the file", err)
	}
	a, err := s.attachedArtifact(ctx, v, issue, file.Artifact.ID)
	return a, recordFailure(span, "reading the added file", err)
}

// SetArtifactOpen opens an artifact on one of the organization's issues to the issue's readers, or closes it, and
// answers it as it then is. It takes issues.read, and artifacts.manage on the artifact. A change that names a version its
// place on the issue no longer is gets ErrArtifactChanged.
func (s *Service) SetArtifactOpen(ctx context.Context, v Viewer, orgID uuid.UUID, number int, artifactID uuid.UUID, version int64, openToReaders *bool) (AttachedArtifact, error) {
	ctx, span := tracer.Start(ctx, "issues.Service.SetArtifactOpen")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.Int("cobranch.issue.number", number),
		attribute.String("cobranch.artifact.id", artifactID.String()))
	issue, err := s.get(ctx, v, orgID, number)
	if err != nil {
		return AttachedArtifact{}, recordFailure(span, "changing who opens the artifact", err)
	}
	a, err := s.attachedArtifact(ctx, v, issue, artifactID)
	switch {
	case err != nil:
		return AttachedArtifact{}, recordFailure(span, "changing who opens the artifact", err)
	case !a.Manageable:
		return AttachedArtifact{}, fmt.Errorf("%w: %s on the artifact", auth.ErrForbidden, artifacts.PermManage)
	case openToReaders == nil:
		return a, nil
	}
	if err := s.store.SetArtifactOpen(ctx, v.ID, issue.ID, artifactID, version, *openToReaders); err != nil {
		return AttachedArtifact{}, recordFailure(span, "changing who opens the artifact", err)
	}
	a, err = s.attachedArtifact(ctx, v, issue, artifactID)
	return a, recordFailure(span, "reading the changed artifact", err)
}

// Detach takes an artifact off one of the organization's issues, which ends the access the issue gave to it. The
// artifact stays. It takes issues.write. One that names a version its place on the issue no longer is gets
// ErrArtifactChanged.
func (s *Service) Detach(ctx context.Context, v Viewer, orgID uuid.UUID, number int, artifactID uuid.UUID, version int64) error {
	ctx, span := tracer.Start(ctx, "issues.Service.Detach")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.organization.id", orgID.String()), attribute.Int("cobranch.issue.number", number),
		attribute.String("cobranch.artifact.id", artifactID.String()))
	issue, err := s.writable(ctx, v, orgID, number)
	if err != nil {
		return recordFailure(span, "taking the artifact off the issue", err)
	}
	return recordFailure(span, "taking the artifact off the issue", s.store.Detach(ctx, v.ID, issue.ID, artifactID, version))
}

// withArtifacts is events of issue with the artifacts they name as v sees them on the issue now: with no title once one
// isn't there. An outsider reads the events of those they may read alone.
func (s *Service) withArtifacts(ctx context.Context, v Viewer, issue Issue, events []Event) ([]Event, error) {
	if !slices.ContainsFunc(events, func(e Event) bool { return e.Artifact != nil }) {
		return events, nil
	}
	list, err := s.attached(ctx, v, issue)
	if err != nil {
		return nil, err
	}
	outsider, err := s.authz.Outsider(ctx, v.ID, issue.OrgID)
	if err != nil {
		return nil, fmt.Errorf("reading whether the viewer is an outsider: %w", err)
	}
	titles := make(map[uuid.UUID]string, len(list))
	for _, a := range list {
		titles[a.ID] = a.Title
	}
	events = slices.DeleteFunc(events, func(e Event) bool {
		return outsider && e.Artifact != nil && titles[e.Artifact.ID] == ""
	})
	for i, e := range events {
		if e.Artifact != nil {
			events[i].Artifact = &EventArtifact{ID: e.Artifact.ID, Title: titles[e.Artifact.ID]}
		}
	}
	return events, nil
}
