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
	"cobranch.dev/internal/services/publication"
)

// PublicationStore keeps the publication checks and their findings (db/migrations/00088_publication_checks.sql,
// 00097_publication_rows.sql, 00098_publication_gate.sql), and reads the repositories' and organizations' rows they
// scan: publication.Store, publication.ScanStore and publication.Records on PostgreSQL.
type PublicationStore struct {
	db *DB
}

// NewPublicationStore returns the publication checks' store on pool's database.
func NewPublicationStore(pool *pgxpool.Pool) *PublicationStore {
	return &PublicationStore{db: newDB(pool)}
}

var (
	_ publication.Store     = (*PublicationStore)(nil)
	_ publication.ScanStore = (*PublicationStore)(nil)
)

// wrapCheck returns publication.ErrNotFound for a query that found no row, and err in what's context otherwise.
func wrapCheck(what string, err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return publication.ErrNotFound
	}
	return fmt.Errorf("%s: %w", what, err)
}

// checkOf is the domain's view of a publication_checks row, which every query reading one answers in the same columns.
func checkOf(r queries.PublicationCheckRow) (publication.Check, error) {
	c := publication.Check{ID: r.ID, OrgID: r.OrgID, State: publication.State(r.State), Reason: derefString(r.Reason),
		FileCount: int(r.FileCount), SkippedFileCount: int(r.SkippedFileCount), CommitCount: int(r.CommitCount), TagCount: int(r.TagCount),
		SearchedSecretCount: int(r.SearchedSecretCount), UnsearchedSecretCount: int(r.UnsearchedSecretCount), FindingCount: int(r.FindingCount),
		OpenFindingCount: int(r.OpenFindingCount), Truncated: r.Truncated, CreatedAt: r.CreatedAt, StartedAt: derefTime(r.StartedAt),
		FinishedAt: derefTime(r.FinishedAt), ScannedAt: derefTime(r.ScannedAt), ReaderVersion: int(r.ReaderVersion), Stale: r.Stale, Version: r.Version,
		RowCounts: publication.RowCounts{AnnotationCount: int(r.AnnotationCount), RunCount: int(r.RunCount), LogCount: int(r.LogCount),
			SkippedLogCount: int(r.SkippedLogCount), IssueCount: int(r.IssueCount), LabelCount: int(r.LabelCount), CommentCount: int(r.CommentCount),
			ReviewCount: int(r.ReviewCount), DeliveryCount: int(r.DeliveryCount), EnvironmentCount: int(r.EnvironmentCount),
			ArtifactCount: int(r.ArtifactCount)}}
	for to, from := range map[*uuid.UUID]*uuid.UUID{&c.RepoID: r.RepoID, &c.CreatedBy: r.CreatedBy} {
		if from != nil {
			*to = *from
		}
	}
	for _, source := range r.Sources {
		c.Sources = append(c.Sources, publication.Source(source))
	}
	if r.Refs != nil {
		if err := json.Unmarshal(r.Refs, &c.Refs); err != nil {
			return publication.Check{}, fmt.Errorf("decoding the refs check %s scanned: %w", r.ID, err)
		}
	}
	return c, nil
}

// sourceNames are sources as a publication_checks row names them.
func sourceNames(sources []publication.Source) []string {
	names := make([]string, 0, len(sources))
	for _, source := range sources {
		names = append(names, string(source))
	}
	return names
}

// findingOf is the domain's view of a publication_findings row.
func findingOf(r queries.PublicationFindingRow) publication.Finding {
	f := publication.Finding{ID: r.ID, CheckID: r.CheckID, Kind: publication.FindingKind(r.Kind), Rule: derefString(r.Rule), SecretName: r.SecretName,
		Object: publication.ObjectKind(r.ObjectKind), ObjectSHA: derefString(r.ObjectSha), CommitSHA: derefString(r.CommitSha), Path: derefString(r.Path),
		Field: derefString(r.Field), OccurrenceCount: int(r.OccurrenceCount), Decision: publication.Decision(derefString(r.Decision)),
		DecidedAt: derefTime(r.DecidedAt), Version: r.Version}
	if r.ObjectNumber != nil {
		f.ObjectNumber = *r.ObjectNumber
	}
	for to, from := range map[*uuid.UUID]*uuid.UUID{&f.SecretID: r.SecretID, &f.DecidedBy: r.DecidedBy, &f.ObjectID: r.ObjectID} {
		if from != nil {
			*to = *from
		}
	}
	if r.Line != nil {
		f.Line = int(*r.Line)
	}
	return f
}

// Create writes the check, pending and due at once, and records the event, unless its repository, or its organization
// for a check of its own content, has an unfinished check, which it answers instead.
func (s *PublicationStore) Create(ctx context.Context, actor uuid.UUID, c publication.Check) (publication.Check, bool, error) {
	var out publication.Check
	created := false
	err := s.db.In(c.OrgID).Transact(ctx, "starting the check", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := lockChecked(ctx, q, c.OrgID, c.RepoID); err != nil {
			return err
		}
		unfinished, err := q.UnfinishedPublicationCheck(ctx, c.OrgID, nullable(c.RepoID))
		switch {
		case err == nil:
			out, err = checkOf(queries.PublicationCheckRow(unfinished))
			return err
		case !errors.Is(err, pgx.ErrNoRows):
			return fmt.Errorf("finding the unfinished check: %w", err)
		}
		sources := sourceNames(c.Sources)
		r, err := q.InsertPublicationCheck(ctx, queries.InsertPublicationCheckParams{ID: c.ID, OrgID: c.OrgID, RepoID: nullable(c.RepoID), Sources: sources,
			ActorID: actor})
		if err != nil {
			return fmt.Errorf("inserting the check: %w", err)
		}
		if out, err = checkOf(queries.PublicationCheckRow(r)); err != nil {
			return err
		}
		created = true
		return orgEvent(ctx, q, &c.OrgID, actor, "publication_check.started", c.ID, map[string]any{"repo": nullable(c.RepoID), "sources": sources})
	})
	return out, created, err
}

// lockChecked locks what a check reads, the repository or the organization with the zero repoID, to the end of the
// transaction, so that two checks of it started at once are made one after the other: publication.ErrNotFound when
// the repository isn't the organization's.
func lockChecked(ctx context.Context, q *queries.Queries, orgID, repoID uuid.UUID) error {
	if repoID == uuid.Nil {
		if _, err := q.LockCheckedOrganization(ctx, orgID); err != nil {
			return wrapCheck("locking the organization", err)
		}
		return nil
	}
	if _, err := q.LockCheckedRepository(ctx, repoID, orgID); err != nil {
		return wrapCheck("locking the repository", err)
	}
	return nil
}

// List lists the repository's checks, or the organization's own with the zero repoID, the newest first, from before,
// at most limit.
func (s *PublicationStore) List(ctx context.Context, orgID, repoID uuid.UUID, before publication.Cursor, limit int) ([]publication.Check, error) {
	params := queries.PublicationChecksParams{OrgID: orgID, RepoID: nullable(repoID), BeforeID: before.ID, RowLimit: int32(limit)} //nolint:gosec // a page's size
	if !before.CreatedAt.IsZero() {
		params.BeforeAt = &before.CreatedAt
	}
	rows, err := s.db.In(orgID).PublicationChecks(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("listing the checks: %w", err)
	}
	out := make([]publication.Check, 0, len(rows))
	for _, r := range rows {
		c, err := checkOf(queries.PublicationCheckRow(r))
		if err != nil {
			return nil, err
		}
		out = append(out, c)
	}
	return out, nil
}

// Get finds a check.
func (s *PublicationStore) Get(ctx context.Context, id uuid.UUID) (publication.Check, error) {
	r, err := s.db.Of(PublicationChecks, id).PublicationCheck(ctx, id)
	if err != nil {
		return publication.Check{}, wrapCheck("reading the check", err)
	}
	return checkOf(r)
}

// Findings lists the check's findings, in the order it found them.
func (s *PublicationStore) Findings(ctx context.Context, checkID uuid.UUID) ([]publication.Finding, error) {
	rows, err := s.db.Of(PublicationChecks, checkID).PublicationFindings(ctx, checkID)
	if err != nil {
		return nil, fmt.Errorf("listing the findings of check %s: %w", checkID, err)
	}
	out := make([]publication.Finding, 0, len(rows))
	for _, r := range rows {
		out = append(out, findingOf(queries.PublicationFindingRow(r)))
	}
	return out, nil
}

// Finding finds a finding.
func (s *PublicationStore) Finding(ctx context.Context, id uuid.UUID) (publication.Finding, error) {
	r, err := s.db.Of(PublicationFindings, id).PublicationFinding(ctx, id)
	if err != nil {
		return publication.Finding{}, wrapCheck("reading the finding", err)
	}
	return findingOf(r), nil
}

// Decide records the decision on the finding, if it is still at version, and the event.
func (s *PublicationStore) Decide(ctx context.Context, actor uuid.UUID, id uuid.UUID, version int64, d publication.Decision) (publication.Finding, error) {
	var out publication.Finding
	err := s.db.Of(PublicationFindings, id).Transact(ctx, "deciding the finding", actor, func(ctx context.Context, q *queries.Queries) error {
		current, err := q.PublicationFindingVersion(ctx, id)
		if err != nil {
			return wrapCheck("locking the finding", err)
		}
		if version != publication.AnyVersion && current.Version != version {
			return publication.ErrChanged
		}
		if err := q.DecidePublicationFinding(ctx, nullableString(string(d)), actor, id); err != nil {
			return fmt.Errorf("recording the decision: %w", err)
		}
		r, err := q.PublicationFinding(ctx, id)
		if err != nil {
			return fmt.Errorf("reading the finding: %w", err)
		}
		out = findingOf(r)
		return orgEvent(ctx, q, &current.OrgID, actor, "publication_finding.decided", id, map[string]any{"repo": current.RepoID,
			"check": current.CheckID, "decision": d})
	})
	return out, err
}

// Claim claims the check that has been due longest and that no worker holds, for lease (publication.ScanStore).
func (s *PublicationStore) Claim(ctx context.Context, lease time.Duration) (publication.Claimed, bool, error) {
	var claimed publication.Claimed
	found := false
	err := s.db.Everywhere(publicationQueue).Transact(ctx, "claiming a check", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		r, err := q.ClaimPublicationCheck(ctx, lease.Seconds())
		if errors.Is(err, pgx.ErrNoRows) {
			return nil
		}
		if err != nil {
			return fmt.Errorf("claiming a check: %w", err)
		}
		c, err := checkOf(queries.PublicationCheckRow{ID: r.ID, OrgID: r.OrgID, RepoID: r.RepoID, State: r.State, Reason: r.Reason, Sources: r.Sources,
			Refs: r.Refs, FileCount: r.FileCount, SkippedFileCount: r.SkippedFileCount, CommitCount: r.CommitCount, TagCount: r.TagCount,
			SearchedSecretCount: r.SearchedSecretCount, UnsearchedSecretCount: r.UnsearchedSecretCount, AnnotationCount: r.AnnotationCount,
			RunCount: r.RunCount, LogCount: r.LogCount, SkippedLogCount: r.SkippedLogCount, IssueCount: r.IssueCount, LabelCount: r.LabelCount,
			CommentCount: r.CommentCount, ReviewCount: r.ReviewCount, DeliveryCount: r.DeliveryCount, EnvironmentCount: r.EnvironmentCount,
			ArtifactCount: r.ArtifactCount, ReaderVersion: r.ReaderVersion, ScannedAt: r.ScannedAt, Truncated: r.Truncated, CreatedBy: r.CreatedBy, CreatedAt: r.CreatedAt, StartedAt: r.StartedAt,
			FinishedAt: r.FinishedAt, Version: r.Version})
		if err != nil {
			return err
		}
		claimed, found = publication.Claimed{Check: c, Attempts: int(r.Attempts), LeaseUntil: derefTime(r.LeaseUntil)}, true
		return nil
	})
	return claimed, found, err
}

// Finish records how the scan of a claimed check ended, with the findings of one that ended, if its claim still holds.
func (s *PublicationStore) Finish(ctx context.Context, c publication.Claimed, r publication.Result) (bool, error) {
	held := false
	err := s.db.Of(PublicationChecks, c.ID).Transact(ctx, "recording a check's scan", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		params := queries.FinishPublicationCheckParams{ID: c.ID, LeaseUntil: &c.LeaseUntil, State: string(r.State), Reason: nullableString(r.Reason),
			FileCount: int32(r.FileCount), SkippedFileCount: int32(r.SkippedFileCount), CommitCount: int32(r.CommitCount), //nolint:gosec // a repository's objects are far fewer
			TagCount: int32(r.TagCount), SearchedSecretCount: int32(r.SearchedSecretCount), UnsearchedSecretCount: int32(r.UnsearchedSecretCount), //nolint:gosec // as above
			ReaderVersion: int32(r.ReaderVersion), Truncated: r.Truncated} //nolint:gosec // a version counted by hand
		setRowCounts(&params, r.RowCounts)
		if !r.DueAt.IsZero() {
			params.DueAt = &r.DueAt
		}
		if !r.ScannedAt.IsZero() {
			params.ScannedAt = &r.ScannedAt
		}
		if len(r.Sources) > 0 {
			params.Sources = sourceNames(r.Sources)
		}
		if r.State == publication.StateDone {
			var err error
			if params.Refs, err = json.Marshal(r.Refs); err != nil {
				return fmt.Errorf("encoding the refs the check scanned: %w", err)
			}
		}
		rowCount, err := q.FinishPublicationCheck(ctx, params)
		if err != nil {
			return fmt.Errorf("recording the scan: %w", err)
		}
		if held = rowCount > 0; !held || r.State != publication.StateDone || len(r.Findings) == 0 {
			return nil
		}
		return insertFindings(ctx, q, c, r.Findings)
	})
	return held, err
}

// setRowCounts sets what a scan read beyond the history among params.
func setRowCounts(params *queries.FinishPublicationCheckParams, c publication.RowCounts) {
	for to, from := range map[*int32]int{&params.AnnotationCount: c.AnnotationCount, &params.RunCount: c.RunCount, &params.LogCount: c.LogCount,
		&params.SkippedLogCount: c.SkippedLogCount, &params.IssueCount: c.IssueCount, &params.LabelCount: c.LabelCount,
		&params.CommentCount: c.CommentCount, &params.ReviewCount: c.ReviewCount, &params.DeliveryCount: c.DeliveryCount,
		&params.EnvironmentCount: c.EnvironmentCount, &params.ArtifactCount: c.ArtifactCount} {
		*to = int32(from) //nolint:gosec // a repository's rows of one kind, far fewer than 2^31
	}
}

// insertFindings writes the findings of c's scan, in one statement.
func insertFindings(ctx context.Context, q *queries.Queries, c publication.Claimed, findings []publication.Finding) error {
	params := queries.InsertPublicationFindingsParams{OrgID: c.OrgID, CheckID: c.ID}
	for _, f := range findings {
		secretID, objectID := "", ""
		if f.SecretID != uuid.Nil {
			secretID = f.SecretID.String()
		}
		if f.ObjectID != uuid.Nil {
			objectID = f.ObjectID.String()
		}
		params.Ids = append(params.Ids, f.ID)
		params.Kinds = append(params.Kinds, string(f.Kind))
		params.Rules = append(params.Rules, f.Rule)
		params.SecretIds = append(params.SecretIds, secretID)
		params.SecretNames = append(params.SecretNames, f.SecretName)
		params.ObjectKinds = append(params.ObjectKinds, string(f.Object))
		params.ObjectShas = append(params.ObjectShas, f.ObjectSHA)
		params.ObjectIds = append(params.ObjectIds, objectID)
		params.ObjectNumbers = append(params.ObjectNumbers, f.ObjectNumber)
		params.CommitShas = append(params.CommitShas, f.CommitSHA)
		params.Paths = append(params.Paths, f.Path)
		params.Fields = append(params.Fields, f.Field)
		params.Lines = append(params.Lines, int32(f.Line))                                  //nolint:gosec // a line of a file of at most 16 MiB
		params.OccurrenceCounts = append(params.OccurrenceCounts, int32(f.OccurrenceCount)) //nolint:gosec // versions of one file
	}
	if err := q.InsertPublicationFindings(ctx, params); err != nil {
		return fmt.Errorf("writing the check's %d findings: %w", len(findings), err)
	}
	return nil
}
