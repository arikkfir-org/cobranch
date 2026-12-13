package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/publication"
)

// MirrorStore keeps the repositories' mirrors (db/migrations/00080_mirrors.sql): mirrors.Store on PostgreSQL.
type MirrorStore struct {
	db *DB
}

// NewMirrorStore returns mirrors' store on pool's database.
func NewMirrorStore(pool *pgxpool.Pool) *MirrorStore {
	return &MirrorStore{db: newDB(pool)}
}

var (
	_ mirrors.Store     = (*MirrorStore)(nil)
	_ mirrors.SyncStore = (*MirrorStore)(nil)
)

// transact runs fn in a transaction that acts for actor (transact), mapping a taken remote to mirrors.ErrURLTaken.
func (s *MirrorStore) transact(ctx context.Context, scope Scope, what string, actor uuid.UUID, fn func(ctx context.Context, q *queries.Queries) error) error {
	err := scope.Transact(ctx, what, actor, fn)
	var conflict *ConflictError
	switch {
	case errors.As(err, &conflict) && conflict.Constraint == "mirrors_repo_id_url_key":
		return mirrors.ErrURLTaken
	case errors.As(err, &conflict) && conflict.Constraint == "mirrors_github_repository":
		return mirrors.ErrGitHubRepositoryTaken
	}
	return err
}

// wrapMirror returns mirrors.ErrNotFound for a query that found no row, and err in what's context otherwise.
func wrapMirror(what string, err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return mirrors.ErrNotFound
	}
	return fmt.Errorf("%s: %w", what, err)
}

// mirrorOf is the domain's view of a mirrors row, which every query reading one answers in the same columns.
func mirrorOf(r queries.MirrorRow) mirrors.Mirror {
	out := mirrors.Mirror{ID: r.ID, OrgID: r.OrgID, RepoID: r.RepoID, PrincipalID: r.PrincipalID, URL: r.Url, Host: mirrors.Host(r.Host),
		Username: r.Username, SSHHostKey: derefString(r.SshHostKey), CACertificate: derefString(r.CaCertificate),
		Visibility: mirrors.Visibility(r.Visibility), OnDrift: mirrors.OnDrift(r.OnDrift), State: mirrors.State(r.State),
		Sync: mirrors.Sync(r.Sync), SyncReason: derefString(r.SyncReason), Protection: mirrors.Protection(r.Protection),
		ProtectionReason: derefString(r.ProtectionReason), PublicationCleared: r.PublicationCleared, Version: r.Version, CreatedAt: r.CreatedAt,
		UpdatedAt: r.UpdatedAt}
	if r.GithubInstallationID != nil && r.GithubRepositoryID != nil {
		out.GitHubInstallationID, out.GitHubRepositoryID = *r.GithubInstallationID, *r.GithubRepositoryID
	}
	for to, from := range map[*uuid.UUID]*uuid.UUID{&out.SecretID: r.SecretID, &out.CreatedBy: r.CreatedBy, &out.UpdatedBy: r.UpdatedBy} {
		if from != nil {
			*to = *from
		}
	}
	for to, from := range map[*time.Time]*time.Time{&out.SyncedAt: r.SyncedAt, &out.CheckedAt: r.CheckedAt} {
		if from != nil {
			*to = *from
		}
	}
	return out
}

// nullableString is s, or nil for the empty string.
func nullableString(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// List lists the mirrors of the organization's repository, oldest first.
func (s *MirrorStore) List(ctx context.Context, orgID, repoID uuid.UUID) ([]mirrors.Mirror, error) {
	rows, err := s.db.In(orgID).Mirrors(ctx, orgID, repoID)
	if err != nil {
		return nil, fmt.Errorf("listing the mirrors: %w", err)
	}
	out := make([]mirrors.Mirror, 0, len(rows))
	for _, r := range rows {
		out = append(out, mirrorOf(queries.MirrorRow(r)))
	}
	return out, nil
}

// Get finds a mirror.
func (s *MirrorStore) Get(ctx context.Context, id uuid.UUID) (mirrors.Mirror, error) {
	r, err := s.db.Of(Mirrors, id).Mirror(ctx, id)
	if err != nil {
		return mirrors.Mirror{}, wrapMirror("reading the mirror", err)
	}
	return mirrorOf(r), nil
}

// Credential finds a secret of the organization's.
func (s *MirrorStore) Credential(ctx context.Context, orgID, secretID uuid.UUID) (mirrors.Credential, error) {
	r, err := s.db.In(orgID).MirrorCredential(ctx, secretID, orgID)
	if err != nil {
		return mirrors.Credential{}, wrapMirror("reading the secret", err)
	}
	out := mirrors.Credential{ID: r.ID}
	if r.RepoID != nil {
		out.RepoID = *r.RepoID
	}
	return out, nil
}

// grantReader gives the mirror's principal Secret reader on its secret.
func grantReader(ctx context.Context, q *queries.Queries, m mirrors.Mirror) error {
	if _, err := q.InsertGrant(ctx, queries.InsertGrantParams{
		PrincipalID: m.PrincipalID, RoleID: auth.RoleSecretReader, Scope: string(auth.ScopeSecret), ScopeID: &m.SecretID, Source: string(auth.SourceGrant),
	}); err != nil {
		return fmt.Errorf("granting the mirror its secret: %w", err)
	}
	return nil
}

// GitHubApp reads the installation's GitHub App, its secrets sealed: mirrors.ErrNoGitHubApp while it has none.
func (s *MirrorStore) GitHubApp(ctx context.Context) (mirrors.SealedGitHubApp, error) {
	row, err := s.db.Everywhere(installation).GitHubApp(ctx)
	if err != nil {
		return mirrors.SealedGitHubApp{}, wrap("reading the installation's GitHub App", err)
	}
	if row.GithubAppID == nil || row.GithubAppSlug == nil {
		return mirrors.SealedGitHubApp{}, mirrors.ErrNoGitHubApp
	}
	return mirrors.SealedGitHubApp{ID: *row.GithubAppID, Slug: *row.GithubAppSlug, ClientID: derefString(row.GithubAppClientID),
		SealedClientSecret: row.GithubAppClientSecret, SealedPrivateKey: row.GithubAppPrivateKey}, nil
}

// Policy reads what the installation allows of mirrors, from its settings.
func (s *MirrorStore) Policy(ctx context.Context) (mirrors.Policy, error) {
	row, err := s.db.Everywhere(installation).MirrorPolicy(ctx)
	if err != nil {
		return mirrors.Policy{}, wrap("reading what the installation allows of mirrors", err)
	}
	policy := mirrors.Policy{Forbidden: row.Mirrors == "forbidden", Hosts: row.MirrorHosts}
	if row.MirrorsPerRepository != nil {
		policy.MaxPerRepository = int(*row.MirrorsPerRepository)
	}
	return policy, nil
}

// Create writes the mirror with its principal, once its repository holds fewer than it may, and records the event.
func (s *MirrorStore) Create(ctx context.Context, actor uuid.UUID, m mirrors.Mirror, granted bool, limit int) (mirrors.Mirror, error) {
	var out mirrors.Mirror
	err := s.transact(ctx, s.db.In(m.OrgID), "creating the mirror", actor, func(ctx context.Context, q *queries.Queries) error {
		var err error
		if out, err = insertMirror(ctx, q, actor, m, limit); err != nil {
			return err
		}
		if granted {
			if err := grantReader(ctx, q, m); err != nil {
				return err
			}
		}
		return orgEvent(ctx, q, &m.OrgID, actor, "mirror.created", m.ID, map[string]any{"repo": m.RepoID, "url": m.URL, "secret": m.SecretID,
			"visibility": m.Visibility, "granted": granted})
	})
	return out, err
}

// CreateOnGitHub writes a GitHub mirror with its principal, once its repository holds fewer than it may, its
// organization linking the installation it pushes through unless it did already, and records the event.
func (s *MirrorStore) CreateOnGitHub(ctx context.Context, actor uuid.UUID, m mirrors.Mirror, installation mirrors.GitHubInstallation, limit int) (mirrors.Mirror, error) {
	var out mirrors.Mirror
	err := s.transact(ctx, s.db.In(m.OrgID), "creating the mirror", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := linkInstallation(ctx, q, actor, m.OrgID, installation); err != nil {
			return err
		}
		var err error
		if out, err = insertMirror(ctx, q, actor, m, limit); err != nil {
			return err
		}
		return orgEvent(ctx, q, &m.OrgID, actor, "mirror.created", m.ID, map[string]any{"repo": m.RepoID, "url": m.URL, "host": m.Host,
			"githubInstallation": installation.ID, "githubAccount": installation.Account.Login, "visibility": m.Visibility})
	})
	return out, err
}

// linkInstallation links the installation of the GitHub App to the organization, unless it did already, or refuses
// it with mirrors.ErrGitHubInstallationTaken when another organization did.
func linkInstallation(ctx context.Context, q *queries.Queries, actor, orgID uuid.UUID, installation mirrors.GitHubInstallation) error {
	if err := q.LinkGitHubInstallation(ctx, queries.LinkGitHubInstallationParams{ID: installation.ID, OrgID: orgID,
		AccountID: installation.Account.ID, AccountLogin: installation.Account.Login, AccountType: installation.Account.Type, ActorID: actor}); err != nil {
		return fmt.Errorf("linking the GitHub App's installation: %w", err)
	}
	linked, err := q.GitHubInstallationLinked(ctx, installation.ID, orgID)
	switch {
	case err != nil:
		return fmt.Errorf("reading the GitHub App's installation: %w", err)
	case !linked:
		return mirrors.ErrGitHubInstallationTaken
	}
	return nil
}

// insertMirror writes the mirror with its principal, once its repository, which it locks, holds fewer than limit.
func insertMirror(ctx context.Context, q *queries.Queries, actor uuid.UUID, m mirrors.Mirror, limit int) (mirrors.Mirror, error) {
	if _, err := q.LockMirroredRepository(ctx, m.RepoID, m.OrgID); err != nil {
		return mirrors.Mirror{}, wrapMirror("locking the repository", err)
	}
	mirrorCount, err := q.CountMirrors(ctx, m.RepoID)
	if err != nil {
		return mirrors.Mirror{}, fmt.Errorf("counting the repository's mirrors: %w", err)
	}
	if mirrorCount >= int64(limit) {
		return mirrors.Mirror{}, mirrors.ErrTooMany
	}
	params := queries.InsertMirrorParams{ID: m.ID, OrgID: m.OrgID, RepoID: m.RepoID, PrincipalID: m.PrincipalID, Url: m.URL,
		Host: string(m.Host), Username: m.Username, SecretID: nullable(m.SecretID), SshHostKey: nullableString(m.SSHHostKey),
		CaCertificate: nullableString(m.CACertificate), Visibility: string(m.Visibility), OnDrift: string(m.OnDrift),
		ActorID: actor, DisplayName: mirrors.Name(m.URL)}
	if m.Host == mirrors.HostGitHub {
		params.GithubInstallationID, params.GithubRepositoryID = &m.GitHubInstallationID, &m.GitHubRepositoryID
	}
	r, err := q.InsertMirror(ctx, params)
	if err != nil {
		return mirrors.Mirror{}, wrapMirror("inserting the mirror", err)
	}
	return mirrorOf(queries.MirrorRow(r)), nil
}

// currentMirror locks the mirror and checks it is at version (any with AnyVersion).
func currentMirror(ctx context.Context, q *queries.Queries, id uuid.UUID, version int64) (mirrors.Mirror, error) {
	r, err := q.MirrorForUpdate(ctx, id)
	if err != nil {
		return mirrors.Mirror{}, wrapMirror("locking the mirror", err)
	}
	if version != mirrors.AnyVersion && r.Version != version {
		return mirrors.Mirror{}, mirrors.ErrChanged
	}
	return mirrorOf(queries.MirrorRow(r)), nil
}

// Change writes what m sets of the mirror, if it is still at version, and with a new aim takes its principal's grants
// and, with GrantMade, grants it its secret.
func (s *MirrorStore) Change(ctx context.Context, actor uuid.UUID, version int64, m mirrors.Mirror, grant mirrors.Grant) (mirrors.Mirror, error) {
	var out mirrors.Mirror
	err := s.transact(ctx, s.db.Of(Mirrors, m.ID), "changing the mirror", actor, func(ctx context.Context, q *queries.Queries) error {
		before, err := currentMirror(ctx, q, m.ID, version)
		if err != nil {
			return err
		}
		r, err := q.ChangeMirror(ctx, queries.ChangeMirrorParams{ID: m.ID, Url: m.URL, Username: m.Username, SecretID: nullable(m.SecretID),
			SshHostKey: nullableString(m.SSHHostKey), CaCertificate: nullableString(m.CACertificate), Visibility: string(m.Visibility),
			OnDrift: string(m.OnDrift), State: string(m.State), Stale: grant != mirrors.GrantKept, ActorID: actor})
		if err != nil {
			return wrapMirror("updating the mirror", err)
		}
		out = mirrorOf(queries.MirrorRow(r))
		if err := aim(ctx, q, before, out, grant); err != nil {
			return err
		}
		return orgEvent(ctx, q, &before.OrgID, actor, "mirror.changed", m.ID, map[string]any{"repo": before.RepoID, "url": m.URL,
			"secret": nullable(m.SecretID), "visibility": m.Visibility, "state": m.State, "onDrift": m.OnDrift, "granted": grant == mirrors.GrantMade})
	})
	return out, err
}

// aim names the principal of a mirror whose remote changed after it, and with a grant other than GrantKept takes the
// principal's grants on secrets, then with GrantMade grants it its secret.
func aim(ctx context.Context, q *queries.Queries, before, after mirrors.Mirror, grant mirrors.Grant) error {
	if before.URL != after.URL {
		if err := q.NameMirrorPrincipal(ctx, mirrors.Name(after.URL), after.PrincipalID); err != nil {
			return fmt.Errorf("naming the mirror's principal: %w", err)
		}
	}
	if grant == mirrors.GrantKept {
		return nil
	}
	if _, err := q.DeleteMirrorGrants(ctx, after.PrincipalID); err != nil {
		return fmt.Errorf("taking the mirror's grants: %w", err)
	}
	if grant == mirrors.GrantMade {
		return grantReader(ctx, q, after)
	}
	return nil
}

// Delete deletes the mirror, and with it its principal and the grants it holds, if it is still at version.
func (s *MirrorStore) Delete(ctx context.Context, actor uuid.UUID, id uuid.UUID, version int64) error {
	return s.transact(ctx, s.db.Of(Mirrors, id), "deleting the mirror", actor, func(ctx context.Context, q *queries.Queries) error {
		before, err := currentMirror(ctx, q, id, version)
		if err != nil {
			return err
		}
		if err := q.DeleteMirror(ctx, id); err != nil {
			return fmt.Errorf("deleting the mirror: %w", err)
		}
		return orgEvent(ctx, q, &before.OrgID, actor, "mirror.deleted", id, map[string]any{"repo": before.RepoID, "url": before.URL})
	})
}

// MarkDeleting turns the mirror deleting, due at once for the mirror worker, if it is still at version; the event says
// the mirror is deleted, as Delete's does, since it syncs no more.
func (s *MirrorStore) MarkDeleting(ctx context.Context, actor uuid.UUID, id uuid.UUID, version int64) error {
	return s.transact(ctx, s.db.Of(Mirrors, id), "marking the mirror deleting", actor, func(ctx context.Context, q *queries.Queries) error {
		before, err := currentMirror(ctx, q, id, version)
		if err != nil {
			return err
		}
		if err := q.MarkMirrorDeleting(ctx, actor, id); err != nil {
			return fmt.Errorf("marking the mirror deleting: %w", err)
		}
		return orgEvent(ctx, q, &before.OrgID, actor, "mirror.deleted", id, map[string]any{"repo": before.RepoID, "url": before.URL})
	})
}

// Claim claims the active mirror that has been due longest and that no worker holds, for lease (mirrors.SyncStore).
func (s *MirrorStore) Claim(ctx context.Context, lease time.Duration) (mirrors.Claimed, bool, error) {
	var claimed mirrors.Claimed
	found := false
	err := s.db.Everywhere(mirrorQueue).Transact(ctx, "claiming a mirror", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		r, err := q.ClaimMirror(ctx, lease.Seconds())
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("claiming a mirror: %w", err)
		}
		claimed, found = mirrors.Claimed{Mirror: mirrorOf(queries.MirrorRow{ID: r.ID, OrgID: r.OrgID, RepoID: r.RepoID, PrincipalID: r.PrincipalID,
			Url: r.Url, Host: r.Host, Username: r.Username, SecretID: r.SecretID, SshHostKey: r.SshHostKey, CaCertificate: r.CaCertificate,
			Visibility: r.Visibility, OnDrift: r.OnDrift, State: r.State, Sync: r.Sync, SyncReason: r.SyncReason, SyncedAt: r.SyncedAt,
			Protection: r.Protection, ProtectionReason: r.ProtectionReason, CheckedAt: r.CheckedAt, GithubInstallationID: r.GithubInstallationID,
			GithubRepositoryID: r.GithubRepositoryID, Version: r.Version, CreatedBy: r.CreatedBy,
			CreatedAt: r.CreatedAt, UpdatedBy: r.UpdatedBy, UpdatedAt: r.UpdatedAt, PublicationCleared: r.PublicationCleared}),
			Generation: r.WantedGeneration, SyncedGeneration: r.SyncedGeneration, Attempts: int(r.Attempts), LeaseUntil: derefTime(r.LeaseUntil),
			ConfirmedPlanID: derefString(r.ConfirmedPlanID), Trigger: mirrors.Trigger(r.DueTrigger), OrgSlug: r.OrgSlug, RepoSlug: r.RepoSlug,
			RepoDeleting: r.RepoDeleting}, true
		if r.RemoteRefs != nil {
			if err := json.Unmarshal(r.RemoteRefs, &claimed.RemoteRefs); err != nil {
				return fmt.Errorf("decoding what the remote of mirror %s held: %w", r.ID, err)
			}
		}
		return nil
	})
	return claimed, found, err
}

// derefTime is *t, or the zero time for nil.
func derefTime(t *time.Time) time.Time {
	if t == nil {
		return time.Time{}
	}
	return *t
}

// Finish records how the sync of a claimed mirror ended, if its claim still holds, with its place in the mirror's
// history and its events, or deletes a mirror being deleted that may go (mirrors.SyncStore).
func (s *MirrorStore) Finish(ctx context.Context, c mirrors.Claimed, o mirrors.Outcome) (bool, error) {
	if o.Removed {
		return s.remove(ctx, c, o)
	}
	held := false
	err := s.db.Of(Mirrors, c.ID).Transact(ctx, "recording a mirror's sync", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		params := queries.FinishMirrorParams{ID: c.ID, LeaseUntil: &c.LeaseUntil, Synced: o.Synced, Checked: o.Checked, Generation: c.Generation,
			Reason: nullableString(o.Reason), Waiting: o.Waiting, Paused: o.Paused, Protection: nullableString(string(o.Protection)),
			ProtectionReason: nullableString(o.ProtectionReason), ClaimedDeleting: c.State == mirrors.StateDeleting}
		if !o.DueAt.IsZero() {
			params.DueAt = &o.DueAt
		}
		var err error
		if o.Waiting {
			if params.Plan, err = json.Marshal(planCommands(o.Plan)); err != nil {
				return fmt.Errorf("encoding the mirror's plan: %w", err)
			}
			params.PlanID = nullableString(mirrors.PlanID(o.Plan))
		}
		if o.RemoteRefs != nil {
			if params.RemoteRefs, err = json.Marshal(o.RemoteRefs); err != nil {
				return fmt.Errorf("encoding what the remote holds: %w", err)
			}
		}
		rowCount, err := q.FinishMirror(ctx, params)
		if err != nil {
			return fmt.Errorf("recording the sync: %w", err)
		}
		if held = rowCount > 0; !held || !o.Recorded() {
			return nil
		}
		if err := keepSync(ctx, q, c, o); err != nil {
			return err
		}
		return syncEvents(ctx, q, c, o)
	})
	return held, err
}

// remove deletes a mirror being deleted, if its claim still holds, now that its remote is let go, with the event that
// says how, as the mirror's own principal: whether the remote was released, or archived, and if not, why it keeps what
// the mirror applied.
func (s *MirrorStore) remove(ctx context.Context, c mirrors.Claimed, o mirrors.Outcome) (bool, error) {
	held := false
	err := s.db.Of(Mirrors, c.ID).Transact(ctx, "removing a deleted mirror", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		rowCount, err := q.RemoveMirror(ctx, c.ID, &c.LeaseUntil)
		if err != nil {
			return fmt.Errorf("deleting the mirror: %w", err)
		}
		if held = rowCount > 0; !held {
			return nil
		}
		details := map[string]any{"repo": c.RepoID, "url": c.URL, "released": o.Reason == "", "archived": o.Reason == "" && c.RepoDeleting}
		if o.Reason != "" {
			details["reason"] = o.Reason
		}
		return orgEvent(ctx, q, &c.OrgID, c.PrincipalID, "mirror.removed", c.ID, details)
	})
	return held, err
}

// keptDrift is a drift as column drift of mirror_syncs and the events keep it.
type keptDrift struct {
	Ref      string `json:"ref"`
	Expected string `json:"expected"`
	Found    string `json:"found"`
}

// keptDrifts is drift as column drift keeps it.
func keptDrifts(drift []mirrors.Drift) []keptDrift {
	out := make([]keptDrift, 0, len(drift))
	for _, d := range drift {
		out = append(out, keptDrift(d))
	}
	return out
}

// keepSync adds the sync of c that ended as o to the mirror's history, and drops what the history keeps no longer.
func keepSync(ctx context.Context, q *queries.Queries, c mirrors.Claimed, o mirrors.Outcome) error {
	drift, err := json.Marshal(keptDrifts(o.Drift))
	if err != nil {
		return fmt.Errorf("encoding the sync's drift: %w", err)
	}
	createdCount, movedCount, deletedCount := o.Counts()
	if err := q.InsertMirrorSync(ctx, queries.InsertMirrorSyncParams{OrgID: c.OrgID, MirrorID: c.ID, Trigger: string(c.Trigger),
		Generation: c.Generation, StartedAt: o.StartedAt, CreatedCount: int32(createdCount), MovedCount: int32(movedCount), //nolint:gosec // a remote's refs are far fewer
		DeletedCount: int32(deletedCount), Drift: drift, Result: string(o.Result()), Reason: nullableString(o.Reason)}); err != nil { //nolint:gosec // as above
		return fmt.Errorf("keeping the sync in the mirror's history: %w", err)
	}
	if err := q.DeleteOldMirrorSyncs(ctx, c.ID, o.StartedAt.Add(-mirrors.HistoryTTL)); err != nil {
		return fmt.Errorf("dropping the mirror's old history: %w", err)
	}
	return nil
}

// maxEventDrift is how many drifted refs an event names; the mirror's history keeps them all.
const maxEventDrift = 20

// syncEvents records what the sync of c that ended as o tells the organization, as the mirror's own principal: that it
// pushed, what it found that someone else wrote, and that the mirror began to fail, or paused, but while it is being
// deleted.
func syncEvents(ctx context.Context, q *queries.Queries, c mirrors.Claimed, o mirrors.Outcome) error {
	if o.Synced && len(o.Pushed) > 0 {
		createdCount, movedCount, deletedCount := o.Counts()
		if err := orgEvent(ctx, q, &c.OrgID, c.PrincipalID, "mirror.synced", c.ID, map[string]any{"repo": c.RepoID, "url": c.URL,
			"trigger": c.Trigger, "createdCount": createdCount, "movedCount": movedCount, "deletedCount": deletedCount}); err != nil {
			return err
		}
	}
	if len(o.Drift) > 0 {
		if err := orgEvent(ctx, q, &c.OrgID, c.PrincipalID, "mirror.drifted", c.ID, map[string]any{"repo": c.RepoID, "url": c.URL,
			"refs": keptDrifts(o.Drift[:min(len(o.Drift), maxEventDrift)]), "refCount": len(o.Drift), "repaired": o.Synced, "paused": o.Waiting}); err != nil {
			return err
		}
	}
	if !o.Synced && !o.Waiting && (c.Attempts == 0 || o.Paused) && c.State != mirrors.StateDeleting {
		return orgEvent(ctx, q, &c.OrgID, c.PrincipalID, "mirror.failed", c.ID, map[string]any{"repo": c.RepoID, "url": c.URL, "reason": o.Reason})
	}
	return nil
}

// Transact runs fn in one transaction that acts for actor, which the writes of the stores it calls with its context
// join (mirrors.Store).
func (s *MirrorStore) Transact(ctx context.Context, actor uuid.UUID, fn func(ctx context.Context) error) error {
	return s.db.Deferred().Transact(ctx, "saving the mirror", actor, func(ctx context.Context, _ *queries.Queries) error { return fn(ctx) })
}

// StartPublicationChecks starts a publication check of each repository whose public mirror waits for one that nothing
// started, in every organization, reading what a check of a repository reads, and answers how many it started
// (mirrors.Store).
func (s *MirrorStore) StartPublicationChecks(ctx context.Context) (int64, error) {
	startedCount, err := s.db.Everywhere(maintenance).StartPublicationChecks(ctx, sourceNames(publication.RepositorySources))
	if err != nil {
		return 0, fmt.Errorf("inserting the checks: %w", err)
	}
	return startedCount, nil
}

// Syncs lists the mirror's history, the newest sync first, from before, at most limit.
func (s *MirrorStore) Syncs(ctx context.Context, id uuid.UUID, before mirrors.SyncCursor, limit int) ([]mirrors.PastSync, error) {
	params := queries.MirrorSyncsParams{MirrorID: id, BeforeID: before.ID, RowLimit: int32(limit)} //nolint:gosec // a page's size
	if !before.FinishedAt.IsZero() {
		params.BeforeAt = &before.FinishedAt
	}
	rows, err := s.db.Of(Mirrors, id).MirrorSyncs(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("listing the syncs of mirror %s: %w", id, err)
	}
	out := make([]mirrors.PastSync, 0, len(rows))
	for _, r := range rows {
		var drift []keptDrift
		if err := json.Unmarshal(r.Drift, &drift); err != nil {
			return nil, fmt.Errorf("decoding the drift of sync %s: %w", r.ID, err)
		}
		past := mirrors.PastSync{ID: r.ID, Trigger: mirrors.Trigger(r.Trigger), Generation: r.Generation, StartedAt: r.StartedAt,
			FinishedAt: r.FinishedAt, CreatedCount: int(r.CreatedCount), MovedCount: int(r.MovedCount), DeletedCount: int(r.DeletedCount),
			Result: mirrors.Result(r.Result), Reason: derefString(r.Reason)}
		for _, d := range drift {
			past.Drift = append(past.Drift, mirrors.Drift(d))
		}
		out = append(out, past)
	}
	return out, nil
}

// planCommand is a command of a mirror's plan as column plan keeps it.
type planCommand struct {
	Ref string `json:"ref"`
	Old string `json:"old"`
	New string `json:"new"`
}

// planCommands is commands as column plan keeps them.
func planCommands(commands []mirrors.Command) []planCommand {
	out := make([]planCommand, 0, len(commands))
	for _, c := range commands {
		out = append(out, planCommand(c))
	}
	return out
}

// Plan reads the plan the mirror waits on, empty for one that waits for none.
func (s *MirrorStore) Plan(ctx context.Context, id uuid.UUID) (mirrors.AwaitedPlan, error) {
	var plan mirrors.AwaitedPlan
	err := s.db.Of(Mirrors, id).Transact(ctx, "reading the mirror's plan", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		r, err := q.MirrorPlan(ctx, id)
		if err != nil {
			return wrapMirror("reading the mirror's plan", err)
		}
		if r.PlanID == nil {
			return nil
		}
		var kept []planCommand
		if err := json.Unmarshal(r.Plan, &kept); err != nil {
			return fmt.Errorf("decoding the plan of mirror %s: %w", id, err)
		}
		plan = mirrors.AwaitedPlan{ID: *r.PlanID, CheckedAt: derefTime(r.CheckedAt)}
		for _, c := range kept {
			plan.Commands = append(plan.Commands, mirrors.Command(c))
		}
		return nil
	})
	return plan, err
}

// Sync makes the mirror due at once, and a waiting one active with planID confirmed.
func (s *MirrorStore) Sync(ctx context.Context, actor uuid.UUID, id uuid.UUID, planID string) (mirrors.Mirror, error) {
	var out mirrors.Mirror
	err := s.transact(ctx, s.db.Of(Mirrors, id), "making the mirror due", actor, func(ctx context.Context, q *queries.Queries) error {
		before, err := currentMirror(ctx, q, id, mirrors.AnyVersion)
		if err != nil {
			return err
		}
		r, err := q.SyncMirror(ctx, actor, id, nullableString(planID))
		switch {
		case errors.Is(err, pgx.ErrNoRows) && before.State == mirrors.StatePaused:
			return mirrors.ErrPaused
		case errors.Is(err, pgx.ErrNoRows):
			return mirrors.ErrPlanChanged
		case err != nil:
			return fmt.Errorf("making the mirror due: %w", err)
		}
		out = mirrorOf(queries.MirrorRow(r))
		return orgEvent(ctx, q, &before.OrgID, actor, "mirror.sync_requested", id, map[string]any{"repo": before.RepoID, "url": before.URL,
			"confirmed": before.State == mirrors.StateWaiting})
	})
	return out, err
}

// Standings counts every organization's mirrors by where they stand and by their remotes' protection, with the lag of
// the active one furthest behind its repository, among those that sync: what the mirror worker's metrics report.
func (s *MirrorStore) Standings(ctx context.Context) (mirrors.Standings, error) {
	everywhere := s.db.Everywhere(mirrorStandings)
	rows, err := everywhere.MirrorStandings(ctx)
	if err != nil {
		return mirrors.Standings{}, fmt.Errorf("counting the mirrors: %w", err)
	}
	protections, err := everywhere.MirrorProtections(ctx)
	if err != nil {
		return mirrors.Standings{}, fmt.Errorf("counting the mirrors by their protection: %w", err)
	}
	out := mirrors.Standings{MirrorCounts: map[mirrors.Standing]int64{}, ProtectionCounts: map[mirrors.Protection]int64{}}
	for _, r := range protections {
		out.ProtectionCounts[mirrors.Protection(r.Protection)] = r.MirrorCount
	}
	for _, r := range rows {
		standing := mirrors.Standing(r.Standing)
		out.MirrorCounts[standing] = r.MirrorCount
		if lag := time.Duration(r.LagSeconds * float64(time.Second)); standing != mirrors.StandingWaiting && standing != mirrors.StandingPaused &&
			standing != mirrors.StandingDeleting && standing != mirrors.StandingChecking {
			out.Lag = max(out.Lag, lag)
		}
	}
	return out, nil
}
