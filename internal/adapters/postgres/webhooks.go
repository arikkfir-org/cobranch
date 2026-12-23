package postgres

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"cobranch.dev/internal/adapters/postgres/queries"
	"cobranch.dev/internal/services/webhooks"
)

// WebhookStore keeps the organizations' and repositories' webhooks and the deliveries of their events
// (db/migrations/00111_webhooks.sql), and the events of the last day (db/migrations/00129_recent_events.sql):
// webhooks.Store on PostgreSQL, and webhooks.Queue for the controller. It reads a
// webhook's sealed headers in SealedHeaders and Claim alone, and its sealed signing secret in Claim alone.
type WebhookStore struct {
	db *DB
}

// NewWebhookStore returns the webhooks' store on pool's database.
func NewWebhookStore(pool *pgxpool.Pool) *WebhookStore {
	return &WebhookStore{db: newDB(pool)}
}

var (
	_ webhooks.Store = (*WebhookStore)(nil)
	_ webhooks.Queue = (*WebhookStore)(nil)
)

// wrapWebhook returns webhooks.ErrNotFound for a query that found no row, and err in what's context otherwise.
func wrapWebhook(what string, err error) error {
	if errors.Is(err, pgx.ErrNoRows) {
		return webhooks.ErrNotFound
	}
	return fmt.Errorf("%s: %w", what, err)
}

// webhookOf is the domain's view of a webhooks row, which every query reading one answers in the same columns.
func webhookOf(r queries.WebhookRow) webhooks.Webhook {
	out := webhooks.Webhook{ID: r.ID, OrgID: r.OrgID, URL: r.Url, Events: make([]webhooks.Kind, 0, len(r.Events)), Branches: nonNil(r.Branches),
		Issues: make([]int, 0, len(r.Issues)), BodyFormat: webhooks.BodyFormat(r.BodyFormat), HeaderNames: nonNil(r.HeaderNames),
		SigningSecretHint: r.SigningSecretHint, Version: r.Version, CreatedAt: r.CreatedAt, UpdatedAt: r.UpdatedAt}
	for _, kind := range r.Events {
		out.Events = append(out.Events, webhooks.Kind(kind))
	}
	for _, number := range r.Issues {
		out.Issues = append(out.Issues, int(number))
	}
	for to, from := range map[*uuid.UUID]*uuid.UUID{&out.RepoID: r.RepoID, &out.CreatedBy: r.CreatedBy, &out.UpdatedBy: r.UpdatedBy} {
		if from != nil {
			*to = *from
		}
	}
	return out
}

// issueNumbers is issues as the database keeps them.
func issueNumbers(issues []int) []int32 {
	out := make([]int32, 0, len(issues))
	for _, number := range issues {
		out = append(out, int32(number))
	}
	return out
}

// kinds is events as the database keeps them.
func kinds(events []webhooks.Kind) []string {
	out := make([]string, 0, len(events))
	for _, kind := range events {
		out = append(out, string(kind))
	}
	return out
}

// List lists the webhooks of the organization's own, or of one of its repositories, oldest first.
func (s *WebhookStore) List(ctx context.Context, orgID, repoID uuid.UUID) ([]webhooks.Webhook, error) {
	rows, err := s.db.In(orgID).Webhooks(ctx, orgID, nullable(repoID))
	if err != nil {
		return nil, fmt.Errorf("listing the webhooks: %w", err)
	}
	out := make([]webhooks.Webhook, 0, len(rows))
	for _, r := range rows {
		out = append(out, webhookOf(queries.WebhookRow(r)))
	}
	return out, nil
}

// Get finds a webhook.
func (s *WebhookStore) Get(ctx context.Context, id uuid.UUID) (webhooks.Webhook, error) {
	r, err := s.db.Of(Webhooks, id).Webhook(ctx, id)
	if err != nil {
		return webhooks.Webhook{}, wrapWebhook("reading the webhook", err)
	}
	return webhookOf(r), nil
}

// Create writes the webhook, sealed headers and signing secret with it, unless its place keeps maxCount already, and
// records the event.
func (s *WebhookStore) Create(ctx context.Context, actor uuid.UUID, w webhooks.Webhook, sealedHeaders, sealedSecret []byte, maxCount int) (webhooks.Webhook, error) {
	var out webhooks.Webhook
	err := s.db.In(w.OrgID).Transact(ctx, "creating the webhook", actor, func(ctx context.Context, q *queries.Queries) error {
		if _, err := q.LockOrganization(ctx, w.OrgID); err != nil {
			return wrapWebhook("locking the organization", err)
		}
		count, err := q.WebhookCount(ctx, w.OrgID, nullable(w.RepoID))
		if err != nil {
			return fmt.Errorf("counting the webhooks: %w", err)
		}
		if int(count) >= maxCount {
			return webhooks.ErrTooMany
		}
		r, err := q.InsertWebhook(ctx, queries.InsertWebhookParams{ID: w.ID, OrgID: w.OrgID, RepoID: nullable(w.RepoID), Url: w.URL, Events: kinds(w.Events),
			Branches: nonNil(w.Branches), Issues: issueNumbers(w.Issues), BodyFormat: string(w.BodyFormat), HeaderNames: nonNil(w.HeaderNames), SealedHeaders: sealedHeaders, SealedSigningSecret: sealedSecret,
			SigningSecretHint: w.SigningSecretHint, ActorID: actor})
		if err != nil {
			return wrapWebhook("inserting the webhook", err)
		}
		out = webhookOf(queries.WebhookRow(r))
		return orgEvent(ctx, q, &w.OrgID, actor, "webhook.created", w.ID, map[string]any{"url": w.URL, "repo": nullable(w.RepoID)})
	})
	return out, err
}

// SealedHeaders reads the webhook's header names and their values, sealed together.
func (s *WebhookStore) SealedHeaders(ctx context.Context, id uuid.UUID) ([]string, []byte, error) {
	r, err := s.db.Of(Webhooks, id).WebhookSealedHeaders(ctx, id)
	if err != nil {
		return nil, nil, wrapWebhook("reading the webhook's headers", err)
	}
	return r.HeaderNames, r.SealedHeaders, nil
}

// lockWebhook locks the webhook and checks it is at version (any with AnyVersion).
func lockWebhook(ctx context.Context, q *queries.Queries, id uuid.UUID, version int64) (webhooks.Webhook, error) {
	r, err := q.WebhookForUpdate(ctx, id)
	if err != nil {
		return webhooks.Webhook{}, wrapWebhook("locking the webhook", err)
	}
	if version != webhooks.AnyVersion && r.Version != version {
		return webhooks.Webhook{}, webhooks.ErrChanged
	}
	return webhookOf(queries.WebhookRow(r)), nil
}

// Replace replaces the webhook's URL, events, branches, issues, body format and headers, if it is still at version.
func (s *WebhookStore) Replace(ctx context.Context, actor uuid.UUID, id uuid.UUID, version int64, w webhooks.Webhook, sealedHeaders []byte) (webhooks.Webhook, error) {
	var out webhooks.Webhook
	err := s.db.Of(Webhooks, id).Transact(ctx, "replacing the webhook", actor, func(ctx context.Context, q *queries.Queries) error {
		before, err := lockWebhook(ctx, q, id, version)
		if err != nil {
			return err
		}
		r, err := q.ReplaceWebhook(ctx, queries.ReplaceWebhookParams{ID: id, Url: w.URL, Events: kinds(w.Events), Branches: nonNil(w.Branches),
			Issues: issueNumbers(w.Issues), BodyFormat: string(w.BodyFormat), HeaderNames: nonNil(w.HeaderNames), SealedHeaders: sealedHeaders, ActorID: actor})
		if err != nil {
			return wrapWebhook("updating the webhook", err)
		}
		out = webhookOf(queries.WebhookRow(r))
		return orgEvent(ctx, q, &before.OrgID, actor, "webhook.replaced", id, map[string]any{"url": w.URL})
	})
	return out, err
}

// ReplaceSigningSecret gives the webhook a new signing secret, sealed, and its hint.
func (s *WebhookStore) ReplaceSigningSecret(ctx context.Context, actor uuid.UUID, id uuid.UUID, sealedSecret []byte, hint string) (webhooks.Webhook, error) {
	var out webhooks.Webhook
	err := s.db.Of(Webhooks, id).Transact(ctx, "replacing the webhook's signing secret", actor, func(ctx context.Context, q *queries.Queries) error {
		before, err := lockWebhook(ctx, q, id, webhooks.AnyVersion)
		if err != nil {
			return err
		}
		r, err := q.ReplaceWebhookSigningSecret(ctx, queries.ReplaceWebhookSigningSecretParams{ID: id, SealedSigningSecret: sealedSecret,
			SigningSecretHint: hint, ActorID: actor})
		if err != nil {
			return wrapWebhook("updating the webhook", err)
		}
		out = webhookOf(queries.WebhookRow(r))
		return orgEvent(ctx, q, &before.OrgID, actor, "webhook.signing_secret_replaced", id, nil)
	})
	return out, err
}

// Delete deletes the webhook, and with it its deliveries, if it is still at version.
func (s *WebhookStore) Delete(ctx context.Context, actor uuid.UUID, id uuid.UUID, version int64) error {
	return s.db.Of(Webhooks, id).Transact(ctx, "deleting the webhook", actor, func(ctx context.Context, q *queries.Queries) error {
		before, err := lockWebhook(ctx, q, id, version)
		if err != nil {
			return err
		}
		if err := q.DeleteWebhook(ctx, id); err != nil {
			return fmt.Errorf("deleting the webhook: %w", err)
		}
		return orgEvent(ctx, q, &before.OrgID, actor, "webhook.deleted", id, map[string]any{"url": before.URL})
	})
}

// Deliveries reads a page of the webhook's deliveries, newest first, after before, of at most limit, and where the
// next page starts: one more is read to know whether there is one.
func (s *WebhookStore) Deliveries(ctx context.Context, webhookID uuid.UUID, before webhooks.Cursor, limit int) (webhooks.DeliveryPage, error) {
	params := queries.WebhookDeliveriesParams{WebhookID: webhookID, LimitCount: int32(limit + 1)}
	if before.ID != uuid.Nil {
		params.BeforeID, params.BeforeQueuedAt = &before.ID, before.QueuedAt
	}
	rows, err := s.db.Of(Webhooks, webhookID).WebhookDeliveries(ctx, params)
	if err != nil {
		return webhooks.DeliveryPage{}, fmt.Errorf("listing the deliveries: %w", err)
	}
	var page webhooks.DeliveryPage
	if len(rows) > limit {
		rows = rows[:limit]
		last := rows[limit-1]
		page.Next = webhooks.Cursor{QueuedAt: last.QueuedAt, ID: last.ID}
	}
	page.Deliveries = make([]webhooks.Delivery, 0, len(rows))
	for _, r := range rows {
		page.Deliveries = append(page.Deliveries, deliveryOf(r))
	}
	return page, nil
}

// deliveryOf is the domain's view of a webhook_deliveries row.
func deliveryOf(r queries.WebhookDeliveriesRow) webhooks.Delivery {
	out := webhooks.Delivery{ID: r.ID, EventID: r.EventID, EventKind: webhooks.Kind(r.EventKind), Event: r.Event, State: webhooks.DeliveryState(r.State),
		QueuedAt: r.QueuedAt, AttemptCount: int(r.AttemptCount), Reason: r.Reason}
	if out.State == webhooks.DeliveryPending {
		out.DueAt = r.DueAt
	}
	if r.AttemptedAt != nil {
		out.AttemptedAt = *r.AttemptedAt
	}
	if r.StatusCode != nil {
		out.StatusCode = int(*r.StatusCode)
	}
	if r.EndedAt != nil {
		out.EndedAt = *r.EndedAt
	}
	return out
}

// Claim holds the pending delivery due first that no replica holds, of any organization, until leaseUntil.
func (s *WebhookStore) Claim(ctx context.Context, leaseUntil time.Time) (webhooks.Claimed, bool, error) {
	r, err := s.db.Everywhere(controllerQueues).ClaimWebhookDelivery(ctx, leaseUntil)
	if errors.Is(err, pgx.ErrNoRows) {
		return webhooks.Claimed{}, false, nil
	}
	if err != nil {
		return webhooks.Claimed{}, false, fmt.Errorf("claiming a delivery: %w", err)
	}
	return webhooks.Claimed{ID: r.ID, OrgID: r.OrgID, WebhookID: r.WebhookID, EventKind: webhooks.Kind(r.EventKind), Event: r.Event, QueuedAt: r.QueuedAt,
		AttemptCount: int(r.AttemptCount), URL: r.Url, BodyFormat: webhooks.BodyFormat(r.BodyFormat), SealedHeaders: r.SealedHeaders,
		SealedSigningSecret: r.SealedSigningSecret}, true, nil
}

// End records how a try of a pending delivery ended; one that ended meanwhile, or went with its webhook, stays as it
// is.
func (s *WebhookStore) End(ctx context.Context, id uuid.UUID, outcome webhooks.Outcome) error {
	params := queries.EndWebhookDeliveryParams{ID: id, State: string(outcome.State), DueAt: outcome.DueAt, Reason: outcome.Reason}
	if outcome.DueAt.IsZero() {
		params.DueAt = time.Now()
	}
	if outcome.StatusCode != 0 {
		statusCode := int32(outcome.StatusCode)
		params.StatusCode = &statusCode
	}
	if _, err := s.db.Of(WebhookDeliveries, id).EndWebhookDelivery(ctx, params); err != nil {
		return fmt.Errorf("recording the delivery's try: %w", err)
	}
	return nil
}

// Forget deletes the deliveries queued before before, of every organization.
func (s *WebhookStore) Forget(ctx context.Context, before time.Time) (int64, error) {
	forgotten, err := s.db.Everywhere(maintenance).DeleteWebhookDeliveriesBefore(ctx, before)
	if err != nil {
		return 0, fmt.Errorf("deleting the deliveries: %w", err)
	}
	return forgotten, nil
}
