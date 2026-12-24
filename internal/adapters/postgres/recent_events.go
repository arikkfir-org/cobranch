package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/webhooks"
)

// TransactionSnapshot reads the database's transactions now: below the oldest running one, or the next one when none
// is, every event recorded is settled (db/migrations/00129_recent_events.sql).
func (s *WebhookStore) TransactionSnapshot(ctx context.Context, orgID uuid.UUID) (webhooks.TransactionSnapshot, error) {
	row, err := s.db.In(orgID).TransactionSnapshot(ctx)
	if err != nil {
		return webhooks.TransactionSnapshot{}, fmt.Errorf("reading the running transactions: %w", err)
	}
	return webhooks.TransactionSnapshot{OldestRunningID: row.OldestRunningID, RunningIDs: row.RunningIDs, NextID: row.NextID}, nil
}

// RecentEvents reads the organization's recent events that q names, in the order they were recorded.
func (s *WebhookStore) RecentEvents(ctx context.Context, orgID uuid.UUID, q webhooks.RecentQuery) ([]webhooks.RecordedEvent, error) {
	params := queries.RecentEventsParams{OrgID: orgID, Kinds: kinds(q.Kinds), AfterTransactionID: q.After.TransactionID, AfterID: q.After.EventID,
		Horizon: q.Horizon, LimitCount: int32(q.Limit)}
	if q.RepoID != uuid.Nil {
		params.RepoID = &q.RepoID
	}
	if q.Branch != "" {
		params.Branch = &q.Branch
	}
	if !q.Since.IsZero() {
		params.Since = &q.Since
	}
	if q.Unsettled != nil {
		params.UnsettledNextID, params.UnsettledIDs = &q.Unsettled.NextID, q.Unsettled.IDs
	}
	rows, err := s.db.In(orgID).RecentEvents(ctx, params)
	if err != nil {
		return nil, fmt.Errorf("reading the recent events: %w", err)
	}
	out := make([]webhooks.RecordedEvent, 0, len(rows))
	for _, r := range rows {
		out = append(out, webhooks.RecordedEvent{Position: webhooks.Position{TransactionID: r.TransactionID, EventID: r.ID}, Event: r.Event})
	}
	return out, nil
}

// ForgetEvents deletes the events recorded before before, of every organization.
func (s *WebhookStore) ForgetEvents(ctx context.Context, before time.Time) (int64, error) {
	forgotten, err := s.db.Everywhere(maintenance).DeleteRecentEventsBefore(ctx, before)
	if err != nil {
		return 0, fmt.Errorf("deleting the recent events: %w", err)
	}
	return forgotten, nil
}
