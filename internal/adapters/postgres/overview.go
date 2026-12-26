package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/overview"
)

// OverviewStore reads an organization's figures from its tasks, their spend, its job runs, pushes, branches and issues.
type OverviewStore struct {
	db *DB
}

// NewOverviewStore returns the overview's store on pool's database.
func NewOverviewStore(pool *pgxpool.Pool) *OverviewStore {
	return &OverviewStore{db: newDB(pool)}
}

var _ overview.Store = (*OverviewStore)(nil)

// Overview reads how the organization's work stands and what it did over p: its counts, those of issues
// over the ones in the scopes of issueScopeIDs or over every issue for nil, the days of p that saw anything and the
// repositories of repoIDs that did, costliest first (overview.Store).
func (s *OverviewStore) Overview(ctx context.Context, orgID uuid.UUID, repoIDs, issueScopeIDs []uuid.UUID, p overview.Period) (overview.Overview, error) {
	since, until := p.Since(), p.Until()
	c, err := s.db.In(orgID).OverviewCounts(ctx, queries.OverviewCountsParams{OrgID: orgID, Since: since, Until: until, RepoIDs: repoIDs, IssueScopeIDs: issueScopeIDs})
	if err != nil {
		return overview.Overview{}, fmt.Errorf("counting the figures of organization %s: %w", orgID, err)
	}
	out := overview.Overview{MemberCount: c.MemberCount, AgentCount: c.AgentCount, Issues: &overview.Issues{OpenCount: c.OpenIssueCount, OpenedCount: c.OpenedIssueCount},
		ReadyBranches: c.ReadyBranchCount, BlockedBranches: c.BlockedBranchCount, WorkingAgents: c.WorkingAgentCount, QueuedTasks: c.QueuedTaskCount}
	days, err := s.db.In(orgID).OverviewDays(ctx, queries.OverviewDaysParams{Zone: p.Zone, OrgID: orgID, Since: since, Until: until})
	if err != nil {
		return overview.Overview{}, fmt.Errorf("summing the days of organization %s: %w", orgID, err)
	}
	for _, d := range days {
		out.Days = append(out.Days, overview.Day{Date: time.Date(d.Day.Time.Year(), d.Day.Time.Month(), d.Day.Time.Day(), 0, 0, 0, 0, p.From.Location()),
			Figures: overview.Figures{TaskCount: d.Tasks, Spend: agents.USD(d.Spent), JobMinutes: d.JobMinutes, JobRunCount: d.Jobs}})
	}
	repos, err := s.db.In(orgID).OverviewRepositories(ctx, queries.OverviewRepositoriesParams{OrgID: orgID, Since: since, Until: until, RepoIDs: repoIDs})
	if err != nil {
		return overview.Overview{}, fmt.Errorf("summing the repositories of organization %s: %w", orgID, err)
	}
	for _, r := range repos {
		out.ByRepository = append(out.ByRepository, overview.RepositoryFigures{RepoID: r.ID, RepoSlug: r.Slug, CommitCount: r.Commits, MergedBranchCount: r.Merged,
			Figures: overview.Figures{TaskCount: r.Tasks, Spend: agents.USD(r.Spent), JobMinutes: r.JobMinutes, JobRunCount: r.Jobs}})
	}
	return out, nil
}
