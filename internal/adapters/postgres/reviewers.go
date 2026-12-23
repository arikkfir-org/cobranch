package postgres

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/reviewers"
)

// ReviewerStore keeps the organizations' reviewers (db/migrations/00115_org_reviewers.sql) and reads the reviewers a
// repository's main /cobranch.yaml declares: reviewers.Store on PostgreSQL.
type ReviewerStore struct {
	db *DB
}

// NewReviewerStore returns the reviewers' store on pool's database.
func NewReviewerStore(pool *pgxpool.Pool) *ReviewerStore {
	return &ReviewerStore{db: newDB(pool)}
}

var _ reviewers.Store = (*ReviewerStore)(nil)

// wrapReviewer returns reviewers.ErrNotFound for a query that found no row, and err in what's context otherwise.
func wrapReviewer(what string, err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return reviewers.ErrNotFound
	}
	return fmt.Errorf("%s: %w", what, err)
}

// orgReviewerOf is the domain's view of an org_reviewers row with its agent's name and username, which every query
// reading one answers in the same columns.
func orgReviewerOf(r queries.OrgReviewerRow) reviewers.Reviewer {
	out := reviewers.Reviewer{ID: r.ID, OrgID: r.OrgID, Agent: agents.Principal{ID: r.AgentID, DisplayName: r.AgentName, Username: orEmpty(r.AgentUsername)},
		Required: r.Required,
		Rules: reviewers.Rules{Repositories: r.Repositories, Branches: r.Branches, Paths: r.Paths, Instructions: r.Instructions,
			Include: nonNil(r.Include), MaxDiffLines: int(r.MaxDiffLines)},
		Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	for to, from := range map[*uuid.UUID]*uuid.UUID{&out.CreatedBy: r.CreatedBy, &out.UpdatedBy: r.UpdatedBy} {
		if from != nil {
			*to = *from
		}
	}
	return out
}

// List lists the organization's reviewers, oldest first.
func (s *ReviewerStore) List(ctx context.Context, orgID uuid.UUID) ([]reviewers.Reviewer, error) {
	rows, err := s.db.In(orgID).OrgReviewers(ctx, orgID)
	if err != nil {
		return nil, fmt.Errorf("listing the reviewers: %w", err)
	}
	out := make([]reviewers.Reviewer, 0, len(rows))
	for _, r := range rows {
		out = append(out, orgReviewerOf(queries.OrgReviewerRow(r)))
	}
	return out, nil
}

// Get finds one of the organization's reviewers.
func (s *ReviewerStore) Get(ctx context.Context, orgID, id uuid.UUID) (reviewers.Reviewer, error) {
	r, err := s.db.In(orgID).OrgReviewer(ctx, id, orgID)
	if err != nil {
		return reviewers.Reviewer{}, wrapReviewer("reading the reviewer", err)
	}
	return orgReviewerOf(r), nil
}

// orgAgentNamed finds the organization's own agent of the username, in any case, or reviewers.ErrNoSuchAgent.
func orgAgentNamed(ctx context.Context, q *queries.Queries, orgID uuid.UUID, username string) (queries.OrgAgentNamedRow, error) {
	agent, err := q.OrgAgentNamed(ctx, orgID, username)
	if errors.Is(err, pgx.ErrNoRows) {
		return agent, reviewers.ErrNoSuchAgent
	}
	if err != nil {
		return agent, fmt.Errorf("finding the agent: %w", err)
	}
	return agent, nil
}

// Create writes a reviewer of the organization's, of its own agent of in's username, records the event, and works out
// again the status of the organization's branches.
func (s *ReviewerStore) Create(ctx context.Context, actor, orgID, id uuid.UUID, in reviewers.Input) (reviewers.Reviewer, error) {
	var out reviewers.Reviewer
	err := s.db.In(orgID).Transact(ctx, "creating the reviewer", actor, func(ctx context.Context, q *queries.Queries) error {
		agent, err := orgAgentNamed(ctx, q, orgID, in.Agent)
		if err != nil {
			return err
		}
		if err := q.InsertOrgReviewer(ctx, queries.InsertOrgReviewerParams{ID: id, OrgID: orgID, AgentID: agent.PrincipalID, Required: in.Required,
			Repositories: in.Repositories, Branches: in.Branches, Paths: in.Paths, Instructions: in.Instructions, Include: nonNil(in.Include),
			MaxDiffLines: int32(in.MaxDiffLines), ActorID: actor}); err != nil {
			return fmt.Errorf("inserting the reviewer: %w", err)
		}
		if out, err = readReviewer(ctx, q, orgID, id); err != nil {
			return err
		}
		if err := orgEvent(ctx, q, &orgID, actor, "reviewer.created", id, map[string]any{"agent": agent.Name}); err != nil {
			return err
		}
		return restatusOrg(ctx, q, orgID)
	})
	return out, err
}

// readReviewer reads one of the organization's reviewers in a transaction.
func readReviewer(ctx context.Context, q *queries.Queries, orgID, id uuid.UUID) (reviewers.Reviewer, error) {
	r, err := q.OrgReviewer(ctx, id, orgID)
	if err != nil {
		return reviewers.Reviewer{}, wrapReviewer("reading the reviewer", err)
	}
	return orgReviewerOf(r), nil
}

// lockReviewer locks one of the organization's reviewers and checks it is at version (any with AnyVersion).
func lockReviewer(ctx context.Context, q *queries.Queries, orgID, id uuid.UUID, version int64) error {
	r, err := q.OrgReviewerForUpdate(ctx, id, orgID)
	if err != nil {
		return wrapReviewer("locking the reviewer", err)
	}
	if version != reviewers.AnyVersion && r.Version != version {
		return reviewers.ErrChanged
	}
	return nil
}

// Update replaces what in sets of one of the organization's reviewers, if it is still at version, records the event,
// and works out again the status of the organization's branches.
func (s *ReviewerStore) Update(ctx context.Context, actor, orgID, id uuid.UUID, version int64, in reviewers.Input) (reviewers.Reviewer, error) {
	var out reviewers.Reviewer
	err := s.db.In(orgID).Transact(ctx, "changing the reviewer", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := lockReviewer(ctx, q, orgID, id, version); err != nil {
			return err
		}
		agent, err := orgAgentNamed(ctx, q, orgID, in.Agent)
		if err != nil {
			return err
		}
		if err := q.UpdateOrgReviewer(ctx, queries.UpdateOrgReviewerParams{ID: id, OrgID: orgID, AgentID: agent.PrincipalID, Required: in.Required,
			Repositories: in.Repositories, Branches: in.Branches, Paths: in.Paths, Instructions: in.Instructions, Include: nonNil(in.Include),
			MaxDiffLines: int32(in.MaxDiffLines), ActorID: actor}); err != nil {
			return fmt.Errorf("updating the reviewer: %w", err)
		}
		if out, err = readReviewer(ctx, q, orgID, id); err != nil {
			return err
		}
		if err := orgEvent(ctx, q, &orgID, actor, "reviewer.changed", id, map[string]any{"agent": agent.Name}); err != nil {
			return err
		}
		return restatusOrg(ctx, q, orgID)
	})
	return out, err
}

// Delete deletes one of the organization's reviewers, if it is still at version, records the event, and works out
// again the status of the organization's branches.
func (s *ReviewerStore) Delete(ctx context.Context, actor, orgID, id uuid.UUID, version int64) error {
	return s.db.In(orgID).Transact(ctx, "deleting the reviewer", actor, func(ctx context.Context, q *queries.Queries) error {
		if err := lockReviewer(ctx, q, orgID, id, version); err != nil {
			return err
		}
		before, err := readReviewer(ctx, q, orgID, id)
		if err != nil {
			return err
		}
		if err := q.DeleteOrgReviewer(ctx, id, orgID); err != nil {
			return fmt.Errorf("deleting the reviewer: %w", err)
		}
		if err := orgEvent(ctx, q, &orgID, actor, "reviewer.deleted", id, map[string]any{"agent": before.Agent.DisplayName}); err != nil {
			return err
		}
		return restatusOrg(ctx, q, orgID)
	})
}

// RepositorySlugs lists the slugs of those of ids that are the organization's live repositories, by slug.
func (s *ReviewerStore) RepositorySlugs(ctx context.Context, orgID uuid.UUID, ids []uuid.UUID) ([]string, error) {
	rows, err := s.db.In(orgID).RepositoriesAmong(ctx, orgID, ids)
	if err != nil {
		return nil, fmt.Errorf("listing the repositories: %w", err)
	}
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Slug)
	}
	return out, nil
}

// Repository reads the slug of the organization's live repository and the reviewers its main /cobranch.yaml declares.
func (s *ReviewerStore) Repository(ctx context.Context, orgID, repoID uuid.UUID) (string, []reviewers.Declared, error) {
	var slug string
	var declared []reviewers.Declared
	err := s.db.In(orgID).Transact(ctx, "reading the repository's reviewers", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		rows, err := q.RepositoriesAmong(ctx, orgID, []uuid.UUID{repoID})
		if err != nil {
			return fmt.Errorf("reading the repository: %w", err)
		}
		if len(rows) == 0 {
			return reviewers.ErrNotFound
		}
		slug = rows[0].Slug
		settings, err := mainSettings(ctx, q, repoID)
		if err != nil {
			return err
		}
		declared = settings.Reviewers
		return nil
	})
	return slug, declared, err
}

// AgentsNamed finds the agents of names, by lower-case name: the repository's own of each unless it is retired, and
// otherwise the organization's own.
func (s *ReviewerStore) AgentsNamed(ctx context.Context, repoID uuid.UUID, names []string) (map[string]agents.Principal, error) {
	var out map[string]agents.Principal
	err := s.db.Of(Repositories, repoID).Transact(ctx, "finding the reviewers' agents", uuid.Nil, func(ctx context.Context, q *queries.Queries) error {
		found, err := agentsNamed(ctx, q, repoID, names)
		out = found
		return err
	})
	return out, err
}
