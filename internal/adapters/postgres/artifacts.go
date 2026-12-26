package postgres

import (
	"context"
	"errors"
	"fmt"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/limits"
)

// ArtifactStore keeps the organizations' artifacts, their versions and the grants on them and on their owners
// (db/migrations/00049_artifacts.sql, 00055_artifact_owners.sql): artifacts.Store on PostgreSQL.
type ArtifactStore struct {
	db *DB
}

// NewArtifactStore returns artifacts' store on pool's database.
func NewArtifactStore(pool *pgxpool.Pool) *ArtifactStore {
	return &ArtifactStore{db: newDB(pool)}
}

var _ artifacts.Store = (*ArtifactStore)(nil)

// transact runs fn in a transaction that acts for actor (transact), mapping a taken ID to artifacts.ErrExists.
func (s *ArtifactStore) transact(ctx context.Context, scope Scope, what string, actor uuid.UUID, fn func(ctx context.Context, q *queries.Queries) error) error {
	err := scope.Transact(ctx, what, actor, fn)
	var conflict *ConflictError
	if errors.As(err, &conflict) && (conflict.Constraint == "artifacts_pkey" || conflict.Constraint == "artifact_versions_id_key") {
		return artifacts.ErrExists
	}
	return err
}

// wrapArtifact returns artifacts.ErrNotFound for a query that found no row, and err in what's context otherwise.
func wrapArtifact(what string, err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return artifacts.ErrNotFound
	}
	return fmt.Errorf("%s: %w", what, err)
}

// artifactPrincipal is the principal id, name and username name, or none when the principal is gone.
func artifactPrincipal(id *uuid.UUID, name, username *string) artifacts.Principal {
	if id == nil {
		return artifacts.Principal{}
	}
	p := artifacts.Principal{ID: *id, Username: orEmpty(username)}
	if name != nil {
		p.DisplayName = *name
	}
	return p
}

// artifactOf is the domain's view of an artifacts row, which every query reading one answers in the same columns.
func artifactOf(r queries.ArtifactRow) artifacts.Artifact {
	a := artifacts.Artifact{ID: r.ID, OrgID: r.OrgID, OrgSlug: r.OrgSlug, Owner: artifactPrincipal(r.OwnerID, r.OwnerName, r.OwnerUsername), Title: r.Title,
		Summary: r.Summary, Kind: artifacts.Kind(r.Kind), RepositoryAccess: artifacts.Reach(r.RepositoryAccess),
		OrganizationAccess: artifacts.Reach(r.OrganizationAccess), PublicAccess: artifacts.Reach(r.PublicAccess), Agent: artifactPrincipal(r.AgentID, r.AgentName, r.AgentUsername), Branch: r.Branch,
		Head: r.HeadVersion, MediaType: r.MediaType, Version: r.Version, CreatedBy: artifactPrincipal(r.CreatedBy, r.CreatedByName, r.CreatedByUsername),
		CreatedAt: r.CreatedAt, UpdatedBy: artifactPrincipal(r.UpdatedBy, r.UpdatedByName, r.UpdatedByUsername), UpdatedAt: r.UpdatedAt}
	if r.RepoID != nil && r.RepoSlug != nil {
		a.RepoID, a.RepoSlug = *r.RepoID, *r.RepoSlug
	}
	if r.TaskID != nil {
		a.TaskID = *r.TaskID
	}
	return a
}

// versionOf is the domain's view of an artifact_versions row, with its body.
func versionOf(r queries.ArtifactVersionRow) artifacts.Version {
	v := artifacts.Version{ID: r.ID, ArtifactID: r.ArtifactID, Number: r.Number, MediaType: r.MediaType, Size: r.Size, FileKey: orEmpty(r.ObjectKey),
		Author: artifactPrincipal(r.AuthorID, r.AuthorName, r.AuthorUsername), Note: r.Note, CreatedAt: r.CreatedAt, Body: r.Body}
	if r.TaskID != nil {
		v.TaskID = *r.TaskID
	}
	return v
}

// artifactTaskNumbers finds the numbers of the tasks that taskIDs name, by ID, skipping uuid.Nil: none for a visitor,
// who reads no agent's work, so that the artifacts and versions they read name no task's number.
func artifactTaskNumbers(ctx context.Context, q *queries.Queries, taskIDs ...uuid.UUID) (map[uuid.UUID]int64, error) {
	ids := slices.DeleteFunc(taskIDs, func(id uuid.UUID) bool { return id == uuid.Nil })
	if len(ids) == 0 || auth.Visiting(ctx) {
		return nil, nil
	}
	rows, err := q.ArtifactTaskNumbers(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("finding the tasks' numbers: %w", err)
	}
	out := make(map[uuid.UUID]int64, len(rows))
	for _, r := range rows {
		out[r.ID] = r.Number
	}
	return out, nil
}

// IDsWith lists the IDs of the organization's artifacts, or the repository's for a repoID, where the principal holds
// permission.
func (s *ArtifactStore) IDsWith(ctx context.Context, principalID, orgID, repoID uuid.UUID, permission string) ([]uuid.UUID, error) {
	ids, err := s.db.In(orgID).ArtifactsWith(ctx, queries.ArtifactsWithParams{OrgID: orgID, RepoID: nullable(repoID), PrincipalID: principalID,
		Permission: permission})
	if err != nil {
		return nil, fmt.Errorf("listing the artifacts with %s: %w", permission, err)
	}
	return ids, nil
}

// List reads the artifacts ids names, newest change first.
func (s *ArtifactStore) List(ctx context.Context, ids []uuid.UUID) ([]artifacts.Artifact, error) {
	scope := s.db.OfAny(Artifacts, ids)
	rows, err := scope.Artifacts(ctx, ids)
	if err != nil {
		return nil, fmt.Errorf("reading the artifacts: %w", err)
	}
	out := make([]artifacts.Artifact, 0, len(rows))
	taskIDs := make([]uuid.UUID, 0, len(rows))
	for _, r := range rows {
		a := artifactOf(queries.ArtifactRow(r))
		out, taskIDs = append(out, a), append(taskIDs, a.TaskID)
	}
	numbers, err := artifactTaskNumbers(ctx, scope.Queries, taskIDs...)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].TaskNumber = numbers[out[i].TaskID]
	}
	return out, nil
}

// Get finds an artifact.
func (s *ArtifactStore) Get(ctx context.Context, id uuid.UUID) (artifacts.Artifact, error) {
	return get(ctx, s.db.Of(Artifacts, id).Queries, id)
}

func get(ctx context.Context, q *queries.Queries, id uuid.UUID) (artifacts.Artifact, error) {
	r, err := q.Artifact(ctx, id)
	if err != nil {
		return artifacts.Artifact{}, wrapArtifact("reading the artifact", err)
	}
	a := artifactOf(r)
	numbers, err := artifactTaskNumbers(ctx, q, a.TaskID)
	a.TaskNumber = numbers[a.TaskID]
	return a, err
}

// weighVersion refuses, with a *limits.ExceededError, a version that would bring the organization's artifacts over limit
// bytes; 0 caps nothing. It sums them under the limit's lock, which every version written there takes, so two can't both
// fit on one sum.
func weighVersion(ctx context.Context, q *queries.Queries, orgID uuid.UUID, in artifacts.VersionInput, limit int64) error {
	if limit == 0 {
		return nil
	}
	if err := lockLimit(ctx, q, limits.KindArtifacts, orgID); err != nil {
		return err
	}
	usedBytes, err := q.ArtifactsBytes(ctx, orgID)
	if err != nil {
		return fmt.Errorf("summing the artifacts: %w", err)
	}
	if addedBytes := in.Bytes(); limits.Exceeds(limit, usedBytes, addedBytes) {
		return &limits.ExceededError{Kind: limits.KindArtifacts, Limit: limit, Used: usedBytes, Adding: addedBytes}
	}
	return nil
}

// UsedBytes is how many bytes every version of the organization's artifacts takes.
func (s *ArtifactStore) UsedBytes(ctx context.Context, orgID uuid.UUID) (int64, error) {
	usedBytes, err := s.db.In(orgID).ArtifactsBytes(ctx, orgID)
	if err != nil {
		return 0, fmt.Errorf("summing the artifacts: %w", err)
	}
	return usedBytes, nil
}

// Create writes the artifact, its first version and its makers' roles, and records the event.
func (s *ArtifactStore) Create(ctx context.Context, actor uuid.UUID, n artifacts.NewArtifact, limit int64) (artifacts.Artifact, error) {
	var out artifacts.Artifact
	err := s.transact(ctx, s.db.In(n.Artifact.OrgID), "creating the artifact", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := createArtifact(ctx, q, actor, n, limit); err != nil {
			return err
		}
		var err error
		out, err = get(ctx, q, n.Artifact.ID)
		return err
	})
	return out, err
}

// createArtifact writes the artifact, its first version, within the organization's limit, and its makers' roles, and
// records the event, in q's transaction.
func createArtifact(ctx context.Context, q *queries.Queries, actor uuid.UUID, n artifacts.NewArtifact, limit int64) error {
	a := n.Artifact
	if err := weighVersion(ctx, q, a.OrgID, n.First, limit); err != nil {
		return err
	}
	inserted, err := q.InsertArtifact(ctx, queries.InsertArtifactParams{ID: a.ID, OrgID: a.OrgID, RepoID: nullable(a.RepoID),
		OwnerID: nullable(a.Owner.ID), Title: a.Title,
		Summary: a.Summary, Kind: string(a.Kind), RepositoryAccess: string(a.RepositoryAccess), OrganizationAccess: string(a.OrganizationAccess),
		AgentID: nullable(a.Agent.ID), TaskID: nullable(a.TaskID), Branch: a.Branch, ActorID: actor})
	if err != nil {
		return fmt.Errorf("inserting the artifact: %w", err)
	}
	if inserted == 0 {
		return artifacts.ErrNotFound
	}
	version := queries.InsertArtifactVersionParams{ArtifactID: a.ID, Number: 1, ID: n.First.ID, MediaType: n.First.MediaType, Body: n.First.Body,
		AuthorID: actor, TaskID: nullable(a.TaskID), Note: n.First.Note}
	if file := n.First.File; file.Key != "" {
		version.ObjectKey, version.ObjectSize = &file.Key, &file.Size
	}
	if err := q.InsertArtifactVersion(ctx, version); err != nil {
		return fmt.Errorf("inserting the first version: %w", err)
	}
	for _, g := range n.Grants {
		if _, err := q.InsertGrant(ctx, queries.InsertGrantParams{PrincipalID: g.PrincipalID, RoleID: g.RoleID,
			Scope: string(auth.ScopeArtifact), ScopeID: &a.ID, Source: string(auth.SourceGrant)}); err != nil {
			return fmt.Errorf("granting the artifact's makers: %w", err)
		}
	}
	return orgEvent(ctx, q, &a.OrgID, actor, "artifact.created", a.ID, map[string]any{"title": a.Title, "repo": nullable(a.RepoID),
		"owner": nullable(a.Owner.ID), "kind": a.Kind, "task": nullable(a.TaskID)})
}

// lockArtifact locks the artifact and checks it is at version (any with AnyVersion).
func lockArtifact(ctx context.Context, q *queries.Queries, id uuid.UUID, version int64) (queries.ArtifactForUpdateRow, error) {
	r, err := q.ArtifactForUpdate(ctx, id)
	if err != nil {
		return r, wrapArtifact("locking the artifact", err)
	}
	if version != artifacts.AnyVersion && r.Version != version {
		return r, artifacts.ErrChanged
	}
	return r, nil
}

// Update changes the artifact's row if it is still at version, and records the event.
func (s *ArtifactStore) Update(ctx context.Context, actor uuid.UUID, id uuid.UUID, version int64, c artifacts.Changes) (artifacts.Artifact, error) {
	var out artifacts.Artifact
	err := s.transact(ctx, s.db.Of(Artifacts, id), "changing the artifact", actor, func(ctx context.Context, q *queries.Queries) error {
		before, err := lockArtifact(ctx, q, id, version)
		if err != nil {
			return err
		}
		if err := q.UpdateArtifact(ctx, queries.UpdateArtifactParams{Title: c.Title, Summary: c.Summary, RepositoryAccess: string(c.RepositoryAccess),
			OrganizationAccess: string(c.OrganizationAccess), PublicAccess: string(c.PublicAccess), ActorID: actor, ID: id}); err != nil {
			return fmt.Errorf("updating the artifact: %w", err)
		}
		if out, err = get(ctx, q, id); err != nil {
			return err
		}
		return orgEvent(ctx, q, &before.OrgID, actor, "artifact.changed", id, map[string]any{"title": c.Title,
			"repositoryAccess": c.RepositoryAccess, "organizationAccess": c.OrganizationAccess, "publicAccess": c.PublicAccess})
	})
	return out, err
}

// Delete deletes the artifact, its versions and the grants on it if it is still at version, and records the event.
func (s *ArtifactStore) Delete(ctx context.Context, actor uuid.UUID, id uuid.UUID, version int64) error {
	return s.transact(ctx, s.db.Of(Artifacts, id), "deleting the artifact", actor, func(ctx context.Context, q *queries.Queries) error {
		before, err := lockArtifact(ctx, q, id, version)
		if err != nil {
			return err
		}
		if err := q.DeleteArtifact(ctx, id); err != nil {
			return fmt.Errorf("deleting the artifact: %w", err)
		}
		return orgEvent(ctx, q, &before.OrgID, actor, "artifact.deleted", id, map[string]any{"title": before.Title, "repo": before.RepoID})
	})
}

// AddVersion adds the artifact's next version if it is still at version, and records the event.
func (s *ArtifactStore) AddVersion(ctx context.Context, actor uuid.UUID, id uuid.UUID, version int64, in artifacts.VersionInput, taskID uuid.UUID, limit int64) (artifacts.Artifact, error) {
	var out artifacts.Artifact
	err := s.transact(ctx, s.db.Of(Artifacts, id), "adding the artifact's version", actor, func(ctx context.Context, q *queries.Queries) error {
		before, err := lockArtifact(ctx, q, id, version)
		if err != nil {
			return err
		}
		if err := weighVersion(ctx, q, before.OrgID, in, limit); err != nil {
			return err
		}
		number := before.HeadVersion + 1
		if err := q.InsertArtifactVersion(ctx, queries.InsertArtifactVersionParams{ArtifactID: id, Number: number, ID: in.ID,
			MediaType: in.MediaType, Body: in.Body, AuthorID: actor, TaskID: nullable(taskID), Note: in.Note}); err != nil {
			return fmt.Errorf("inserting the version: %w", err)
		}
		if err := q.AdvanceArtifact(ctx, number, actor, id); err != nil {
			return fmt.Errorf("advancing the artifact: %w", err)
		}
		if out, err = get(ctx, q, id); err != nil {
			return err
		}
		return orgEvent(ctx, q, &before.OrgID, actor, "artifact.version_added", id, map[string]any{"number": number,
			"mediaType": in.MediaType, "task": nullable(taskID)})
	})
	return out, err
}

// Versions lists the artifact's versions, newest first, without their bodies.
func (s *ArtifactStore) Versions(ctx context.Context, id uuid.UUID) ([]artifacts.Version, error) {
	scope := s.db.Of(Artifacts, id)
	rows, err := scope.ArtifactVersions(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("listing the artifact's versions: %w", err)
	}
	out := make([]artifacts.Version, 0, len(rows))
	taskIDs := make([]uuid.UUID, 0, len(rows))
	for _, r := range rows {
		v := versionOf(queries.ArtifactVersionRow{ArtifactID: r.ArtifactID, Number: r.Number, ID: r.ID, MediaType: r.MediaType,
			Size: r.Size, AuthorID: r.AuthorID, AuthorName: r.AuthorName, AuthorUsername: r.AuthorUsername, TaskID: r.TaskID, Note: r.Note, CreatedAt: r.CreatedAt})
		out, taskIDs = append(out, v), append(taskIDs, v.TaskID)
	}
	numbers, err := artifactTaskNumbers(ctx, scope.Queries, taskIDs...)
	if err != nil {
		return nil, err
	}
	for i := range out {
		out[i].TaskNumber = numbers[out[i].TaskID]
	}
	return out, nil
}

// Version finds a version of the artifact with its body.
func (s *ArtifactStore) Version(ctx context.Context, id uuid.UUID, number int32) (artifacts.Version, error) {
	scope := s.db.Of(Artifacts, id)
	r, err := scope.ArtifactVersion(ctx, id, number)
	if err != nil {
		return artifacts.Version{}, wrapArtifact("reading the version", err)
	}
	v := versionOf(r)
	numbers, err := artifactTaskNumbers(ctx, scope.Queries, v.TaskID)
	v.TaskNumber = numbers[v.TaskID]
	return v, err
}

// VersionByID finds the version a call wrote, by its ID, with its body.
func (s *ArtifactStore) VersionByID(ctx context.Context, versionID uuid.UUID) (artifacts.Version, error) {
	r, err := s.db.Everywhere("finding an artifact's version by its ID, before its organization is known").ArtifactVersionByID(ctx, versionID)
	if err != nil {
		return artifacts.Version{}, wrapArtifact("finding the version", err)
	}
	return s.Version(ctx, r.ArtifactID, r.Number)
}

// Grants lists the roles principals hold on the artifact itself, by display name.
func (s *ArtifactStore) Grants(ctx context.Context, id uuid.UUID) ([]artifacts.Grant, error) {
	rows, err := s.db.Of(Artifacts, id).ArtifactGrantees(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("listing the artifact's grants: %w", err)
	}
	return artifactGrants(rows), nil
}

// PersonGrants lists the roles principals hold on the user, by display name.
func (s *ArtifactStore) PersonGrants(ctx context.Context, userID uuid.UUID) ([]artifacts.Grant, error) {
	rows, err := s.db.Everywhere(personal).PersonGrantees(ctx, userID)
	if err != nil {
		return nil, fmt.Errorf("listing the grants on the person: %w", err)
	}
	grantees := make([]queries.ArtifactGranteesRow, 0, len(rows))
	for _, r := range rows {
		grantees = append(grantees, queries.ArtifactGranteesRow(r))
	}
	return artifactGrants(grantees), nil
}

// artifactGrants is the domain's view of grantees' rows, leaving out a role that is none of the artifact roles.
func artifactGrants(rows []queries.ArtifactGranteesRow) []artifacts.Grant {
	out := make([]artifacts.Grant, 0, len(rows))
	for _, r := range rows {
		if role, ok := artifacts.RoleOf(r.RoleID); ok {
			out = append(out, artifacts.Grant{Principal: artifacts.Principal{ID: r.ID, Kind: auth.Kind(r.Kind), DisplayName: r.DisplayName,
				Username: orEmpty(r.Username)}, Role: role})
		}
	}
	return out
}

// Principal finds one of the organization's members, or a principal of its own: an API key, a job or an agent.
func (s *ArtifactStore) Principal(ctx context.Context, orgID, principalID uuid.UUID) (artifacts.Principal, error) {
	r, err := s.db.In(orgID).Grantee(ctx, principalID, orgID)
	if err != nil {
		return artifacts.Principal{}, wrapArtifact("finding the principal", err)
	}
	return artifacts.Principal{ID: r.ID, Kind: auth.Kind(r.Kind), DisplayName: r.DisplayName, Username: orEmpty(r.Username)}, nil
}

// Colleague finds a member of one of the user's organizations, or an agent of one.
func (s *ArtifactStore) Colleague(ctx context.Context, userID, principalID uuid.UUID) (artifacts.Principal, error) {
	r, err := s.db.Everywhere(personal).Colleague(ctx, principalID, userID)
	if err != nil {
		return artifacts.Principal{}, wrapArtifact("finding the principal", err)
	}
	return artifacts.Principal{ID: r.ID, Kind: auth.Kind(r.Kind), DisplayName: r.DisplayName, Username: orEmpty(r.Username)}, nil
}

// Share gives the principal the role on the artifact in place of any artifact role it held there, and records it.
func (s *ArtifactStore) Share(ctx context.Context, actor uuid.UUID, a artifacts.Artifact, principalID, roleID uuid.UUID) error {
	return s.transact(ctx, s.db.In(a.OrgID), "sharing the artifact", actor, func(ctx context.Context, q *queries.Queries) error {
		if _, err := q.LockOrganization(ctx, a.OrgID); err != nil {
			return wrapArtifact("locking the organization", err)
		}
		if _, err := lockArtifact(ctx, q, a.ID, artifacts.AnyVersion); err != nil {
			return err
		}
		if _, err := q.DeleteArtifactGrants(ctx, principalID, a.ID); err != nil {
			return fmt.Errorf("deleting the roles it held: %w", err)
		}
		if _, err := q.InsertGrant(ctx, queries.InsertGrantParams{PrincipalID: principalID, RoleID: roleID,
			Scope: string(auth.ScopeArtifact), ScopeID: &a.ID, Source: string(auth.SourceGrant)}); err != nil {
			return fmt.Errorf("inserting the grant: %w", err)
		}
		return orgEvent(ctx, q, &a.OrgID, actor, "artifact.shared", principalID, map[string]any{"artifact": a.ID, "role": roleID})
	})
}

// Unshare takes every role the principal holds on the artifact itself, and records it.
func (s *ArtifactStore) Unshare(ctx context.Context, actor uuid.UUID, a artifacts.Artifact, principalID uuid.UUID) error {
	return s.transact(ctx, s.db.In(a.OrgID), "unsharing the artifact", actor, func(ctx context.Context, q *queries.Queries) error {
		n, err := q.DeleteArtifactGrants(ctx, principalID, a.ID)
		if err != nil {
			return fmt.Errorf("deleting the grants: %w", err)
		}
		if n == 0 {
			return artifacts.ErrNotFound
		}
		return orgEvent(ctx, q, &a.OrgID, actor, "artifact.unshared", principalID, map[string]any{"artifact": a.ID})
	})
}

// SharePerson gives the principal the role on actor in place of any role it held there, and records it as an event of
// the installation's, since a person's artifacts span their organizations.
func (s *ArtifactStore) SharePerson(ctx context.Context, actor, principalID, roleID uuid.UUID) error {
	return s.transact(ctx, s.db.Everywhere(personal), "sharing the person's artifacts", actor, func(ctx context.Context, q *queries.Queries) error {
		if _, err := q.DeletePersonGrants(ctx, principalID, actor); err != nil {
			return fmt.Errorf("deleting the roles it held: %w", err)
		}
		if _, err := q.InsertGrant(ctx, queries.InsertGrantParams{PrincipalID: principalID, RoleID: roleID,
			Scope: string(auth.ScopeUser), ScopeID: &actor, Source: string(auth.SourceGrant)}); err != nil {
			return fmt.Errorf("inserting the grant: %w", err)
		}
		return orgEvent(ctx, q, nil, actor, "artifacts.person_shared", principalID, map[string]any{"role": roleID})
	})
}

// UnsharePerson takes every role the principal holds on actor, and records it as SharePerson does.
func (s *ArtifactStore) UnsharePerson(ctx context.Context, actor, principalID uuid.UUID) error {
	return s.transact(ctx, s.db.Everywhere(personal), "unsharing the person's artifacts", actor, func(ctx context.Context, q *queries.Queries) error {
		n, err := q.DeletePersonGrants(ctx, principalID, actor)
		if err != nil {
			return fmt.Errorf("deleting the grants: %w", err)
		}
		if n == 0 {
			return artifacts.ErrNotFound
		}
		return orgEvent(ctx, q, nil, actor, "artifacts.person_unshared", principalID, nil)
	})
}
