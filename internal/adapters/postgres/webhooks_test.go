package postgres

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/webhooks"
)

// allKinds are the kinds of event a webhook may want.
var allKinds = slices.Clone(webhooks.Kinds)

// createWebhook adds a webhook of the organization's, or of repoID's, wanting kinds, with a header when header names
// one, or fails t.
func createWebhook(t *testing.T, store *WebhookStore, actor, orgID, repoID uuid.UUID, header string, kinds ...webhooks.Kind) webhooks.Webhook {
	t.Helper()
	w := webhooks.Webhook{ID: uuid.New(), OrgID: orgID, RepoID: repoID, URL: "https://hooks.example.com/" + uuid.NewString(), Events: kinds,
		BodyFormat: webhooks.BodyEvent, HeaderNames: []string{}, SigningSecretHint: "abcd"}
	var sealedHeaders []byte
	if header != "" {
		w.HeaderNames, sealedHeaders = []string{header}, []byte("sealed-headers")
	}
	created, err := store.Create(context.Background(), actor, w, sealedHeaders, []byte("sealed-secret"), webhooks.MaxWebhooks)
	if err != nil {
		t.Fatal(err)
	}
	return created
}

func TestWebhookStoreWrites(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	store, ctx := NewWebhookStore(f.pool), context.Background()
	org := createWebhook(t, store, f.olivia, f.acme.ID, uuid.Nil, "Authorization", webhooks.KindReviewSubmitted, webhooks.KindPush)
	repo := createWebhook(t, store, f.olivia, f.acme.ID, f.website.ID, "", webhooks.KindPush)
	if org.Version != 1 || org.CreatedBy != f.olivia || org.UpdatedBy != f.olivia || org.RepoID != uuid.Nil || repo.RepoID != f.website.ID ||
		!slices.Equal(org.Events, []webhooks.Kind{webhooks.KindReviewSubmitted, webhooks.KindPush}) || !slices.Equal(org.HeaderNames, []string{"Authorization"}) ||
		len(repo.HeaderNames) != 0 || org.SigningSecretHint != "abcd" || org.BodyFormat != webhooks.BodyEvent {
		t.Errorf("created %+v and %+v", org, repo)
	}
	other := webhooks.Webhook{ID: uuid.New(), OrgID: uuid.New(), RepoID: f.website.ID, URL: "https://x.example.com", Events: []webhooks.Kind{webhooks.KindPush},
		BodyFormat: webhooks.BodyText, HeaderNames: []string{}, SigningSecretHint: "x"}
	if _, err := store.Create(ctx, f.olivia, other, nil, []byte("x"), webhooks.MaxWebhooks); !errors.Is(err, webhooks.ErrNotFound) {
		t.Errorf("Create() in another organization's repository = %v, want %v", err, webhooks.ErrNotFound)
	}
	other.OrgID, other.RepoID = f.acme.ID, uuid.Nil
	if _, err := store.Create(ctx, f.olivia, other, nil, []byte("x"), 1); !errors.Is(err, webhooks.ErrTooMany) {
		t.Errorf("Create() past the most = %v, want %v", err, webhooks.ErrTooMany)
	}
	for _, c := range []struct {
		repoID uuid.UUID
		want   uuid.UUID
	}{{uuid.Nil, org.ID}, {f.website.ID, repo.ID}} {
		if list, err := store.List(ctx, f.acme.ID, c.repoID); err != nil || len(list) != 1 || list[0].ID != c.want {
			t.Errorf("List(%s) = %+v, %v; want %s alone", c.repoID, list, err, c.want)
		}
	}
	if names, sealed, err := store.SealedHeaders(ctx, org.ID); err != nil || !slices.Equal(names, []string{"Authorization"}) || string(sealed) != "sealed-headers" {
		t.Errorf("SealedHeaders() = %v, %q, %v", names, sealed, err)
	}

	changed := org
	changed.URL, changed.Events, changed.BodyFormat, changed.HeaderNames = "https://hooks.example.com/claude", []webhooks.Kind{webhooks.KindReviewSubmitted}, webhooks.BodyText, []string{}
	replaced, err := store.Replace(ctx, f.max, org.ID, 1, changed, nil)
	if err != nil || replaced.Version != 2 || replaced.URL != changed.URL || replaced.BodyFormat != webhooks.BodyText || len(replaced.HeaderNames) != 0 ||
		replaced.UpdatedBy != f.max || replaced.CreatedBy != f.olivia {
		t.Fatalf("Replace() = %+v, %v", replaced, err)
	}
	if _, err := store.Replace(ctx, f.max, org.ID, 1, changed, nil); !errors.Is(err, webhooks.ErrChanged) {
		t.Errorf("Replace() of an old version = %v, want %v", err, webhooks.ErrChanged)
	}
	rotated, err := store.ReplaceSigningSecret(ctx, f.max, org.ID, []byte("sealed-new"), "wxyz")
	if err != nil || rotated.Version != 3 || rotated.SigningSecretHint != "wxyz" {
		t.Errorf("ReplaceSigningSecret() = %+v, %v", rotated, err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name = 'webhooks' AND (before ?| '{sealed_headers,sealed_signing_secret}' OR after ?| '{sealed_headers,sealed_signing_secret}')"); n != 0 {
		t.Errorf("%d audit rows hold a sealed value", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name = 'webhooks' AND principal_id = $1", f.max); n != 2 {
		t.Errorf("%d audit rows name Max, want 2", n)
	}

	assertWebhookDeletes(t, store, f.olivia, repo.ID)
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind LIKE 'webhook.%' AND org_id = $1", f.acme.ID); n != 5 {
		t.Errorf("%d webhook events, want 5", n)
	}
}

// assertWebhookDeletes fails t unless the actor deletes the webhook id, at any version but not another, and only once.
func assertWebhookDeletes(t *testing.T, store *WebhookStore, actor, id uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	if err := store.Delete(ctx, actor, id, 7); !errors.Is(err, webhooks.ErrChanged) {
		t.Errorf("Delete() of another version = %v, want %v", err, webhooks.ErrChanged)
	}
	if err := store.Delete(ctx, actor, id, webhooks.AnyVersion); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Get(ctx, id); !errors.Is(err, webhooks.ErrNotFound) {
		t.Errorf("Get() of a deleted one = %v", err)
	}
	if err := store.Delete(ctx, actor, id, webhooks.AnyVersion); !errors.Is(err, webhooks.ErrNotFound) {
		t.Errorf("Delete() of a deleted one = %v", err)
	}
}

// queued is a delivery queued for a webhook, by its kind.
type queued struct {
	webhook uuid.UUID
	kind    webhooks.Kind
}

// deliveriesQueued lists the deliveries queued for the webhooks, each webhook's oldest first, and their events in the
// same order.
func deliveriesQueued(t *testing.T, store *WebhookStore, ids ...uuid.UUID) ([]queued, []map[string]any) {
	t.Helper()
	var out []queued
	var events []map[string]any
	for _, id := range ids {
		page, err := store.Deliveries(context.Background(), id, webhooks.Cursor{}, webhooks.MaxPageSize)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range slices.Backward(page.Deliveries) {
			out = append(out, queued{webhook: id, kind: d.EventKind})
			var event map[string]any
			if err := json.Unmarshal(d.Event, &event); err != nil {
				t.Fatal(err)
			}
			events = append(events, event)
		}
	}
	return out, events
}

// TestWebhooksQueueEvents follows the events of a repository's pushes, runs, branches, reviews, chats and issues to
// the webhooks that want them: the organization's, which gets its repositories', and the repository's own alone.
func TestWebhooksQueueEvents(t *testing.T) {
	t.Parallel()
	f := newJobsFixture(t)
	store, ctx := NewWebhookStore(f.pool), context.Background()
	org := createWebhook(t, store, f.olivia, f.acme.ID, uuid.Nil, "", allKinds...)
	website := createWebhook(t, store, f.olivia, f.acme.ID, f.website.ID, "", webhooks.KindPush)
	secret := createWebhook(t, store, f.olivia, f.acme.ID, f.secret.ID, "", webhooks.KindPush, webhooks.KindRunEnded)

	// Two pushes to main: the second's run supersedes the first's, which ends cancelled.
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-1", []git.RefUpdate{{Name: "refs/heads/main", Old: git.ZeroSHA, New: shaA}},
		commit(shaA, person("Olivia", "olivia@example.com"))), tip(t, "main", "blob-1", jobsFile))
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-2", []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}},
		commit(shaB, person("Olivia", "olivia@example.com"), shaA)), tip(t, "main", "blob-1", jobsFile))
	feature := pushFeature(t, f)
	// Processing, as a push sets it, says nothing; Ready, as the push worker then works it out, does.
	for _, status := range []string{"processing", "ready", "ready"} {
		exec(ctx, t, f.pool, "UPDATE branches SET status = $2 WHERE id = $1", feature, status)
	}
	insert := func(kind string, subject uuid.UUID, details string) {
		exec(ctx, t, f.pool, "INSERT INTO events (actor_id, kind, subject_id, details, org_id) VALUES ($1, $2, $3, $4::jsonb, $5)",
			f.max, kind, subject, details, f.acme.ID)
	}
	review, thread, message, conversation, issue := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	insert("review.submitted", review, `{"repo": "`+f.website.ID.String()+`", "sha": "`+shaC+`", "state": "approved"}`)
	insert("chat.thread.started", feature, `{"repo": "`+f.website.ID.String()+`", "thread": "`+thread.String()+`", "message": "`+message.String()+`"}`)
	insert("chat.thread.resolved", feature, `{"repo": "`+f.website.ID.String()+`", "thread": "`+thread.String()+`"}`)
	insert("chat.message.posted", conversation, `{"conversation": "`+conversation.String()+`", "thread": "`+thread.String()+`", "message": "`+message.String()+`"}`)
	insert("issue.deleted", f.acme.ID, `{"issue": "`+issue.String()+`", "number": 7, "title": "Fix it", "repo": "`+f.website.ID.String()+`"}`)
	exec(ctx, t, f.pool, "UPDATE branches SET status = 'merged', merged_head = $2, merged_by = $3, merged_at = now() WHERE id = $1", feature, shaC, f.nia)

	got, events := deliveriesQueued(t, store, org.ID, website.ID, secret.ID)
	want := []queued{
		{org.ID, webhooks.KindPush}, {org.ID, webhooks.KindPush}, {org.ID, webhooks.KindRunEnded}, {org.ID, webhooks.KindPush},
		{org.ID, webhooks.KindBranchStatusChanged}, {org.ID, webhooks.KindReviewSubmitted}, {org.ID, webhooks.KindMessagePosted},
		{org.ID, webhooks.KindIssueChanged}, {org.ID, webhooks.KindBranchStatusChanged}, {org.ID, webhooks.KindBranchMerged},
		{website.ID, webhooks.KindPush}, {website.ID, webhooks.KindPush}, {website.ID, webhooks.KindPush},
	}
	if !slices.Equal(got, want) {
		t.Fatalf("deliveries queued = %v, want %v", got, want)
	}
	byKind := assertEventFields(t, events, []eventField{
		{webhooks.KindRunEnded, "run", map[string]any{"number": float64(1), "state": "cancelled", "sha": shaA, "ref": "refs/heads/main"}},
		{webhooks.KindBranchStatusChanged, "branch", map[string]any{"id": feature.String(), "name": "feature", "head": shaC, "previousStatus": "processing"}},
		{webhooks.KindReviewSubmitted, "review", map[string]any{"id": review.String(), "sha": shaC, "state": "approved"}},
		{webhooks.KindReviewSubmitted, "actor", map[string]any{"id": f.max.String(), "kind": "user"}},
		{webhooks.KindMessagePosted, "message", map[string]any{"id": message.String()}},
		{webhooks.KindMessagePosted, "branch", map[string]any{"id": feature.String(), "name": "feature"}},
		{webhooks.KindIssueChanged, "issue", map[string]any{"id": issue.String(), "number": float64(7), "title": "Fix it"}},
		{webhooks.KindBranchMerged, "branch", map[string]any{"id": feature.String(), "name": "feature", "head": shaC}},
		{webhooks.KindBranchMerged, "actor", map[string]any{"id": f.nia.String()}},
		{webhooks.KindPush, "repository", map[string]any{"slug": "website"}},
	})
	if action := byKind[webhooks.KindIssueChanged]["action"]; action != "deleted" {
		t.Errorf("an issue's deletion's action = %v", action)
	}
}

// pushFeature pushes branch feature to website, whose status the push worker would work out, and returns its ID.
func pushFeature(t *testing.T, f *jobsFixture) uuid.UUID {
	t.Helper()
	f.push(t, pushOf(f.website.ID, f.olivia, "pack-3", []git.RefUpdate{{Name: "refs/heads/feature", Old: git.ZeroSHA, New: shaC}},
		commit(shaC, person("Olivia", "olivia@example.com"), shaB)))
	var feature uuid.UUID
	if err := f.pool.QueryRow(context.Background(), "SELECT id FROM branches WHERE repo_id = $1 AND name = 'feature'", f.website.ID).Scan(&feature); err != nil {
		t.Fatal(err)
	}
	return feature
}

// eventField is what a field of the event of a kind should hold, among others.
type eventField struct {
	kind  webhooks.Kind
	field string
	want  map[string]any
}

// assertEventFields fails t unless the events, by their kinds, hold the fields, and returns the events by kind: of each
// kind, the first.
func assertEventFields(t *testing.T, events []map[string]any, fields []eventField) map[webhooks.Kind]map[string]any {
	t.Helper()
	byKind := map[webhooks.Kind]map[string]any{}
	for _, event := range events {
		if kind := webhooks.Kind(event["kind"].(string)); byKind[kind] == nil {
			byKind[kind] = event
		}
	}
	for _, c := range fields {
		got, _ := byKind[c.kind][c.field].(map[string]any)
		for key, value := range c.want {
			if got[key] != value {
				t.Errorf("%s's %s.%s = %v, want %v", c.kind, c.field, key, got[key], value)
			}
		}
	}
	return byKind
}

// TestWebhookDeliveriesQueue claims, ends and forgets deliveries as the controller does, and pages a webhook's.
func TestWebhookDeliveriesQueue(t *testing.T) {
	t.Parallel()
	f := newRepoFixture(t)
	store, ctx := NewWebhookStore(f.pool), context.Background()
	w := createWebhook(t, store, f.olivia, f.acme.ID, f.website.ID, "X-Token", webhooks.KindReviewSubmitted)
	for range 3 {
		exec(ctx, t, f.pool, "INSERT INTO events (actor_id, kind, subject_id, details, org_id) VALUES ($1, 'review.submitted', $2, $3::jsonb, $4)",
			f.max, uuid.New(), `{"repo": "`+f.website.ID.String()+`", "sha": "`+shaA+`", "state": "approved"}`, f.acme.ID)
	}
	first, ok, err := store.Claim(ctx, time.Now().Add(time.Minute))
	if err != nil || !ok || first.WebhookID != w.ID || first.URL != w.URL || string(first.SealedHeaders) != "sealed-headers" ||
		string(first.SealedSigningSecret) != "sealed-secret" || first.BodyFormat != webhooks.BodyEvent || first.EventKind != webhooks.KindReviewSubmitted {
		t.Fatalf("Claim() = %+v, %t, %v", first, ok, err)
	}
	if err := store.End(ctx, first.ID, webhooks.Outcome{State: webhooks.DeliveryDelivered, StatusCode: 204}); err != nil {
		t.Fatal(err)
	}
	second, _, err := store.Claim(ctx, time.Now().Add(time.Minute))
	if err != nil || second.ID == first.ID {
		t.Fatalf("Claim() again = %+v, %v", second, err)
	}
	if err := store.End(ctx, second.ID, webhooks.Outcome{State: webhooks.DeliveryPending, DueAt: time.Now().Add(time.Hour), StatusCode: 503, Reason: "busy"}); err != nil {
		t.Fatal(err)
	}
	third, _, err := store.Claim(ctx, time.Now().Add(time.Minute))
	if err != nil || third.ID == first.ID || third.ID == second.ID {
		t.Fatalf("Claim() a third time = %+v, %v", third, err)
	}
	if _, ok, err := store.Claim(ctx, time.Now().Add(time.Minute)); ok || err != nil {
		t.Errorf("Claim() with none due = %t, %v", ok, err)
	}

	assertDeliveriesPaged(t, store, w.ID, first.ID, second.ID)

	if forgotten, err := store.Forget(ctx, time.Now().Add(time.Hour)); err != nil || forgotten != 3 {
		t.Errorf("Forget() = %d, %v, want 3", forgotten, err)
	}
}

// assertDeliveriesPaged fails t unless the webhook's three deliveries come newest first, two to a page, with the first
// one claimed delivered, with no next try, and the second due again.
func assertDeliveriesPaged(t *testing.T, store *WebhookStore, webhookID, first, second uuid.UUID) {
	t.Helper()
	ctx := context.Background()
	page, err := store.Deliveries(ctx, webhookID, webhooks.Cursor{}, 2)
	if err != nil || len(page.Deliveries) != 2 || page.Next == (webhooks.Cursor{}) {
		t.Fatalf("Deliveries(2) = %+v, %v", page, err)
	}
	rest, err := store.Deliveries(ctx, webhookID, page.Next, 2)
	if err != nil || len(rest.Deliveries) != 1 || rest.Next != (webhooks.Cursor{}) || rest.Deliveries[0].ID != first {
		t.Fatalf("Deliveries(after) = %+v, %v", rest, err)
	}
	ended := rest.Deliveries[0]
	if ended.State != webhooks.DeliveryDelivered || ended.StatusCode != 204 || ended.AttemptCount != 1 || ended.EndedAt.IsZero() || ended.AttemptedAt.IsZero() ||
		!ended.DueAt.IsZero() {
		t.Errorf("the delivered one = %+v, want it ended without a next try", ended)
	}
	retried := page.Deliveries[1]
	if retried.ID != second || retried.State != webhooks.DeliveryPending || retried.StatusCode != 503 || retried.Reason != "busy" || !retried.EndedAt.IsZero() ||
		retried.DueAt.IsZero() {
		t.Errorf("the one due again = %+v", retried)
	}
}

// TestWebhooksQueueDeliveriesEnded follows a delivery's end, by its environment's target, to the webhooks that want it.
func TestWebhooksQueueDeliveriesEnded(t *testing.T) {
	t.Parallel()
	f := newDeliveryFixture(t)
	store, ctx := NewWebhookStore(f.pool), context.Background()
	w := createWebhook(t, store, f.olivia, f.acme.ID, f.website.ID, "", webhooks.KindDeliveryEnded)
	production, _ := f.pushTwoDeliveries(t)
	d := f.claim(t)
	if finished, err := f.d.Finish(ctx, d.ID, code.DeliveryFailed, "the cluster refused"); !finished || err != nil {
		t.Fatalf("Finish() = %t, %v", finished, err)
	}
	page, err := store.Deliveries(ctx, w.ID, webhooks.Cursor{}, webhooks.MaxPageSize)
	if err != nil || len(page.Deliveries) != 1 {
		t.Fatalf("Deliveries() = %+v, %v; want the one delivery's end", page, err)
	}
	var event struct {
		Actor    struct{ ID uuid.UUID }
		Delivery struct {
			Number      int64
			State, SHA  string
			Environment struct {
				ID     uuid.UUID
				Branch string
			}
		}
	}
	if err := json.Unmarshal(page.Deliveries[0].Event, &event); err != nil {
		t.Fatal(err)
	}
	if event.Actor.ID != production.Target.ID || event.Delivery.Number != d.Number || event.Delivery.State != "failed" || event.Delivery.SHA != shaA ||
		event.Delivery.Environment.ID != production.ID || event.Delivery.Environment.Branch != "main" {
		t.Errorf("event = %+v, want delivery #%d to production failed, by its target", event, d.Number)
	}
}
