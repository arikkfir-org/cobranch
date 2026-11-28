package graphql

import (
	"context"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/overview"
)

// Overview is the service of an organization's figures, as GraphQL uses it.
type Overview interface {
	Overview(ctx context.Context, v overview.Viewer, orgID uuid.UUID, p overview.Period) (overview.Overview, error)
}

// organizationOverview is o as the API shows it, its days written in the period's zone.
func organizationOverview(o overview.Overview) *OrganizationOverview {
	out := &OrganizationOverview{From: day(o.Period.From), To: day(o.Period.To), Zone: o.Period.Zone, Members: o.MemberCount, Repositories: o.RepositoryCount,
		Agents: o.AgentCount, ReadyBranches: o.ReadyBranches, BlockedBranches: o.BlockedBranches, WorkingAgents: o.WorkingAgents, QueuedTasks: o.QueuedTasks,
		Totals: &OverviewFigures{Tasks: o.Totals.TaskCount, SpentUsd: o.Totals.Spend.String(), JobMinutes: o.Totals.JobMinutes, Jobs: o.Totals.JobRunCount},
		Days: mapAll(o.Days, func(d overview.Day) *OverviewDay {
			return &OverviewDay{Date: day(d.Date), Tasks: d.TaskCount, SpentUsd: d.Spend.String(), JobMinutes: d.JobMinutes, Jobs: d.JobRunCount}
		}),
		ByRepository: mapAll(o.ByRepository, func(r overview.RepositoryFigures) *OverviewRepository {
			return &OverviewRepository{Repository: r.RepoSlug, Commits: r.CommitCount, Merged: r.MergedBranchCount, Tasks: r.TaskCount, SpentUsd: r.Spend.String(),
				JobMinutes: r.JobMinutes, Jobs: r.JobRunCount}
		})}
	if o.Issues != nil {
		out.Issues = &OverviewIssues{OpenCount: o.Issues.OpenCount, OpenedCount: o.Issues.OpenedCount}
	}
	return out
}

// day is the date t falls on in its own zone, such as 2026-11-05.
func day(t time.Time) string { return t.Format("2006-01-02") }
