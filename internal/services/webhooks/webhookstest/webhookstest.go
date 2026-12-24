// Package webhookstest holds fakes of the webhooks domain's ports, for the tests of its service and deliverer and of
// the adapters that serve them: a Store in memory over an orgstest.Store, which keeps the grants the authorizer reads,
// and a Queue of deliveries.
package webhookstest

import (
	"bytes"
	"context"
	"slices"
	"sync"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/orgs/orgstest"
	"cobranch.dev/internal/services/webhooks"
)

// Store is a webhooks.Store in memory. Fail, when set, fails every write.
type Store struct {
	Orgs     *orgstest.Store
	Webhooks map[uuid.UUID]webhooks.Webhook
	// Headers and Secrets hold each webhook's sealed headers and signing secret.
	Headers, Secrets map[uuid.UUID][]byte
	// DeliveriesByWebhook holds each webhook's deliveries, newest first.
	DeliveriesByWebhook map[uuid.UUID][]webhooks.Delivery
	Events              []string
	// Recent holds the recent events, in the order they were recorded, and Snapshot the database's transactions now,
	// below the oldest running one of which a read takes them. A test sets them before it reads, or through Record
	// while a read waits.
	Recent   []Recent
	Snapshot webhooks.TransactionSnapshot
	Fail     error
	// Now is the time the store writes.
	Now time.Time

	// mu guards Recent, Snapshot and readCount while a read waits for events.
	mu sync.Mutex
	// readCount counts the reads of recent events.
	readCount int
}

// Recent is a recent event as the store keeps it: its organization, its repository (uuid.Nil for none), its kind, the
// branch it names (empty for none), when it was recorded, and the event as recorded.
type Recent struct {
	OrgID, RepoID uuid.UUID
	Kind          webhooks.Kind
	Branch        string
	RecordedAt    time.Time
	webhooks.RecordedEvent
}

var _ webhooks.Store = (*Store)(nil)

// NewStore returns an empty Store over orgs.
func NewStore(o *orgstest.Store) *Store {
	return &Store{Orgs: o, Webhooks: map[uuid.UUID]webhooks.Webhook{}, Headers: map[uuid.UUID][]byte{}, Secrets: map[uuid.UUID][]byte{},
		DeliveriesByWebhook: map[uuid.UUID][]webhooks.Delivery{}, Now: time.Date(2026, 12, 14, 9, 0, 0, 0, time.UTC)}
}

// Add records a webhook as it stands, with its sealed headers and signing secret.
func (s *Store) Add(w webhooks.Webhook, sealedHeaders, sealedSecret []byte) {
	if w.Version == 0 {
		w.Version = 1
	}
	if w.HeaderNames == nil {
		w.HeaderNames = []string{}
	}
	s.Webhooks[w.ID], s.Headers[w.ID], s.Secrets[w.ID] = w, sealedHeaders, sealedSecret
}

// List lists the webhooks where they live, oldest first.
func (s *Store) List(_ context.Context, orgID, repoID uuid.UUID) ([]webhooks.Webhook, error) {
	var out []webhooks.Webhook
	for _, w := range s.Webhooks {
		if w.OrgID == orgID && w.RepoID == repoID {
			out = append(out, w)
		}
	}
	slices.SortFunc(out, func(a, b webhooks.Webhook) int { return a.CreatedAt.Compare(b.CreatedAt) })
	return out, nil
}

// Get finds a webhook.
func (s *Store) Get(_ context.Context, id uuid.UUID) (webhooks.Webhook, error) {
	w, ok := s.Webhooks[id]
	if !ok {
		return webhooks.Webhook{}, webhooks.ErrNotFound
	}
	return w, nil
}

// Create writes the webhook.
func (s *Store) Create(ctx context.Context, actor uuid.UUID, w webhooks.Webhook, sealedHeaders, sealedSecret []byte, maxCount int) (webhooks.Webhook, error) {
	if s.Fail != nil {
		return webhooks.Webhook{}, s.Fail
	}
	if w.RepoID != uuid.Nil && s.Orgs.Repos[w.RepoID] != w.OrgID {
		return webhooks.Webhook{}, webhooks.ErrNotFound
	}
	if list, _ := s.List(ctx, w.OrgID, w.RepoID); len(list) >= maxCount {
		return webhooks.Webhook{}, webhooks.ErrTooMany
	}
	w.Version, w.CreatedBy, w.CreatedAt, w.UpdatedBy, w.UpdatedAt = 1, actor, s.Now, actor, s.Now
	s.Add(w, sealedHeaders, sealedSecret)
	s.Events = append(s.Events, "webhook.created")
	return s.Webhooks[w.ID], nil
}

// SealedHeaders reads the webhook's header names and sealed values.
func (s *Store) SealedHeaders(_ context.Context, id uuid.UUID) ([]string, []byte, error) {
	w, ok := s.Webhooks[id]
	if !ok {
		return nil, nil, webhooks.ErrNotFound
	}
	return w.HeaderNames, s.Headers[id], nil
}

// current finds the webhook at version.
func (s *Store) current(id uuid.UUID, version int64) (webhooks.Webhook, error) {
	w, ok := s.Webhooks[id]
	switch {
	case !ok:
		return webhooks.Webhook{}, webhooks.ErrNotFound
	case version != webhooks.AnyVersion && version != w.Version:
		return webhooks.Webhook{}, webhooks.ErrChanged
	}
	return w, nil
}

// Replace replaces what a manager sets of the webhook.
func (s *Store) Replace(_ context.Context, actor uuid.UUID, id uuid.UUID, version int64, w webhooks.Webhook, sealedHeaders []byte) (webhooks.Webhook, error) {
	if s.Fail != nil {
		return webhooks.Webhook{}, s.Fail
	}
	current, err := s.current(id, version)
	if err != nil {
		return webhooks.Webhook{}, err
	}
	current.URL, current.Events, current.BodyFormat, current.HeaderNames = w.URL, w.Events, w.BodyFormat, w.HeaderNames
	current.Branches, current.Issues = w.Branches, w.Issues
	current.Version, current.UpdatedBy, current.UpdatedAt = current.Version+1, actor, s.Now
	s.Webhooks[id], s.Headers[id] = current, sealedHeaders
	s.Events = append(s.Events, "webhook.replaced")
	return current, nil
}

// ReplaceSigningSecret gives the webhook a new signing secret.
func (s *Store) ReplaceSigningSecret(_ context.Context, actor uuid.UUID, id uuid.UUID, sealedSecret []byte, hint string) (webhooks.Webhook, error) {
	if s.Fail != nil {
		return webhooks.Webhook{}, s.Fail
	}
	current, err := s.current(id, webhooks.AnyVersion)
	if err != nil {
		return webhooks.Webhook{}, err
	}
	current.SigningSecretHint, current.Version, current.UpdatedBy, current.UpdatedAt = hint, current.Version+1, actor, s.Now
	s.Webhooks[id], s.Secrets[id] = current, sealedSecret
	s.Events = append(s.Events, "webhook.signing_secret_replaced")
	return current, nil
}

// Delete deletes the webhook and its deliveries.
func (s *Store) Delete(_ context.Context, _ uuid.UUID, id uuid.UUID, version int64) error {
	if s.Fail != nil {
		return s.Fail
	}
	if _, err := s.current(id, version); err != nil {
		return err
	}
	delete(s.Webhooks, id)
	delete(s.DeliveriesByWebhook, id)
	s.Events = append(s.Events, "webhook.deleted")
	return nil
}

// Deliveries reads a page of the webhook's deliveries, newest first, after before.
func (s *Store) Deliveries(_ context.Context, webhookID uuid.UUID, before webhooks.Cursor, limit int) (webhooks.DeliveryPage, error) {
	all := s.DeliveriesByWebhook[webhookID]
	start := 0
	if before.ID != uuid.Nil {
		start = slices.IndexFunc(all, func(d webhooks.Delivery) bool { return d.ID == before.ID }) + 1
	}
	page := webhooks.DeliveryPage{Deliveries: all[start:min(start+limit, len(all))]}
	if start+limit < len(all) {
		last := page.Deliveries[len(page.Deliveries)-1]
		page.Next = webhooks.Cursor{QueuedAt: last.QueuedAt, ID: last.ID}
	}
	return page, nil
}

// Record records events and moves the database's transactions to snapshot, while a read may be waiting for them.
func (s *Store) Record(snapshot webhooks.TransactionSnapshot, events ...Recent) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.Recent, s.Snapshot = append(s.Recent, events...), snapshot
}

// ReadCount counts the reads of recent events so far.
func (s *Store) ReadCount() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.readCount
}

// TransactionSnapshot answers Snapshot.
func (s *Store) TransactionSnapshot(context.Context, uuid.UUID) (webhooks.TransactionSnapshot, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Snapshot, nil
}

// RecentEvents reads the organization's recent events that q names, in the order they were recorded.
func (s *Store) RecentEvents(_ context.Context, orgID uuid.UUID, q webhooks.RecentQuery) ([]webhooks.RecordedEvent, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.readCount++
	var out []webhooks.RecordedEvent
	for _, e := range s.Recent {
		after := e.TransactionID > q.After.TransactionID || e.TransactionID == q.After.TransactionID && bytes.Compare(e.EventID[:], q.After.EventID[:]) > 0
		settled := q.Unsettled != nil && e.TransactionID < q.Unsettled.NextID && !slices.Contains(q.Unsettled.IDs, e.TransactionID)
		switch {
		case e.OrgID != orgID, !slices.Contains(q.Kinds, e.Kind), q.RepoID != uuid.Nil && e.RepoID != q.RepoID, q.Branch != "" && e.Branch != q.Branch,
			!after, e.TransactionID >= q.Horizon, e.RecordedAt.Before(q.Since), settled:
			continue
		}
		if out = append(out, e.RecordedEvent); len(out) == q.Limit {
			break
		}
	}
	return out, nil
}
