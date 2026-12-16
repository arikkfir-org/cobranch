package postgres

import (
	"context"
	"fmt"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/webhooks"
)

// EventHorizon reads the ID of the oldest transaction still running, or of the next one when none is: every event
// recorded below it is settled (db/migrations/00129_recent_events.sql).
func (s *WebhookStore) EventHorizon(ctx context.Context, orgID uuid.UUID) (int64, error) {
	horizon, err := s.db.In(orgID).EventHorizon(ctx)
	if err != nil {
		return 0, fmt.Errorf("reading the oldest running transaction: %w", err)
	}
	return horizon, nil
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
