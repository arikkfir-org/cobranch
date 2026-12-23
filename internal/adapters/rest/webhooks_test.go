package rest

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/auth/authtest"
	"cobranch.dev/internal/services/orgs/orgstest"
	"cobranch.dev/internal/services/webhooks"
	"cobranch.dev/internal/services/webhooks/webhookstest"
)

// setUpWebhooks gives the fixture the webhooks' service, on a store that sees the organizations', sealing in plain
// sight, and naming things under https://api.example.com.
func (f *orgFixture) setUpWebhooks(store *orgstest.Store) {
	f.webhookStore = webhookstest.NewStore(store)
	f.webhooks = webhooks.NewService(f.webhookStore, auth.NewAuthorizer(store), authtest.Sealer{}).WithRESTURL("https://api.example.com")
}

// withWebhooks adds Acme's claude, at version 1, with an Authorization header, and website's ci, at version 2, with
// three deliveries, and returns them.
func (f *orgFixture) withWebhooks() (claude, ci webhooks.Webhook) {
	claude = webhooks.Webhook{ID: uuid.New(), OrgID: f.acme.ID, URL: "https://api.anthropic.com/v1/claude_code/routines/trig_1/fire",
		Events: []webhooks.Kind{webhooks.KindReviewSubmitted}, BodyFormat: webhooks.BodyText, HeaderNames: []string{"Authorization"},
		SigningSecretHint: "abcd", CreatedBy: f.olivia.User.ID, CreatedAt: now, UpdatedBy: f.olivia.User.ID, UpdatedAt: now}
	headers, _ := authtest.Sealer{}.Seal([]byte(`{"Authorization": "Bearer sk-ant-oat01-x"}`), webhooks.HeadersAbout(claude.ID)) // the fake never fails
	f.webhookStore.Add(claude, headers, []byte("sealed"))
	ci = webhooks.Webhook{ID: uuid.New(), OrgID: f.acme.ID, RepoID: f.website.ID, URL: "https://ci.example.com/hook", Events: []webhooks.Kind{webhooks.KindPush},
		BodyFormat: webhooks.BodyEvent, Version: 2, CreatedAt: now, UpdatedAt: now}
	f.webhookStore.Add(ci, nil, []byte("sealed"))
	for i := range 3 {
		f.webhookStore.DeliveriesByWebhook[ci.ID] = append(f.webhookStore.DeliveriesByWebhook[ci.ID], webhooks.Delivery{ID: uuid.New(), EventID: uuid.New(),
			EventKind: webhooks.KindPush, Event: json.RawMessage(`{"kind": "push", "organization": {"slug": "acme"}, "repository": {"slug": "website"}}`),
			State: webhooks.DeliveryDelivered, QueuedAt: now.Add(-time.Duration(i) * time.Minute), AttemptCount: 1, StatusCode: 200, EndedAt: now})
	}
	return claude, ci
}

// webhookPath is the path of the webhook in Acme that pick chooses, after suffix.
func webhookPath(pick func(claude, ci webhooks.Webhook) webhooks.Webhook, suffix string) func(*orgFixture) string {
	return func(f *orgFixture) string {
		return "/v1/orgs/acme/webhooks/" + pick(f.withWebhooks()).ID.String() + suffix
	}
}

func claudeHook(claude, _ webhooks.Webhook) webhooks.Webhook { return claude }
func ciHook(_, ci webhooks.Webhook) webhooks.Webhook         { return ci }

func TestCreateWebhooksAPI(t *testing.T) {
	t.Parallel()
	routine := `{"url":"https://api.anthropic.com/v1/claude_code/routines/trig_2/fire","events":["review.submitted"],"bodyFormat":"text",` +
		`"headers":[{"name":"Authorization","value":"Bearer sk-ant-oat01-y"},{"name":"anthropic-version","value":"2023-06-01"}]}`
	runOrgCases(t, []orgCase{
		{name: "add one to the organization", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/webhooks"), body: routine, wantStatus: 201,
			wantHeader: http.Header{"Etag": []string{`"1"`}},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[SignedWebhook](t, body)
				if !strings.HasPrefix(got.SigningSecret, auth.PrefixWebhookSecret) || got.Webhook.RepositoryID != nil || got.Webhook.BodyFormat != "text" ||
					strings.Join(got.Webhook.HeaderNames, ",") != "Authorization,anthropic-version" || strings.Contains(string(body), "sk-ant-oat01-y") {
					t.Errorf("created %s", body)
				}
			}},
		{name: "add one to the repository", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/repos/website/webhooks"),
			body: `{"url":"https://ci.example.com/hook","events":["push","run.ended"]}`, wantStatus: 201,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				got := decode[SignedWebhook](t, body).Webhook
				if got.RepositoryID == nil || *got.RepositoryID != f.website.ID || got.BodyFormat != "event" || len(got.HeaderNames) != 0 ||
					!strings.Contains(string(body), `"branches":[]`) || !strings.Contains(string(body), `"issues":[]`) {
					t.Errorf("created %s", body)
				}
			}},
		{name: "add one watching a branch and an issue, copying a header", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/repos/website/webhooks"),
			bodyOf: func(f *orgFixture) string {
				claude, _ := f.withWebhooks()
				return `{"url":"https://hooks.example.com","events":["run.ended"],"branches":["live-3"],"issues":[7],` +
					`"headers":[{"name":"Authorization","fromWebhookID":"` + claude.ID.String() + `"}]}`
			}, wantStatus: 201,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				got := decode[SignedWebhook](t, body).Webhook
				headers, err := webhooks.OpenHeaders(authtest.Sealer{}, got.Id, f.webhookStore.Headers[got.Id])
				if strings.Join(got.Branches, ",") != "live-3" || len(got.Issues) != 1 || got.Issues[0] != 7 || strings.Join(got.HeaderNames, ",") != "Authorization" ||
					err != nil || headers["Authorization"] != "Bearer sk-ant-oat01-x" || strings.Contains(string(body), "sk-ant") {
					t.Errorf("created %s, headers %v, %v", body, headers, err)
				}
			}},
		{name: "add one copying a header of a webhook that isn't", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/webhooks"),
			body:       `{"url":"https://hooks.example.com","events":["push"],"headers":[{"name":"Authorization","fromWebhookID":"` + uuid.NewString() + `"}]}`,
			wantStatus: 400, wantCode: "webhook.header_copy_invalid"},
		{name: "add one watching a name no branch has", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/webhooks"),
			body: `{"url":"https://hooks.example.com","events":["push"],"branches":["a..b"]}`, wantStatus: 400, wantCode: "webhook.branches_invalid"},
		{name: "add one as a Member", viewer: maxim, method: "POST", path: fixed("/v1/orgs/acme/webhooks"), body: routine, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "add one from outside", viewer: nia, method: "POST", path: fixed("/v1/orgs/acme/webhooks"), body: routine, wantStatus: 404, wantCode: "organization.not_found"},
		{name: "add one over plain HTTP", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/webhooks"),
			body: `{"url":"http://hooks.example.com","events":["push"]}`, wantStatus: 400, wantCode: "webhook.url_invalid"},
		{name: "add one of an event Cobranch doesn't post", viewer: olivia, method: "POST", path: fixed("/v1/orgs/acme/webhooks"),
			body: `{"url":"https://hooks.example.com","events":["branch.created"]}`, wantStatus: 400},
	})
}

func TestReadWebhooksAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "list the organization's", viewer: olivia, method: "GET", path: func(f *orgFixture) string { f.withWebhooks(); return "/v1/orgs/acme/webhooks" },
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[WebhookList](t, body)
				if len(got.Webhooks) != 1 || got.Webhooks[0].SigningSecretHint != "abcd" || strings.Contains(string(body), "sk-ant") {
					t.Errorf("listed %s", body)
				}
			}},
		{name: "list the repository's", viewer: olivia, method: "GET", path: func(f *orgFixture) string { f.withWebhooks(); return "/v1/orgs/acme/repos/website/webhooks" },
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[WebhookList](t, body); len(got.Webhooks) != 1 || got.Webhooks[0].Url != "https://ci.example.com/hook" {
					t.Errorf("listed %s", body)
				}
			}},
		{name: "read one", viewer: olivia, method: "GET", path: webhookPath(ciHook, ""), wantStatus: 200, wantHeader: http.Header{"Etag": []string{`"2"`}}},
		{name: "read one the caller holds", viewer: olivia, method: "GET", path: webhookPath(ciHook, ""), header: http.Header{"If-None-Match": []string{`"2"`}},
			wantStatus: 304},
		{name: "read one as a Member", viewer: maxim, method: "GET", path: webhookPath(claudeHook, ""), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "read one that isn't", viewer: olivia, method: "GET", path: fixed("/v1/orgs/acme/webhooks/" + uuid.NewString()), wantStatus: 404, wantCode: "webhook.not_found"},
	})
}

func TestChangeWebhooksAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "replace one, keeping its header", viewer: olivia, method: "PUT", path: webhookPath(claudeHook, ""), header: ifMatchHeader(`"1"`),
			body: `{"url":"https://api.anthropic.com/v1/claude_code/routines/trig_3/fire","events":["review.submitted","message.posted"],"bodyFormat":"text",` +
				`"branches":["live-3"],"issues":[7],"headers":[{"name":"Authorization"}]}`,
			wantStatus: 200, wantHeader: http.Header{"Etag": []string{`"2"`}},
			check: func(t *testing.T, f *orgFixture, body []byte) {
				got := decode[Webhook](t, body)
				headers, err := webhooks.OpenHeaders(authtest.Sealer{}, got.Id, f.webhookStore.Headers[got.Id])
				if err != nil || headers["Authorization"] != "Bearer sk-ant-oat01-x" || len(got.Events) != 2 || strings.Join(got.Branches, ",") != "live-3" ||
					len(got.Issues) != 1 {
					t.Errorf("replaced %s, headers %v, %v", body, headers, err)
				}
			}},
		{name: "replace one without naming its body format", viewer: olivia, method: "PUT", path: webhookPath(claudeHook, ""), header: ifMatchHeader(`"1"`),
			body:       `{"url":"https://x.example.com","events":["push"],"branches":[],"issues":[],"headers":[{"name":"Authorization"}]}`,
			wantStatus: 400, wantCode: "webhook.body_format_invalid"},
		{name: "replace one without naming its headers", viewer: olivia, method: "PUT", path: webhookPath(claudeHook, ""), header: ifMatchHeader(`"1"`),
			body: `{"url":"https://x.example.com","events":["push"],"bodyFormat":"text"}`, wantStatus: 400, wantCode: "webhook.headers_invalid"},
		{name: "replace one, keeping the branches it watches and clearing its issues", viewer: olivia, method: "PUT", path: func(f *orgFixture) string {
			claude, _ := f.withWebhooks()
			stored := f.webhookStore.Webhooks[claude.ID]
			stored.Branches, stored.Issues = []string{"live-3"}, []int{7}
			f.webhookStore.Webhooks[claude.ID] = stored
			return "/v1/orgs/acme/webhooks/" + claude.ID.String()
		}, header: ifMatchHeader(`"1"`), body: `{"url":"https://x.example.com","events":["push"],"bodyFormat":"text","issues":[],"headers":[]}`, wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if !strings.Contains(string(body), `"branches":["live-3"]`) || !strings.Contains(string(body), `"issues":[]`) {
					t.Errorf("replaced %s", body)
				}
			}},
		{name: "replace one without If-Match", viewer: olivia, method: "PUT", path: webhookPath(claudeHook, ""),
			body: `{"url":"https://x.example.com","events":["push"],"branches":[],"issues":[],"bodyFormat":"event","headers":[]}`, wantStatus: 428, wantCode: "precondition.required"},
		{name: "replace one that changed", viewer: olivia, method: "PUT", path: webhookPath(ciHook, ""), header: ifMatchHeader(`"1"`),
			body: `{"url":"https://x.example.com","events":["push"],"branches":[],"issues":[],"bodyFormat":"event","headers":[]}`, wantStatus: 412, wantCode: "precondition.failed"},
		{name: "replace its signing secret", viewer: olivia, method: "POST", path: webhookPath(ciHook, "/signing-secret"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[SignedWebhook](t, body); !strings.HasPrefix(got.SigningSecret, auth.PrefixWebhookSecret) || got.Webhook.Version != 3 {
					t.Errorf("replaced %s", body)
				}
			}},
		{name: "delete one", viewer: olivia, method: "DELETE", path: webhookPath(ciHook, ""), header: ifMatchHeader("*"), wantStatus: 204},
		{name: "delete one without If-Match", viewer: olivia, method: "DELETE", path: webhookPath(ciHook, ""), wantStatus: 428, wantCode: "precondition.required"},
	})
}

func TestWebhookDeliveriesAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a page of its deliveries", viewer: olivia, method: "GET", path: webhookPath(ciHook, "/deliveries?limit=2"), wantStatus: 200,
			checkAnswer: func(t *testing.T, _ *orgFixture, rec *httptest.ResponseRecorder) {
				var got WebhookDeliveryList
				if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
					t.Fatal(err)
				}
				if len(got.Deliveries) != 2 || got.Deliveries[0].StatusCode == nil || *got.Deliveries[0].StatusCode != 200 ||
					!strings.Contains(string(got.Deliveries[0].Event), `"url":"https://api.example.com/v1/orgs/acme/repos/website"`) {
					t.Errorf("deliveries = %s", rec.Body)
				}
				if got.Deliveries[0].DueAt != nil || got.Deliveries[0].EndedAt == nil {
					t.Errorf("a delivered one = %s, want it ended without a next try", rec.Body)
				}
				if link := rec.Header().Get("Link"); !strings.HasPrefix(link, "<?cursor=") || !strings.Contains(link, "limit=2") {
					t.Errorf("Link = %q", link)
				}
			}},
		{name: "a page from a cursor that isn't", viewer: olivia, method: "GET", path: webhookPath(ciHook, "/deliveries?cursor=x"), wantStatus: 400, wantCode: "cursor.invalid"},
		{name: "its deliveries as a Reader", viewer: maxim, method: "GET", path: webhookPath(ciHook, "/deliveries"), wantStatus: 404, wantCode: "webhook.not_found"},
	})
}
