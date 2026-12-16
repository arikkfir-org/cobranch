package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/runner"
)

// firstRetry is how long a delivery waits after its first failed try; each wait after is about as long as all the
// waits before it, so they double, as a webhook job's do.
const firstRetry = time.Second

// Claimed is a delivery the controller holds to post, with what its webhook has now: its receiver, its body's format,
// and its headers and signing secret, sealed.
type Claimed struct {
	ID           uuid.UUID
	OrgID        uuid.UUID
	WebhookID    uuid.UUID
	EventKind    Kind
	Event        json.RawMessage
	QueuedAt     time.Time
	AttemptCount int
	URL          string
	BodyFormat   BodyFormat
	// SealedHeaders are the webhook's headers, sealed together; nil without headers.
	SealedHeaders       []byte
	SealedSigningSecret []byte
}

// Outcome is how a try of a delivery ended: its state after it, delivered, failed for good, or pending again and due
// at DueAt; what the receiver answered, 0 for no answer; and why the try failed.
type Outcome struct {
	State      DeliveryState
	DueAt      time.Time
	StatusCode int
	Reason     string
}

// Queue is the deliveries' queue, as the controller works through it.
type Queue interface {
	// Claim holds the pending delivery due first that no one holds, until leaseUntil, and answers it and true; false
	// when none is due.
	Claim(ctx context.Context, leaseUntil time.Time) (Claimed, bool, error)
	// End records how a try of the delivery id ended.
	End(ctx context.Context, id uuid.UUID, outcome Outcome) error
	// Forget deletes the deliveries queued before before, and answers how many.
	Forget(ctx context.Context, before time.Time) (int64, error)
	// ForgetEvents deletes the events recorded before before, and answers how many.
	ForgetEvents(ctx context.Context, before time.Time) (int64, error)
}

// Answer is a receiver's answer to a post: its status, and how long it asked to be left alone (Retry-After), 0 when
// it didn't.
type Answer struct {
	StatusCode int
	Status     string
	RetryAfter time.Duration
}

// Poster posts deliveries to their receivers: the webhook adapter's.
type Poster interface {
	// Deliver posts body to url with headers, without following a redirect, and answers the receiver's answer; an
	// error when none came, runner.ErrUnreachable for an address webhooks may not reach, as for a webhook job's.
	Deliver(ctx context.Context, url string, body []byte, headers map[string]string) (Answer, error)
}

// DeliverySettings are the installation's settings for posting deliveries.
type DeliverySettings struct {
	// Lease is how long a replica holds the delivery it posts.
	Lease time.Duration
	// RESTURL is the REST API's public URL, which an event names things under; empty for none.
	RESTURL string
}

// Deliverer posts the deliveries the webhooks' events queued: the controller's loop works through them as through its
// runs, any number of replicas each claiming one at a time.
type Deliverer struct {
	queue    Queue
	poster   Poster
	sealer   auth.Sealer
	settings DeliverySettings
	now      func() time.Time
}

// NewDeliverer returns a Deliverer of queue's deliveries, posting with poster and opening what is sealed with sealer:
// nil when the installation has no secrets key, which fails every delivery.
func NewDeliverer(queue Queue, poster Poster, sealer auth.Sealer, settings DeliverySettings) *Deliverer {
	return &Deliverer{queue: queue, poster: poster, sealer: sealer, settings: settings, now: time.Now}
}

// Dispatch posts the delivery due first, and answers whether there was one: delivered once its receiver answers 2xx,
// failed for good when its address is one webhooks may not reach or a day of tries passed, and otherwise due again
// later.
func (d *Deliverer) Dispatch(ctx context.Context) (_ bool, err error) {
	claimed, ok, err := d.queue.Claim(ctx, d.now().Add(d.settings.Lease))
	if err != nil || !ok {
		return false, wrapQueue("claiming a delivery", err)
	}
	ctx, span := tracer.Start(ctx, "webhooks.Deliverer.Dispatch", trace.WithAttributes(orgAttr(claimed.OrgID), webhookAttr(claimed.WebhookID),
		attribute.String("cobranch.webhook.delivery.id", claimed.ID.String()), attribute.String("cobranch.webhook.event.kind", string(claimed.EventKind))))
	defer span.End()
	defer func() { record(span, err) }()
	outcome := d.post(ctx, claimed)
	span.SetAttributes(attribute.String("cobranch.webhook.delivery.state", string(outcome.State)))
	if err := d.queue.End(ctx, claimed.ID, outcome); err != nil {
		return true, fmt.Errorf("recording delivery %s: %w", claimed.ID, err)
	}
	return true, nil
}

// post posts a claimed delivery and answers how it went.
func (d *Deliverer) post(ctx context.Context, c Claimed) Outcome {
	body, headers, err := d.request(c)
	if err != nil {
		return Outcome{State: DeliveryFailed, Reason: err.Error()}
	}
	answer, err := d.poster.Deliver(ctx, c.URL, body, headers)
	switch {
	case errors.Is(err, runner.ErrUnreachable):
		return Outcome{State: DeliveryFailed, Reason: err.Error()}
	case err != nil:
		return d.retry(c, 0, err.Error(), 0)
	case answer.StatusCode >= http.StatusOK && answer.StatusCode < http.StatusMultipleChoices:
		return Outcome{State: DeliveryDelivered, StatusCode: answer.StatusCode}
	}
	return d.retry(c, answer.StatusCode, "the receiver answered "+answer.Status, answer.RetryAfter)
}

// request is what a post of c carries: its body, in its webhook's format, and its headers, its webhook's own and
// Cobranch's, which sign it.
func (d *Deliverer) request(c Claimed) ([]byte, map[string]string, error) {
	if d.sealer == nil {
		return nil, nil, ErrNoSecretsKey
	}
	event, err := WithURLs(c.Event, d.settings.RESTURL)
	if err != nil {
		return nil, nil, err
	}
	body, err := Body(event, c.BodyFormat)
	if err != nil {
		return nil, nil, err
	}
	headers, err := OpenHeaders(d.sealer, c.WebhookID, c.SealedHeaders)
	if err != nil {
		return nil, nil, err
	}
	secret, err := d.sealer.Open(c.SealedSigningSecret, SigningSecretAbout(c.WebhookID))
	if err != nil {
		return nil, nil, fmt.Errorf("opening webhook %s's signing secret: %w", c.WebhookID, err)
	}
	headers["Content-Type"] = "application/json"
	headers[runner.SignatureHeader] = runner.Sign(secret, body)
	headers[EventHeader] = string(c.EventKind)
	headers[DeliveryHeader] = c.ID.String()
	return body, headers, nil
}

// retry is the outcome of a failed try of c, which the receiver answered statusCode (0 for no answer), with reason:
// due again after as long as it has waited since it was queued, at least firstRetry and at least as long as the
// receiver asked (retryAfter), or failed for good once that is past RetryFor since it was queued.
func (d *Deliverer) retry(c Claimed, statusCode int, reason string, retryAfter time.Duration) Outcome {
	now := d.now()
	next := now.Add(max(now.Sub(c.QueuedAt), firstRetry, retryAfter))
	if next.After(c.QueuedAt.Add(RetryFor)) {
		return Outcome{State: DeliveryFailed, StatusCode: statusCode, Reason: reason}
	}
	return Outcome{State: DeliveryPending, DueAt: next, StatusCode: statusCode, Reason: reason}
}

// Follow follows nothing: a delivery ends with its post.
func (d *Deliverer) Follow(context.Context) error { return nil }

// Sweep deletes the deliveries queued more than KeepDeliveries ago, ended or not, and the events recorded more than
// ForgetEventsAfter ago.
func (d *Deliverer) Sweep(ctx context.Context) (err error) {
	ctx, span := tracer.Start(ctx, "webhooks.Deliverer.Sweep")
	defer span.End()
	defer func() { record(span, err) }()
	forgotten, err := d.queue.Forget(ctx, d.now().Add(-KeepDeliveries))
	if err != nil {
		return fmt.Errorf("deleting the old deliveries: %w", err)
	}
	forgottenEvents, err := d.queue.ForgetEvents(ctx, d.now().Add(-ForgetEventsAfter))
	if err != nil {
		return fmt.Errorf("deleting the old events: %w", err)
	}
	span.SetAttributes(attribute.Int64("cobranch.webhook.deliveries.count", forgotten), attribute.Int64("cobranch.webhook.events.count", forgottenEvents))
	return nil
}

// wrapQueue gives a queue's error its context; nil stays nil.
func wrapQueue(what string, err error) error {
	if err == nil {
		return nil
	}
	return fmt.Errorf("%s: %w", what, err)
}
