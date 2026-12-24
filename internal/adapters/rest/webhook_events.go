package rest

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/webhooks"
)

// ListOrganizationWebhookEvents reads the organization's events of the kinds asked for after the cursor or since the
// time, its repositories' among them, and links the next read when this one is full.
func (a api) ListOrganizationWebhookEvents(ctx context.Context, req ListOrganizationWebhookEventsRequestObject) (ListOrganizationWebhookEventsResponseObject,
	error) {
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
	body, link, err := a.webhookEvents(ctx, v, org.ID, uuid.Nil, "organization", webhookEventsQuery{kinds: req.Params.Kind, cursor: req.Params.Cursor,
		since: req.Params.Since, limit: req.Params.Limit, wait: req.Params.WaitSeconds})
	if err != nil {
		return nil, err
	}
	return ListOrganizationWebhookEvents200JSONResponse{Body: body, Headers: ListOrganizationWebhookEvents200ResponseHeaders{Link: link}}, nil
}

// ListRepositoryWebhookEvents reads the repository's events of the kinds asked for after the cursor or since the time,
// or only those of one of its branches, and links the next read when this one is full.
func (a api) ListRepositoryWebhookEvents(ctx context.Context, req ListRepositoryWebhookEventsRequestObject) (ListRepositoryWebhookEventsResponseObject, error) {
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
	body, link, err := a.webhookEvents(ctx, v, repo.OrgID, repo.ID, "repository", webhookEventsQuery{kinds: req.Params.Kind, branch: req.Params.Branch,
		cursor: req.Params.Cursor, since: req.Params.Since, limit: req.Params.Limit, wait: req.Params.WaitSeconds})
	if err != nil {
		return nil, err
	}
	return ListRepositoryWebhookEvents200JSONResponse{Body: body, Headers: ListRepositoryWebhookEvents200ResponseHeaders{Link: link}}, nil
}

// webhookEventsQuery is an events read's parameters as the request carries them.
type webhookEventsQuery struct {
	kinds          []WebhookEventKind
	branch, cursor *string
	since          *time.Time
	limit, wait    *int
}

// webhookEvents reads the events q asks for of the organization (repoID uuid.Nil) or of one of its repositories, kind
// naming which for a 404, as the API answers them, and the link to the next read when this one is full. A read from a
// cursor or a time waits up to q's wait for an event when it finds none yet.
func (a api) webhookEvents(ctx context.Context, v webhooks.Viewer, orgID, repoID uuid.UUID, kind string, q webhookEventsQuery) (WebhookEventPage, *string,
	error) {
	query := webhooks.EventQuery{Kinds: mapAll(q.kinds, func(k WebhookEventKind) webhooks.Kind { return webhooks.Kind(k) }), Branch: deref(q.branch),
		Since: deref(q.since), Limit: deref(q.limit)}
	if q.since != nil && q.since.IsZero() {
		// Year 1's first moment is Go's zero time, which the service reads as no time: the nanosecond after it is as old.
		query.Since = q.since.Add(time.Nanosecond)
	}
	if q.wait != nil {
		// The seconds are checked before they become a duration, which a huge number would overflow.
		if *q.wait < 0 || *q.wait > int(maxWait/time.Second) {
			return WebhookEventPage{}, nil, refuse(http.StatusBadRequest, "wait.invalid", "A read waits 0 to 15 seconds for an event.")
		}
		query.Wait = time.Duration(*q.wait) * time.Second
	}
	if q.cursor != nil {
		cursor, err := webhookEventCursor(*q.cursor)
		if err != nil {
			return WebhookEventPage{}, nil, err
		}
		query.Cursor = cursor
	}
	page, err := a.webhooks.Events(ctx, v, orgID, repoID, query)
	if err != nil {
		return WebhookEventPage{}, nil, webhookEventsFail(err, kind)
	}
	cursor := webhookEventCursorString(page.Cursor)
	body := WebhookEventPage{Events: nonNil(page.Events), Cursor: cursor, Truncated: page.Truncated}
	if !page.Full {
		return body, nil, nil
	}
	next := url.Values{"cursor": {cursor}}
	for _, k := range query.Kinds {
		next.Add("kind", string(k))
	}
	if query.Branch != "" {
		next.Set("branch", query.Branch)
	}
	if q.limit != nil {
		next.Set("limit", strconv.Itoa(*q.limit))
	}
	link := `<?` + next.Encode() + `>; rel="next"`
	return body, &link, nil
}

// webhookEventsFail maps an events read's errors to the API's, kind naming what a 404 didn't find.
func webhookEventsFail(err error, kind string) error {
	switch {
	case errors.Is(err, webhooks.ErrNotFound):
		return notFound(kind)
	case errors.Is(err, webhooks.ErrEventsUnreadable):
		return refuse(http.StatusForbidden, "event.forbidden",
			"You may not read all that these events carry: they take repo.read where they happen, of your own, and issue.changed and message.posted take issues.read there.")
	}
	return fail(err, kind)
}

// webhookEventCursorString is c as a read's cursor carries it, joined by dots: its transaction's ID, its event's ID and
// when it was read, in microseconds since the epoch, then, while it names unsettled transactions, the next
// transaction's ID and theirs, joined by dashes.
func webhookEventCursorString(c webhooks.EventCursor) string {
	s := strconv.FormatInt(c.TransactionID, 10) + "." + c.EventID.String() + "." + strconv.FormatInt(c.ReadAt.UnixMicro(), 10)
	if c.Unsettled == nil {
		return s
	}
	ids := make([]string, 0, len(c.Unsettled.IDs))
	for _, id := range c.Unsettled.IDs {
		ids = append(ids, strconv.FormatInt(id, 10))
	}
	return s + "." + strconv.FormatInt(c.Unsettled.NextID, 10) + "." + strings.Join(ids, "-")
}

// webhookEventCursor is the cursor s carries (webhookEventCursorString); 400 cursor.invalid for one no read answered.
func webhookEventCursor(s string) (webhooks.EventCursor, error) {
	invalid := refuse(http.StatusBadRequest, "cursor.invalid", "Start from the cursor the previous read answered.")
	parts := strings.Split(s, ".")
	if len(parts) != 3 && len(parts) != 5 {
		return webhooks.EventCursor{}, invalid
	}
	transactionID, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || transactionID < 0 {
		return webhooks.EventCursor{}, invalid
	}
	eventID, err := uuid.Parse(parts[1])
	if err != nil {
		return webhooks.EventCursor{}, invalid
	}
	micros, err := strconv.ParseInt(parts[2], 10, 64)
	if err != nil || micros < 1 {
		return webhooks.EventCursor{}, invalid
	}
	cursor := webhooks.EventCursor{Position: webhooks.Position{TransactionID: transactionID, EventID: eventID}, ReadAt: time.UnixMicro(micros)}
	if len(parts) == 5 {
		if cursor.Unsettled, err = unsettledTransactions(transactionID, parts[3], parts[4]); err != nil {
			return webhooks.EventCursor{}, invalid
		}
	}
	return cursor, nil
}

// unsettledTransactions is the unsettled transactions a cursor at transactionID names: the next transaction's ID,
// above it, and theirs, joined by dashes, ascending, from it and below the next one's. An error for any other.
func unsettledTransactions(transactionID int64, next, joined string) (*webhooks.Unsettled, error) {
	nextID, err := strconv.ParseInt(next, 10, 64)
	if err != nil || nextID <= transactionID {
		return nil, errors.New("the next transaction is not past the cursor's")
	}
	unsettled := &webhooks.Unsettled{NextID: nextID}
	for _, part := range strings.Split(joined, "-") {
		id, err := strconv.ParseInt(part, 10, 64)
		if err != nil || id < transactionID || id >= nextID || len(unsettled.IDs) > 0 && id <= unsettled.IDs[len(unsettled.IDs)-1] {
			return nil, errors.New("a transaction is out of order or out of range")
		}
		unsettled.IDs = append(unsettled.IDs, id)
	}
	return unsettled, nil
}
