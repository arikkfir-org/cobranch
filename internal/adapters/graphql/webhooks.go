package graphql

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/webhooks"
)

// Webhooks is what the API needs of the webhooks' service.
type Webhooks interface {
	List(ctx context.Context, v webhooks.Viewer, orgID, repoID uuid.UUID) ([]webhooks.Webhook, error)
	Create(ctx context.Context, v webhooks.Viewer, orgID, repoID uuid.UUID, in webhooks.Input) (webhooks.Signed, error)
	Replace(ctx context.Context, v webhooks.Viewer, orgID, id uuid.UUID, version int64, in webhooks.Input) (webhooks.Webhook, error)
	RotateSigningSecret(ctx context.Context, v webhooks.Viewer, orgID, id uuid.UUID) (webhooks.Signed, error)
	Delete(ctx context.Context, v webhooks.Viewer, orgID, id uuid.UUID, version int64) error
	Deliveries(ctx context.Context, v webhooks.Viewer, orgID, id uuid.UUID, before webhooks.Cursor, limit int) (webhooks.DeliveryPage, error)
}

// WithWebhooks serves the organizations' and repositories' webhooks from service. Without it their fields answer
// NOT_FOUND.
func WithWebhooks(service Webhooks) Option {
	return func(o *options) { o.webhooks = service }
}

// eventKinds are the API's names of the kinds of event a webhook gets, by the service's.
var eventKinds = map[webhooks.Kind]WebhookEventKind{
	webhooks.KindPush:                WebhookEventKindPush,
	webhooks.KindBranchMerged:        WebhookEventKindBranchMerged,
	webhooks.KindBranchStatusChanged: WebhookEventKindBranchStatusChanged,
	webhooks.KindReviewSubmitted:     WebhookEventKindReviewSubmitted,
	webhooks.KindMessagePosted:       WebhookEventKindMessagePosted,
	webhooks.KindIssueChanged:        WebhookEventKindIssueChanged,
	webhooks.KindRunEnded:            WebhookEventKindRunEnded,
	webhooks.KindDeliveryEnded:       WebhookEventKindDeliveryEnded,
	webhooks.KindAutoMergeChanged:    WebhookEventKindAutoMergeChanged,
	webhooks.KindRunStalled:          WebhookEventKindRunStalled,
	webhooks.KindDeliveryStalled:     WebhookEventKindDeliveryStalled,
	webhooks.KindTaskStalled:         WebhookEventKindTaskStalled,
}

// eventKind is the service's name of k; an unknown one passes on as it is, for the service to refuse.
func eventKind(k WebhookEventKind) webhooks.Kind {
	for kind, name := range eventKinds {
		if name == k {
			return kind
		}
	}
	return webhooks.Kind(k)
}

// webhook is w as the API shows it, never with its headers' values or its signing secret; its deliveries resolve on
// their own.
func webhook(w webhooks.Webhook) *Webhook {
	return &Webhook{ID: w.ID.String(), OrganizationID: w.OrgID.String(), RepositoryID: idOrNil(w.RepoID), URL: w.URL,
		Events:   mapAll(w.Events, func(k webhooks.Kind) WebhookEventKind { return eventKinds[k] }),
		Branches: nonNil(w.Branches), Issues: nonNil(w.Issues), BodyFormat: WebhookBodyFormat(upper(w.BodyFormat)), HeaderNames: nonNil(w.HeaderNames), SigningSecretHint: w.SigningSecretHint,
		Version: int(w.Version), CreatedByID: idOrNil(w.CreatedBy), CreatedAt: w.CreatedAt.UTC(), UpdatedByID: idOrNil(w.UpdatedBy), UpdatedAt: w.UpdatedAt.UTC()}
}

func signedWebhook(s webhooks.Signed) *SignedWebhook {
	return &SignedWebhook{Webhook: webhook(s.Webhook), SigningSecret: s.SigningSecret}
}

// webhookDelivery is d as the API shows it, with only the times and answer it has.
func webhookDelivery(d webhooks.Delivery) (*WebhookDelivery, error) {
	var event map[string]any
	if err := json.Unmarshal(d.Event, &event); err != nil {
		return nil, fmt.Errorf("reading the event of webhook delivery %s: %w", d.ID, err)
	}
	out := &WebhookDelivery{ID: d.ID.String(), EventID: d.EventID.String(), EventKind: eventKinds[d.EventKind], Event: event,
		State: WebhookDeliveryState(upper(d.State)), QueuedAt: d.QueuedAt.UTC(), AttemptCount: d.AttemptCount,
		DueAt: timeOrNil(d.DueAt.UTC()), AttemptedAt: timeOrNil(d.AttemptedAt.UTC()), EndedAt: timeOrNil(d.EndedAt.UTC())}
	if d.StatusCode != 0 {
		out.StatusCode = &d.StatusCode
	}
	if d.Reason != "" {
		out.Reason = &d.Reason
	}
	return out, nil
}

// webhookInput is what in asks of the service: bodyFormat in the service's words, and a header without a value as an
// empty one, which a change reads as keep. A header's webhook to copy from that isn't an ID is refused as the service
// refuses one the caller can't see.
func webhookInput(ctx context.Context, in WebhookChange) (webhooks.Input, error) {
	out := webhooks.Input{URL: in.URL, Events: mapAll(in.Events, eventKind), Branches: in.Branches, Issues: in.Issues,
		BodyFormat: webhooks.BodyFormat(lower(in.BodyFormat))}
	for _, h := range in.Headers {
		header := webhooks.Header{Name: h.Name}
		if h.Value != nil {
			header.Value = *h.Value
		}
		if h.FromWebhookID != nil {
			fromWebhookID, err := uuid.Parse(*h.FromWebhookID)
			if err != nil {
				return webhooks.Input{}, refuse(ctx, badUserInput, "webhook.header_copy_invalid",
					"header "+h.Name+" copies from webhook "+*h.FromWebhookID+", which isn't one you can see")
			}
			header.FromWebhookID = fromWebhookID
		}
		out.Headers = append(out.Headers, header)
	}
	return out, nil
}

// newWebhookInput is in as a change: a body format of "" leaves the service to choose its default.
func newWebhookInput(ctx context.Context, in NewWebhook) (webhooks.Input, error) {
	change := WebhookChange{URL: in.URL, Events: in.Events, Branches: in.Branches, Issues: in.Issues, Headers: in.Headers}
	if in.BodyFormat != nil {
		change.BodyFormat = *in.BodyFormat
	}
	return webhookInput(ctx, change)
}

// webhookFail maps the webhooks' errors to a field's, and leaves the rest to fail.
func webhookFail(ctx context.Context, err error, kind, what string) error {
	switch {
	case errors.Is(err, webhooks.ErrNotFound):
		return refuse(ctx, notFound, kind+".not_found", "there is no such "+kind+", or you may not see it")
	case errors.Is(err, webhooks.ErrChanged):
		return refuse(ctx, conflict, "precondition.failed", "the webhook changed since you read it: read it again")
	case errors.Is(err, webhooks.ErrTooMany):
		return refuse(ctx, conflict, "webhook.too_many", "this place has "+strconv.Itoa(webhooks.MaxWebhooks)+" webhooks, the most it keeps: delete one first")
	case errors.Is(err, webhooks.ErrNoSecretsKey):
		return refuse(ctx, conflict, "secrets_key.missing", "this installation has no secrets key to seal a webhook's secrets with: its operator sets one")
	case errors.Is(err, webhooks.ErrEventsUnreadable):
		return refuse(ctx, forbidden, "webhook.events_forbidden", "you may not read all that these events carry: an organization's webhook takes repo.read "+
			"at the organization, and issue.changed and message.posted take issues.read where the webhook lives")
	}
	return fail(ctx, err, kind, what)
}

// webhookVersion is the version of a webhook that expectedVersion names, from 1: webhooks.AnyVersion without one.
func webhookVersion(ctx context.Context, expectedVersion *int) (int64, error) {
	if expectedVersion == nil {
		return webhooks.AnyVersion, nil
	}
	if *expectedVersion < 1 {
		return 0, refuse(ctx, badUserInput, "version.invalid", "a version of the webhook, from 1")
	}
	return int64(*expectedVersion), nil
}

// webhooksOf is the webhooks' service, refusing every field when the handler was made without one.
func (r *Resolver) webhooksOf(ctx context.Context) (Webhooks, error) {
	if r.Webhooks == nil {
		return nil, refuse(ctx, notFound, "webhook.not_found", "this installation serves no webhooks")
	}
	return r.Webhooks, nil
}

// webhookTarget is the viewer, the webhooks' service and the organization and webhook a field names, by ID.
func (r *Resolver) webhookTarget(ctx context.Context, organizationID, id string) (webhooks.Viewer, Webhooks, uuid.UUID, uuid.UUID, error) {
	service, err := r.webhooksOf(ctx)
	if err != nil {
		return webhooks.Viewer{}, nil, uuid.Nil, uuid.Nil, err
	}
	v, err := viewer(ctx)
	if err != nil {
		return webhooks.Viewer{}, nil, uuid.Nil, uuid.Nil, err
	}
	orgID, err := parseID(ctx, organizationID, "organization")
	if err != nil {
		return webhooks.Viewer{}, nil, uuid.Nil, uuid.Nil, err
	}
	webhookID, err := parseID(ctx, id, "webhook")
	if err != nil {
		return webhooks.Viewer{}, nil, uuid.Nil, uuid.Nil, err
	}
	return v.User, service, orgID, webhookID, nil
}
