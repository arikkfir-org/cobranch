package rest

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/webhooks"
	"cobranch.dev/internal/services/webhooks/webhookstest"
)

// withRecentEvents records three settled events of Acme's, a push to website's main, a run on its feature and an
// issue changed, below the horizon 20, and answers a cursor before them, read an hour ago.
func (f *orgFixture) withRecentEvents() string {
	event := func(transactionID int64, kind webhooks.Kind, branch string) webhookstest.Recent {
		body := `{"id":"` + uuid.NewString() + `","kind":"` + string(kind) + `","organization":{"slug":"acme"},"repository":{"slug":"website"}}`
		return webhookstest.Recent{OrgID: f.acme.ID, RepoID: f.website.ID, Kind: kind, Branch: branch,
			RecordedEvent: webhooks.RecordedEvent{Position: webhooks.Position{TransactionID: transactionID, EventID: uuid.New()}, Event: json.RawMessage(body)}}
	}
	f.webhookStore.Recent = []webhookstest.Recent{event(10, webhooks.KindPush, "main"), event(11, webhooks.KindRunEnded, "feature"),
		event(12, webhooks.KindIssueChanged, "")}
	f.webhookStore.Horizon = 20
	return url.QueryEscape(webhookEventCursorString(webhooks.EventCursor{Position: webhooks.Position{TransactionID: 5}, ReadAt: time.Now().Add(-time.Hour)}))
}

// eventsPath is the path under Acme, after the cursor withRecentEvents answers when query asks for one.
func eventsPath(path, query string) func(*orgFixture) string {
	return func(f *orgFixture) string {
		cursor := f.withRecentEvents()
		return "/v1/orgs/acme/" + path + "?" + strings.ReplaceAll(query, "CURSOR", cursor)
	}
}

// eventKinds are the kinds of the events of page, in order.
func eventKinds(t *testing.T, page WebhookEventPage) string {
	t.Helper()
	kinds := make([]string, 0, len(page.Events))
	for _, e := range page.Events {
		var got struct {
			Kind string `json:"kind"`
		}
		if err := json.Unmarshal(e, &got); err != nil {
			t.Fatal(err)
		}
		kinds = append(kinds, got.Kind)
	}
	return strings.Join(kinds, ",")
}

func TestWebhookEventsAPI(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "the organization's from now", viewer: olivia, method: "GET", path: eventsPath("webhook-events", "kind=push"), wantStatus: 200,
			checkAnswer: func(t *testing.T, _ *orgFixture, rec *httptest.ResponseRecorder) {
				got := decode[WebhookEventPage](t, rec.Body.Bytes())
				if len(got.Events) != 0 || got.Truncated || !strings.HasPrefix(got.Cursor, "20."+uuid.Nil.String()+".") || rec.Header().Get("Link") != "" {
					t.Errorf("page = %s, Link %q", rec.Body, rec.Header().Get("Link"))
				}
			}},
		{name: "the organization's after a cursor, a full read linking the next", viewer: olivia, method: "GET",
			path: eventsPath("webhook-events", "kind=issue.changed&kind=push&kind=run.ended&limit=2&cursor=CURSOR"), wantStatus: 200,
			checkAnswer: func(t *testing.T, _ *orgFixture, rec *httptest.ResponseRecorder) {
				got := decode[WebhookEventPage](t, rec.Body.Bytes())
				if eventKinds(t, got) != "push,run.ended" || !strings.HasPrefix(got.Cursor, "11.") ||
					!strings.Contains(string(got.Events[0]), `"url":"https://api.example.com/v1/orgs/acme/repos/website"`) {
					t.Errorf("page = %s", rec.Body)
				}
				link := rec.Header().Get("Link")
				want := "<?cursor=" + url.QueryEscape(got.Cursor) + "&kind=issue.changed&kind=push&kind=run.ended&limit=2>; rel=\"next\""
				if link != want {
					t.Errorf("Link = %q, want %q", link, want)
				}
			}},
		{name: "a repository's branch's", viewer: olivia, method: "GET",
			path: eventsPath("repos/website/webhook-events", "kind=push&kind=run.ended&branch=feature&cursor=CURSOR"), wantStatus: 200,
			checkAnswer: func(t *testing.T, _ *orgFixture, rec *httptest.ResponseRecorder) {
				got := decode[WebhookEventPage](t, rec.Body.Bytes())
				if eventKinds(t, got) != "run.ended" || !strings.HasPrefix(got.Cursor, "20.") || rec.Header().Get("Link") != "" {
					t.Errorf("page = %s", rec.Body)
				}
			}},
		{name: "a cursor older than a day", viewer: olivia, method: "GET", wantStatus: 200,
			path: func(f *orgFixture) string {
				f.withRecentEvents()
				old := webhookEventCursorString(webhooks.EventCursor{Position: webhooks.Position{TransactionID: 5}, ReadAt: time.Now().Add(-25 * time.Hour)})
				return "/v1/orgs/acme/webhook-events?kind=push&cursor=" + url.QueryEscape(old)
			},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[WebhookEventPage](t, body); len(got.Events) != 0 || !got.Truncated || !strings.HasPrefix(got.Cursor, "20.") {
					t.Errorf("page = %s", body)
				}
			}},
		{name: "a cursor that isn't", viewer: olivia, method: "GET", path: eventsPath("webhook-events", "kind=push&cursor=5.x.1"), wantStatus: 400,
			wantCode: "cursor.invalid"},
		{name: "without a kind", viewer: olivia, method: "GET", path: eventsPath("webhook-events", ""), wantStatus: 400},
		{name: "a branch on two lines", viewer: olivia, method: "GET", path: eventsPath("repos/website/webhook-events", "kind=push&branch=a%0Ab"), wantStatus: 400,
			wantCode: "event.branch_invalid"},
		{name: "from outside", viewer: nia, method: "GET", path: eventsPath("webhook-events", "kind=push"), wantStatus: 404, wantCode: "organization.not_found"},
		{name: "issues' events as a Member who reads no repository", viewer: maxim, method: "GET", path: eventsPath("webhook-events", "kind=issue.changed"),
			wantStatus: 403, wantCode: "event.forbidden"},
	})
}
