package issuestest

import (
	"context"
	"slices"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs/orgstest"
)

// attachments keeps the artifacts that may be on issues, by ID, and those that are, the first attached first: an
// issues.ArtifactStore in memory.
type attachments struct {
	known    map[uuid.UUID]issues.AttachedArtifact
	attached []attachment
}

// attachment is an artifact's place on an issue.
type attachment struct {
	issueID, artifactID, attachedBy uuid.UUID
	open                            bool
	attachedAt                      time.Time
	version                         int64
}

// AddArtifact makes an artifact at at, which its owner manages, for the store and the authorizer, and returns its ID.
func (s *Store) AddArtifact(at orgstest.ArtifactScope, title string) uuid.UUID {
	id := uuid.New()
	s.Orgs.Artifacts[id] = at
	s.Orgs.Grant(at.OwnerID, auth.RoleArtifactOwner, auth.ScopeArtifact, id)
	s.known[id] = issues.AttachedArtifact{ID: id, Title: title, Kind: artifacts.KindDocument, Head: 1, MediaType: "text/markdown", Size: 6}
	return id
}

// openOn lists the repositories of the issues the artifact is open on, uuid.Nil for an issue about none.
func (s *Store) openOn(artifactID uuid.UUID) []uuid.UUID {
	var repoIDs []uuid.UUID
	for _, a := range s.attached {
		if issue, ok := s.byID(a.issueID); ok && a.artifactID == artifactID && a.open {
			repoIDs = append(repoIDs, repoOf(issue.Repository))
		}
	}
	return repoIDs
}

// Artifacts lists the artifacts on the issue, the first attached first.
func (s *Store) Artifacts(_ context.Context, issueID uuid.UUID) ([]issues.AttachedArtifact, error) {
	var out []issues.AttachedArtifact
	for _, at := range s.attached {
		if at.issueID != issueID {
			continue
		}
		a := s.known[at.artifactID]
		a.OpenToReaders, a.AttachedAt, a.Version = at.open, at.attachedAt, at.version
		a.AttachedBy = &issues.Principal{ID: at.attachedBy, DisplayName: s.Orgs.Names[at.attachedBy]}
		out = append(out, a)
	}
	return out, nil
}

// ArtifactsWith lists the IDs of the artifacts on the issue where the principal holds permission.
func (s *Store) ArtifactsWith(ctx context.Context, principalID, issueID uuid.UUID, permission string) ([]uuid.UUID, error) {
	var ids []uuid.UUID
	for _, at := range s.attached {
		if at.issueID != issueID {
			continue
		}
		if permissions, _ := s.Orgs.Permissions(ctx, principalID, auth.ScopeArtifact, at.artifactID); slices.Contains(permissions, permission) { // the fake's Permissions never fails
			ids = append(ids, at.artifactID)
		}
	}
	return ids, nil
}

// place finds where the artifact's place on the issue is in attached, -1 for none.
func (s *Store) place(issueID, artifactID uuid.UUID) int {
	return slices.IndexFunc(s.attached, func(a attachment) bool { return a.issueID == issueID && a.artifactID == artifactID })
}

// Attach puts one of the organization's artifacts on the issue, once.
func (s *Store) Attach(_ context.Context, actor uuid.UUID, issue issues.Issue, artifactID uuid.UUID, openToReaders bool) error {
	switch {
	case s.Fail != nil:
		return s.Fail
	case s.Orgs.Artifacts[artifactID].OrgID != issue.OrgID:
		return issues.ErrArtifactNotFound
	case s.place(issue.ID, artifactID) >= 0:
		return issues.ErrArtifactAttached
	}
	s.attached = append(s.attached, attachment{issueID: issue.ID, artifactID: artifactID, attachedBy: actor, open: openToReaders, version: 1})
	s.artifactEvent(actor, "issue.artifact_added", issue.ID, artifactID)
	return nil
}

// AddFile makes the file an artifact with the roles it gives, and puts it on the issue.
func (s *Store) AddFile(ctx context.Context, actor uuid.UUID, issue issues.Issue, file artifacts.NewArtifact, _ int64, openToReaders bool) error {
	a := file.Artifact
	s.Orgs.Artifacts[a.ID] = orgstest.ArtifactScope{OrgID: a.OrgID, OwnerID: a.Owner.ID}
	for _, g := range file.Grants {
		s.Orgs.Grant(g.PrincipalID, g.RoleID, auth.ScopeArtifact, a.ID)
	}
	s.known[a.ID] = issues.AttachedArtifact{ID: a.ID, Title: a.Title, Kind: a.Kind, Head: 1, MediaType: file.First.MediaType, Size: file.First.Bytes()}
	return s.Attach(ctx, actor, issue, file.Artifact.ID, openToReaders)
}

// placeAt finds the artifact's place on the issue while it is at version, any with 0.
func (s *Store) placeAt(issueID, artifactID uuid.UUID, version int64) (int, error) {
	i := s.place(issueID, artifactID)
	switch {
	case s.Fail != nil:
		return i, s.Fail
	case i < 0:
		return i, issues.ErrArtifactNotFound
	case issues.Stale(version, s.attached[i].version):
		return i, issues.ErrArtifactChanged
	}
	return i, nil
}

// SetArtifactOpen opens the artifact to the issue's readers or closes it, and records nothing when it is so already.
func (s *Store) SetArtifactOpen(_ context.Context, actor, issueID, artifactID uuid.UUID, version int64, openToReaders bool) error {
	i, err := s.placeAt(issueID, artifactID, version)
	if err != nil || s.attached[i].open == openToReaders {
		return err
	}
	s.attached[i].open = openToReaders
	s.attached[i].version++
	kind := "issue.artifact_closed"
	if openToReaders {
		kind = "issue.artifact_opened"
	}
	s.artifactEvent(actor, kind, issueID, artifactID)
	return nil
}

// Detach takes the artifact off the issue.
func (s *Store) Detach(_ context.Context, actor, issueID, artifactID uuid.UUID, version int64) error {
	i, err := s.placeAt(issueID, artifactID, version)
	if err != nil {
		return err
	}
	s.attached = slices.Delete(s.attached, i, i+1)
	s.artifactEvent(actor, "issue.artifact_removed", issueID, artifactID)
	return nil
}

// artifactEvent records event kind about the issue, naming the artifact by its ID alone.
func (s *Store) artifactEvent(actor uuid.UUID, kind string, issueID, artifactID uuid.UUID) {
	s.Events[issueID] = append(s.Events[issueID], issues.Event{ID: uuid.New(), Kind: kind,
		Actor: &issues.Principal{ID: actor, DisplayName: s.Orgs.Names[actor]}, Artifact: &issues.EventArtifact{ID: artifactID}})
}
