package rest

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/webhooks"
	"cobranch.dev/internal/services/webhooks/webhookstest"
)

// withRecentEvents records three settled events of Acme's, a push to website's main two hours ago, a run on its
// feature half an hour ago and an issue changed ten minutes ago, below the horizon 20, with 20 and 24 running, and
// answers a cursor before them, read an hour ago.
func (f *orgFixture) withRecentEvents() string {
	event := func(transactionID int64, kind webhooks.Kind, branch string, age time.Duration) webhookstest.Recent {
		body := `{"id":"` + uuid.NewString() + `","kind":"` + string(kind) + `","organization":{"slug":"acme"},"repository":{"slug":"website"}}`
		return webhookstest.Recent{OrgID: f.acme.ID, RepoID: f.website.ID, Kind: kind, Branch: branch, RecordedAt: time.Now().Add(-age),
			RecordedEvent: webhooks.RecordedEvent{Position: webhooks.Position{TransactionID: transactionID, EventID: uuid.New()}, Event: json.RawMessage(body)}}
	}
	f.webhookStore.Recent = []webhookstest.Recent{event(10, webhooks.KindPush, "main", 2*time.Hour), event(11, webhooks.KindRunEnded, "feature", 30*time.Minute),
		event(12, webhooks.KindIssueChanged, "", 10*time.Minute)}
	f.webhookStore.Snapshot = webhooks.TransactionSnapshot{OldestRunningID: 20, RunningIDs: []int64{20, 24}, NextID: 25}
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
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "the organization's from now", viewer: olivia, method: "GET", path: eventsPath("webhook-events", "kind=push"), wantStatus: 200,
			checkAnswer: func(t *testing.T, _ *orgFixture, rec *httptest.ResponseRecorder) {
				got := decode[WebhookEventPage](t, rec.Body.Bytes())
				if len(got.Events) != 0 || got.Truncated || !strings.HasPrefix(got.Cursor, "20."+uuid.Nil.String()+".") || !strings.HasSuffix(got.Cursor, ".25.20-24") ||
					rec.Header().Get("Link") != "" {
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

func TestWebhookEventsSinceAPI(t *testing.T) {
	t.Parallel()
	since := func(at string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			f.withRecentEvents()
			return "/v1/orgs/acme/webhook-events?kind=push&since=" + url.QueryEscape(at)
		}
	}
	cutShort := func(t *testing.T, _ *orgFixture, body []byte) {
		if got := decode[WebhookEventPage](t, body); len(got.Events) != 0 || !got.Truncated || !strings.HasPrefix(got.Cursor, "20.") {
			t.Errorf("page = %s", body)
		}
	}
	runOrgCases(t, []orgCase{
		{name: "the organization's since a time, a full read linking the next from its cursor", viewer: olivia, method: "GET", wantStatus: 200,
			path: func(f *orgFixture) string {
				f.withRecentEvents()
				since := time.Now().Add(-time.Hour).UTC().Format(time.RFC3339)
				return "/v1/orgs/acme/webhook-events?kind=issue.changed&kind=push&kind=run.ended&limit=1&since=" + url.QueryEscape(since)
			},
			checkAnswer: func(t *testing.T, _ *orgFixture, rec *httptest.ResponseRecorder) {
				got := decode[WebhookEventPage](t, rec.Body.Bytes())
				if eventKinds(t, got) != "run.ended" || got.Truncated || !strings.HasPrefix(got.Cursor, "11.") {
					t.Errorf("page = %s", rec.Body)
				}
				want := "<?cursor=" + url.QueryEscape(got.Cursor) + "&kind=issue.changed&kind=push&kind=run.ended&limit=1>; rel=\"next\""
				if link := rec.Header().Get("Link"); link != want {
					t.Errorf("Link = %q, want %q", link, want)
				}
			}},
		{name: "a repository's branch's since a time", viewer: olivia, method: "GET", wantStatus: 200,
			path: func(f *orgFixture) string {
				f.withRecentEvents()
				since := time.Now().Add(-3 * time.Hour).UTC().Format(time.RFC3339)
				return "/v1/orgs/acme/repos/website/webhook-events?kind=push&kind=run.ended&branch=main&since=" + url.QueryEscape(since)
			},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[WebhookEventPage](t, body); eventKinds(t, got) != "push" || !strings.HasPrefix(got.Cursor, "20.") {
					t.Errorf("page = %s", body)
				}
			}},
		{name: "a time older than a day", viewer: olivia, method: "GET", wantStatus: 200,
			path: since(time.Now().Add(-25 * time.Hour).UTC().Format(time.RFC3339)), check: cutShort},
		{name: "the first time there is, Go's zero", viewer: olivia, method: "GET", wantStatus: 200, path: since("0001-01-01T00:00:00Z"), check: cutShort},
		{name: "a time beside a cursor", viewer: olivia, method: "GET",
			path: eventsPath("webhook-events", "kind=push&cursor=CURSOR&since=2026-12-24T10%3A00%3A00Z"), wantStatus: 400, wantCode: "event.since_with_cursor"},
		{name: "a time that isn't", viewer: olivia, method: "GET", path: eventsPath("webhook-events", "kind=push&since=yesterday"), wantStatus: 400},
	})
}

func TestWebhookEventsWaitAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a wait answers at once when events follow the cursor", viewer: olivia, method: "GET",
			path: eventsPath("webhook-events", "kind=push&cursor=CURSOR&waitSeconds=15"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[WebhookEventPage](t, body); eventKinds(t, got) != "push" {
					t.Errorf("page = %s", body)
				}
			}},
		{name: "a wait with no event after the cursor answers none once it ends", viewer: olivia, method: "GET",
			path: eventsPath("repos/website/webhook-events", "kind=push&branch=release&cursor=CURSOR&waitSeconds=1"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[WebhookEventPage](t, body); len(got.Events) != 0 || got.Truncated || !strings.HasPrefix(got.Cursor, "20.") {
					t.Errorf("page = %s", body)
				}
			}},
		{name: "a wait too long", viewer: olivia, method: "GET", path: eventsPath("webhook-events", "kind=push&cursor=CURSOR&waitSeconds=16"), wantStatus: 400,
			wantCode: "wait.invalid"},
		{name: "a wait too long to be a duration", viewer: olivia, method: "GET",
			path: eventsPath("webhook-events", "kind=push&cursor=CURSOR&waitSeconds=36028797018963968"), wantStatus: 400, wantCode: "wait.invalid"},
	})
}

func TestWebhookEventCursor(t *testing.T) {
	t.Parallel()
	readAt := time.UnixMicro(1_700_000_000_000_000)
	eventID := uuid.MustParse("01890a5d-ac96-774b-bcce-b302099a8057")
	tests := []struct {
		name   string
		cursor webhooks.EventCursor
		text   string
	}{
		{name: "after an event", cursor: webhooks.EventCursor{Position: webhooks.Position{TransactionID: 12, EventID: eventID}, ReadAt: readAt},
			text: "12." + eventID.String() + ".1700000000000000"},
		{name: "at now, with transactions running", cursor: webhooks.EventCursor{Position: webhooks.Position{TransactionID: 20},
			Unsettled: &webhooks.Unsettled{IDs: []int64{20, 24}, NextID: 25}, ReadAt: readAt},
			text: "20." + uuid.Nil.String() + ".1700000000000000.25.20-24"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			text := webhookEventCursorString(tt.cursor)
			got, err := webhookEventCursor(text)
			if text != tt.text || err != nil || !reflect.DeepEqual(got, tt.cursor) {
				t.Errorf("%+v as text = %q, read back as %+v, %v; want %q and the same cursor", tt.cursor, text, got, err, tt.text)
			}
		})
	}
	nilID := uuid.Nil.String()
	for _, text := range []string{"5.x.1", "5." + nilID, "5." + nilID + ".0", "-1." + nilID + ".1", "5." + nilID + ".1.9",
		"5." + nilID + ".1.5.5", "5." + nilID + ".1.9.4", "5." + nilID + ".1.9.9", "5." + nilID + ".1.9.7-6", "5." + nilID + ".1.9.6-6", "5." + nilID + ".1.9."} {
		if got, err := webhookEventCursor(text); err == nil {
			t.Errorf("webhookEventCursor(%q) = %+v, want cursor.invalid", text, got)
		}
	}
}
