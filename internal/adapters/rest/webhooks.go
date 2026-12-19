package rest

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/webhooks"
)

// Webhooks is what the API needs of the webhooks' service.
type Webhooks interface {
	List(ctx context.Context, v webhooks.Viewer, orgID, repoID uuid.UUID) ([]webhooks.Webhook, error)
	FollowList(ctx context.Context, v webhooks.Viewer, orgID, repoID uuid.UUID) (<-chan []webhooks.Webhook, error)
	Get(ctx context.Context, v webhooks.Viewer, orgID, id uuid.UUID) (webhooks.Webhook, error)
	Create(ctx context.Context, v webhooks.Viewer, orgID, repoID uuid.UUID, in webhooks.Input) (webhooks.Signed, error)
	Replace(ctx context.Context, v webhooks.Viewer, orgID, id uuid.UUID, version int64, in webhooks.Input) (webhooks.Webhook, error)
	RotateSigningSecret(ctx context.Context, v webhooks.Viewer, orgID, id uuid.UUID) (webhooks.Signed, error)
	Delete(ctx context.Context, v webhooks.Viewer, orgID, id uuid.UUID, version int64) error
	Deliveries(ctx context.Context, v webhooks.Viewer, orgID, id uuid.UUID, before webhooks.Cursor, limit int) (webhooks.DeliveryPage, error)
	FollowDeliveries(ctx context.Context, v webhooks.Viewer, orgID, id uuid.UUID, before webhooks.Cursor, limit int) (<-chan webhooks.DeliveryPage, error)
	Events(ctx context.Context, v webhooks.Viewer, orgID, repoID uuid.UUID, q webhooks.EventQuery) (webhooks.EventPage, error)
}

// WithWebhooks serves the organizations' and repositories' webhooks from service. Without it the handler answers
// their routes 404.
func WithWebhooks(service Webhooks) Option {
	return func(o *options) { o.webhooks = service }
}

// webhook is w as the API shows it, never with its headers' values or its signing secret.
func webhook(w webhooks.Webhook) Webhook {
	out := Webhook{Id: w.ID, OrgID: w.OrgID, Url: w.URL, Events: mapAll(w.Events, func(k webhooks.Kind) WebhookEventKind { return WebhookEventKind(k) }),
		Branches: nonNil(w.Branches), Issues: nonNil(w.Issues), BodyFormat: WebhookBodyFormat(w.BodyFormat), HeaderNames: nonNil(w.HeaderNames), SigningSecretHint: w.SigningSecretHint,
		Version: w.Version, CreatedAt: w.CreatedAt.UTC(), UpdatedAt: w.UpdatedAt.UTC()}
	for to, from := range map[**uuid.UUID]uuid.UUID{&out.RepositoryID: w.RepoID, &out.CreatedByID: w.CreatedBy, &out.UpdatedByID: w.UpdatedBy} {
		if from != uuid.Nil {
			*to = &from
		}
	}
	return out
}

// signedWebhook is s as the API shows it: once, when the webhook is added or its signing secret replaced.
func signedWebhook(s webhooks.Signed) SignedWebhook {
	return SignedWebhook{Webhook: webhook(s.Webhook), SigningSecret: s.SigningSecret}
}

// webhookDelivery is d as the API shows it, with only the times and answer it has.
func webhookDelivery(d webhooks.Delivery) WebhookDelivery {
	out := WebhookDelivery{Id: d.ID, EventID: d.EventID, EventKind: WebhookEventKind(d.EventKind), Event: d.Event,
		State: WebhookDeliveryState(d.State), QueuedAt: d.QueuedAt.UTC(), AttemptCount: d.AttemptCount}
	for to, from := range map[**time.Time]time.Time{&out.DueAt: d.DueAt, &out.AttemptedAt: d.AttemptedAt, &out.EndedAt: d.EndedAt} {
		if !from.IsZero() {
			at := from.UTC()
			*to = &at
		}
	}
	if d.StatusCode != 0 {
		out.StatusCode = &d.StatusCode
	}
	if d.Reason != "" {
		out.Reason = &d.Reason
	}
	return out
}

// webhookInput is what a new webhook's body asks for.
func webhookInput(body *NewWebhook) webhooks.Input {
	if body == nil {
		return webhooks.Input{}
	}
	in := webhooks.Input{URL: body.Url, Events: mapAll(body.Events, func(k WebhookEventKind) webhooks.Kind { return webhooks.Kind(k) })}
	if body.BodyFormat != nil {
		in.BodyFormat = webhooks.BodyFormat(*body.BodyFormat)
	}
	if body.Branches != nil {
		in.Branches = append([]string{}, *body.Branches...)
	}
	if body.Issues != nil {
		in.Issues = append([]int{}, *body.Issues...)
	}
	if body.Headers != nil {
		in.Headers = mapAll(*body.Headers, func(h WebhookHeader) webhooks.Header { return webhookHeader(h.Name, h.Value, h.FromWebhookID) })
	}
	return in
}

// webhookHeader is a header as a webhook's body names it: with a value, with a webhook to copy the value from, or, in
// a change, with neither, to keep the value it has.
func webhookHeader(name string, value *string, fromWebhookID *uuid.UUID) webhooks.Header {
	out := webhooks.Header{Name: name}
	if value != nil {
		out.Value = *value
	}
	if fromWebhookID != nil {
		out.FromWebhookID = *fromWebhookID
	}
	return out
}

// webhookChange is what a webhook's replacement asks for; a header without a value keeps the one it has. A
// replacement names every header it keeps, so one that leaves out headers, rather than naming none, is refused: it
// would drop them all. Branches or issues it leaves out stay as the webhook watches them.
func webhookChange(body *ReplaceWebhookJSONRequestBody) (webhooks.Input, error) {
	if body == nil {
		return webhooks.Input{}, nil
	}
	if body.Headers == nil {
		return webhooks.Input{}, refuse(http.StatusBadRequest, "webhook.headers_invalid", "A webhook's change names its headers: [] for none.")
	}
	in := webhooks.Input{URL: body.Url, Events: mapAll(body.Events, func(k WebhookEventKind) webhooks.Kind { return webhooks.Kind(k) }),
		BodyFormat: webhooks.BodyFormat(body.BodyFormat),
		Headers:    mapAll(body.Headers, func(h WebhookHeaderChange) webhooks.Header { return webhookHeader(h.Name, h.Value, h.FromWebhookID) }),
	}
	if body.Branches != nil {
		in.Branches = append([]string{}, *body.Branches...)
	}
	if body.Issues != nil {
		in.Issues = append([]int{}, *body.Issues...)
	}
	return in, nil
}

// webhookTag is w's ETag: its version, quoted.
func webhookTag(w webhooks.Webhook) string {
	return `"` + strconv.FormatInt(w.Version, 10) + `"`
}

// webhookLocation is the URL of w, in the organization the path names.
func webhookLocation(orgSlug string, w webhooks.Webhook) string {
	return BaseURL + "/orgs/" + url.PathEscape(orgSlug) + "/webhooks/" + w.ID.String()
}

// webhookFail maps the webhooks' errors to problems, and leaves the rest to fail.
func webhookFail(err error, kind string) error {
	switch {
	case errors.Is(err, webhooks.ErrNotFound):
		return notFound(kind)
	case errors.Is(err, webhooks.ErrChanged):
		return refuse(http.StatusPreconditionFailed, "precondition.failed", "The webhook changed since you read it: read it again.")
	case errors.Is(err, webhooks.ErrTooMany):
		return refuse(http.StatusConflict, "webhook.too_many",
			"This place has "+strconv.Itoa(webhooks.MaxWebhooks)+" webhooks, the most it keeps: delete one first.")
	case errors.Is(err, webhooks.ErrEventsUnreadable):
		return refuse(http.StatusForbidden, "webhook.events_forbidden",
			"You may not read all that these events carry: an organization's webhook takes repo.read at the organization, and issue.changed and message.posted take issues.read where the webhook lives.")
	case errors.Is(err, webhooks.ErrNoSecretsKey):
		return refuse(http.StatusConflict, "secrets_key.missing", "This installation has no secrets key to seal a webhook's secrets with: its operator sets one.")
	}
	return fail(err, kind)
}

// webhookMatch is the version of a webhook that If-Match names, webhooks.AnyVersion for *, refusing with 428 a change
// that names none.
func webhookMatch(header *IfMatchWebhook) (int64, error) {
	match, err := ifMatch(header)
	switch {
	case err != nil:
		return 0, err
	case match == 0:
		return 0, refuse(http.StatusPreconditionRequired, "precondition.required", "Name the webhook's ETag in If-Match.")
	case match == code.AnyVersion:
		return webhooks.AnyVersion, nil
	}
	return match, nil
}

// webhooksServed refuses every webhook route of a handler made without the webhooks' service.
func (a api) webhooksServed() error {
	if a.webhooks == nil {
		return notFound("webhook")
	}
	return nil
}

// listWebhooks reads the place's webhooks, or 304 while the caller holds them, after waiting for them to change as
// waits asks.
func listWebhooks[R any](ctx context.Context, a api, v webhooks.Viewer, orgID, repoID uuid.UUID, kind string, waits time.Duration, tag *IfNoneMatch,
	ok func(WebhookList, string) R, notModified func(string) R) (R, error) {
	return readList(ctx, waits, func(ctx context.Context) ([]webhooks.Webhook, error) {
		list, err := a.webhooks.List(ctx, v, orgID, repoID)
		return list, webhookFail(err, kind)
	}, func(ctx context.Context) (<-chan []webhooks.Webhook, error) {
		lists, err := a.webhooks.FollowList(ctx, v, orgID, repoID)
		return lists, webhookFail(err, kind)
	}, func(list []webhooks.Webhook) (R, bool, error) {
		body := WebhookList{Webhooks: nonNil(mapAll(list, webhook))}
		return listAnswer("webhooks", body, tag, func(etag string) R { return ok(body, etag) }, notModified)
	})
}

// ListWebhooks lists the organization's own webhooks; with If-None-Match and wait, it waits up to wait seconds for the
// list to change before it answers 304.
func (a api) ListWebhooks(ctx context.Context, req ListWebhooksRequestObject) (ListWebhooksResponseObject, error) {
	if err := a.webhooksServed(); err != nil {
		return nil, err
	}
	v, org, waits, err := a.orgList(ctx, req.Org, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return listWebhooks(ctx, a, v, org.ID, uuid.Nil, "organization", waits, req.Params.IfNoneMatch,
		func(body WebhookList, etag string) ListWebhooksResponseObject {
			return ListWebhooks200JSONResponse{Body: body, Headers: ListWebhooks200ResponseHeaders{ETag: etag}}
		}, func(etag string) ListWebhooksResponseObject {
			return ListWebhooks304Response{Headers: ListWebhooks304ResponseHeaders{ETag: etag}}
		})
}

// ListRepositoryWebhooks lists the repository's own webhooks, or 304 while the caller holds them, after waiting for
// them to change as wait asks.
func (a api) ListRepositoryWebhooks(ctx context.Context, req ListRepositoryWebhooksRequestObject) (ListRepositoryWebhooksResponseObject, error) {
	if err := a.webhooksServed(); err != nil {
		return nil, err
	}
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	waits, err := listWait(req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return listWebhooks(ctx, a, v, repo.OrgID, repo.ID, "repository", waits, req.Params.IfNoneMatch,
		func(body WebhookList, etag string) ListRepositoryWebhooksResponseObject {
			return ListRepositoryWebhooks200JSONResponse{Body: body, Headers: ListRepositoryWebhooks200ResponseHeaders{ETag: etag}}
		}, func(etag string) ListRepositoryWebhooksResponseObject {
			return ListRepositoryWebhooks304Response{Headers: ListRepositoryWebhooks304ResponseHeaders{ETag: etag}}
		})
}

// CreateWebhook adds a webhook to the organization's settings, and answers its signing secret, which no later read
// shows.
func (a api) CreateWebhook(ctx context.Context, req CreateWebhookRequestObject) (CreateWebhookResponseObject, error) {
	if err := a.webhooksServed(); err != nil {
		return nil, err
	}
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	s, err := a.webhooks.Create(ctx, v, org.ID, uuid.Nil, webhookInput(req.Body))
	if err != nil {
		return nil, webhookFail(err, "organization")
	}
	return CreateWebhook201JSONResponse{Body: signedWebhook(s),
		Headers: CreateWebhook201ResponseHeaders{ETag: webhookTag(s.Webhook), Location: webhookLocation(req.Org, s.Webhook)}}, nil
}

// CreateRepositoryWebhook adds a webhook to the repository's settings, and answers its signing secret, which no later
// read shows.
func (a api) CreateRepositoryWebhook(ctx context.Context, req CreateRepositoryWebhookRequestObject) (CreateRepositoryWebhookResponseObject, error) {
	if err := a.webhooksServed(); err != nil {
		return nil, err
	}
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	s, err := a.webhooks.Create(ctx, v, repo.OrgID, repo.ID, webhookInput(req.Body))
	if err != nil {
		return nil, webhookFail(err, "repository")
	}
	return CreateRepositoryWebhook201JSONResponse{Body: signedWebhook(s),
		Headers: CreateRepositoryWebhook201ResponseHeaders{ETag: webhookTag(s.Webhook), Location: webhookLocation(req.Org, s.Webhook)}}, nil
}

// GetWebhook answers one of the organization's webhooks, its repositories' included, or 304 while the caller holds
// its version.
func (a api) GetWebhook(ctx context.Context, req GetWebhookRequestObject) (GetWebhookResponseObject, error) {
	if err := a.webhooksServed(); err != nil {
		return nil, err
	}
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	w, err := a.webhooks.Get(ctx, v, org.ID, req.WebhookID)
	if err != nil {
		return nil, webhookFail(err, "webhook")
	}
	tag := webhookTag(w)
	if matches(req.Params.IfNoneMatch, tag) {
		return GetWebhook304Response{Headers: GetWebhook304ResponseHeaders{ETag: tag}}, nil
	}
	return GetWebhook200JSONResponse{Body: webhook(w), Headers: GetWebhook200ResponseHeaders{ETag: tag}}, nil
}

// ReplaceWebhook replaces a webhook's URL, events, body format and headers; a header named without a value keeps the
// value it has.
func (a api) ReplaceWebhook(ctx context.Context, req ReplaceWebhookRequestObject) (ReplaceWebhookResponseObject, error) {
	if err := a.webhooksServed(); err != nil {
		return nil, err
	}
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	match, err := webhookMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	change, err := webhookChange(req.Body)
	if err != nil {
		return nil, err
	}
	w, err := a.webhooks.Replace(ctx, v, org.ID, req.WebhookID, match, change)
	if err != nil {
		return nil, webhookFail(err, "webhook")
	}
	return ReplaceWebhook200JSONResponse{Body: webhook(w), Headers: ReplaceWebhook200ResponseHeaders{ETag: webhookTag(w)}}, nil
}

// DeleteWebhook deletes a webhook and its deliveries.
func (a api) DeleteWebhook(ctx context.Context, req DeleteWebhookRequestObject) (DeleteWebhookResponseObject, error) {
	if err := a.webhooksServed(); err != nil {
		return nil, err
	}
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	match, err := webhookMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	if err := a.webhooks.Delete(ctx, v, org.ID, req.WebhookID, match); err != nil {
		return nil, webhookFail(err, "webhook")
	}
	return DeleteWebhook204Response{}, nil
}

// ReplaceWebhookSigningSecret gives a webhook a new signing secret, and answers it once; the old one stops signing at
// once.
func (a api) ReplaceWebhookSigningSecret(ctx context.Context, req ReplaceWebhookSigningSecretRequestObject) (ReplaceWebhookSigningSecretResponseObject, error) {
	if err := a.webhooksServed(); err != nil {
		return nil, err
	}
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	s, err := a.webhooks.RotateSigningSecret(ctx, v, org.ID, req.WebhookID)
	if err != nil {
		return nil, webhookFail(err, "webhook")
	}
	return ReplaceWebhookSigningSecret200JSONResponse{Body: signedWebhook(s),
		Headers: ReplaceWebhookSigningSecret200ResponseHeaders{ETag: webhookTag(s.Webhook)}}, nil
}

// ListWebhookDeliveries lists a page of a webhook's deliveries, newest first, and links the next; 304 while the caller
// holds it, after waiting for it to change as wait asks.
func (a api) ListWebhookDeliveries(ctx context.Context, req ListWebhookDeliveriesRequestObject) (ListWebhookDeliveriesResponseObject, error) {
	if err := a.webhooksServed(); err != nil {
		return nil, err
	}
	var before webhooks.Cursor
	if req.Params.Cursor != nil {
		var err error
		if before.QueuedAt, before.ID, err = pageCursor(*req.Params.Cursor); err != nil {
			return nil, err
		}
	}
	limit := 0
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	v, org, waits, err := a.orgList(ctx, req.Org, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) (webhooks.DeliveryPage, error) {
		page, err := a.webhooks.Deliveries(ctx, v, org.ID, req.WebhookID, before, limit)
		return page, webhookFail(err, "webhook")
	}, func(ctx context.Context) (<-chan webhooks.DeliveryPage, error) {
		pages, err := a.webhooks.FollowDeliveries(ctx, v, org.ID, req.WebhookID, before, limit)
		return pages, webhookFail(err, "webhook")
	}, func(page webhooks.DeliveryPage) (ListWebhookDeliveriesResponseObject, bool, error) {
		body := WebhookDeliveryList{Deliveries: nonNil(mapAll(page.Deliveries, webhookDelivery))}
		link := nextDeliveries(page.Next, req.Params.Limit)
		return listAnswer("webhook-deliveries", body, req.Params.IfNoneMatch,
			func(etag string) ListWebhookDeliveriesResponseObject {
				return ListWebhookDeliveries200JSONResponse{Body: body, Headers: ListWebhookDeliveries200ResponseHeaders{ETag: etag, Link: link}}
			}, func(etag string) ListWebhookDeliveriesResponseObject {
				return ListWebhookDeliveries304Response{Headers: ListWebhookDeliveries304ResponseHeaders{ETag: etag}}
			})
	})
}

// nextDeliveries is the link to the page of deliveries after next, none when there is none, at the same limit.
func nextDeliveries(next webhooks.Cursor, limit *int) *string {
	if next == (webhooks.Cursor{}) {
		return nil
	}
	query := url.Values{"cursor": {strconv.FormatInt(next.QueuedAt.UnixMicro(), 10) + "." + next.ID.String()}}
	if limit != nil {
		query.Set("limit", strconv.Itoa(*limit))
	}
	link := `<?` + query.Encode() + `>; rel="next"`
	return &link
}
