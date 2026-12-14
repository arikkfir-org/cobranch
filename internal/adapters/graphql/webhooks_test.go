package graphql

import (
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/auth/authtest"
	"cobranch.dev/internal/services/webhooks"
)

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

// onClaude is a mutation of field on the fixture's webhook claude, with args after its IDs and selection after them.
func onClaude(field, args, selection string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		claude, _ := f.withWebhooks()
		return `mutation { ` + field + `(organizationID: "` + f.acme.ID.String() + `", id: "` + claude.ID.String() + `"` + args + `)` + selection + ` }`
	}
}

// guestMaintainer makes Nia a Guest of Acme who maintains website: she manages its webhooks, but reads none of its
// issues.
func guestMaintainer(f *orgFixture) *auth.Authentication {
	f.store.AddMember(f.acme.ID, f.nia.User.ID, auth.RoleGuest)
	f.store.Grant(f.nia.User.ID, auth.RoleMaintainer, auth.ScopeRepository, f.website.ID)
	return &f.nia
}

// createWebhook is a mutation that adds a webhook to website with input, answering its events.
func createWebhook(input string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		return `mutation { createWebhook(organizationID: "` + f.acme.ID.String() + `", repositoryID: "` + f.website.ID.String() + `", input: ` + input + `) { webhook { events } } }`
	}
}

// deliveriesOf is a query of a page of ci's deliveries, with args.
func deliveriesOf(args string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		f.withWebhooks()
		return `{ organization(slug: "acme") { repository(slug: "website") { webhooks { deliveries` + args +
			` { deliveries { eventKind state statusCode dueAt endedAt event } nextCursor } } } } }`
	}
}

func TestCreateWebhooks(t *testing.T) {
	routine := `{url: "https://api.anthropic.com/v1/claude_code/routines/trig_2/fire", events: [REVIEW_SUBMITTED], bodyFormat: TEXT, ` +
		`headers: [{name: "Authorization", value: "Bearer sk-ant-oat01-y"}]}`
	runOrgCases(t, []orgCase{
		{name: "add one to the organization", viewer: olivia, document: func(f *orgFixture) string {
			return `mutation { createWebhook(organizationID: "` + f.acme.ID.String() + `", input: ` + routine +
				`) { webhook { repositoryID events bodyFormat headerNames version } signingSecret } }`
		}, want: []string{`"repositoryID":null,"events":["REVIEW_SUBMITTED"],"bodyFormat":"TEXT","headerNames":["Authorization"],"version":1`, `"signingSecret":"cbw_`},
			check: func(t *testing.T, _ *orgFixture, body string) {
				if strings.Contains(body, "sk-ant-oat01-y") {
					t.Errorf("body = %s, want no header's value in it", body)
				}
			}},
		{name: "add one to a repository, its body the event by default", viewer: olivia, document: func(f *orgFixture) string {
			return `mutation { createWebhook(organizationID: "` + f.acme.ID.String() + `", repositoryID: "` + f.website.ID.String() +
				`", input: {url: "https://ci.example.com/hook", events: [PUSH]}) { webhook { repositoryID bodyFormat headerNames } } }`
		}, check: func(t *testing.T, f *orgFixture, body string) {
			if want := `"repositoryID":"` + f.website.ID.String() + `","bodyFormat":"EVENT","headerNames":[]`; !strings.Contains(body, want) {
				t.Errorf("body = %s, want %s in it", body, want)
			}
		}},
		{name: "add one as a Member", viewer: maxim, document: func(f *orgFixture) string {
			return `mutation { createWebhook(organizationID: "` + f.acme.ID.String() + `", input: ` + routine + `) { signingSecret } }`
		}, wantCode: forbidden},
		{name: "add one that carries issues, as a Guest who maintains the repository", viewer: guestMaintainer,
			document: createWebhook(`{url: "https://ci.example.com/hook", events: [PUSH, ISSUE_CHANGED]}`), wantCode: forbidden, wantReason: "webhook.events_forbidden"},
		{name: "add one of pushes, as a Guest who maintains the repository", viewer: guestMaintainer,
			document: createWebhook(`{url: "https://ci.example.com/hook", events: [PUSH]}`), want: []string{`"events":["PUSH"]`}},
		{name: "add one with an event that isn't", viewer: olivia, document: createWebhook(`{url: "https://ci.example.com/hook", events: [TAGGED]}`),
			wantCode: "GRAPHQL_VALIDATION_FAILED"},
	})
}

func TestWebhookReadsAndChanges(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "list the organization's and a repository's", viewer: olivia, document: func(f *orgFixture) string {
			f.withWebhooks()
			return `{ organization(slug: "acme") { webhooks { url events headerNames signingSecretHint } repository(slug: "website") { webhooks { url version } } } }`
		}, want: []string{
			`"webhooks":[{"url":"https://api.anthropic.com/v1/claude_code/routines/trig_1/fire","events":["REVIEW_SUBMITTED"],"headerNames":["Authorization"],"signingSecretHint":"abcd"}]`,
			`"webhooks":[{"url":"https://ci.example.com/hook","version":2}]`}},
		{name: "list the organization's as a Member", viewer: maxim, document: func(f *orgFixture) string {
			f.withWebhooks()
			return `{ organization(slug: "acme") { webhooks { url } } }`
		}, wantCode: forbidden},
		{name: "change one, keeping a header's value", viewer: olivia,
			document: onClaude("updateWebhook", `, input: {url: "https://example.com/hook", events: [BRANCH_MERGED], bodyFormat: EVENT, headers: [{name: "Authorization"}]}, expectedVersion: 1`,
				` { url events bodyFormat headerNames version }`),
			want: []string{`"url":"https://example.com/hook","events":["BRANCH_MERGED"],"bodyFormat":"EVENT","headerNames":["Authorization"],"version":2`},
			check: func(t *testing.T, f *orgFixture, _ string) {
				for id := range f.webhookStore.Webhooks {
					if sealed := string(f.webhookStore.Headers[id]); f.webhookStore.Webhooks[id].RepoID == uuid.Nil && !strings.Contains(sealed, "sk-ant-oat01-x") {
						t.Errorf("sealed headers = %s, want the Authorization header's value kept", sealed)
					}
				}
			}},
		{name: "change one that changed", viewer: olivia,
			document: onClaude("updateWebhook", `, input: {url: "https://example.com/hook", events: [PUSH], bodyFormat: EVENT, headers: []}, expectedVersion: 7`, ` { version }`),
			wantCode: conflict, wantReason: "precondition.failed"},
		{name: "change one to carry issues, as a Guest who maintains the repository", viewer: guestMaintainer, document: func(f *orgFixture) string {
			_, ci := f.withWebhooks()
			return `mutation { updateWebhook(organizationID: "` + f.acme.ID.String() + `", id: "` + ci.ID.String() +
				`", input: {url: "https://ci.example.com/hook", events: [MESSAGE_POSTED], bodyFormat: EVENT, headers: []}) { version } }`
		}, wantCode: forbidden, wantReason: "webhook.events_forbidden"},
		{name: "replace its signing secret", viewer: olivia, document: onClaude("replaceWebhookSigningSecret", ``, ` { webhook { version } signingSecret }`),
			want: []string{`"version":2`, `"signingSecret":"cbw_`}},
		{name: "delete one", viewer: olivia, document: onClaude("deleteWebhook", `, expectedVersion: 1`, ``), want: []string{`"deleteWebhook":true`},
			check: func(t *testing.T, f *orgFixture, _ string) {
				if len(f.webhookStore.Webhooks) != 1 {
					t.Errorf("webhooks = %v, want only ci", f.webhookStore.Webhooks)
				}
			}},
		{name: "delete one that isn't", viewer: olivia, document: func(f *orgFixture) string {
			return `mutation { deleteWebhook(organizationID: "` + f.acme.ID.String() + `", id: "` + uuid.NewString() + `") }`
		}, wantCode: notFound, wantReason: "webhook.not_found"},
	})
}

func TestWebhookDeliveries(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "a page of its deliveries", viewer: olivia, document: deliveriesOf(`(first: 2)`),
			want: []string{`"eventKind":"PUSH","state":"DELIVERED","statusCode":200,"dueAt":null,"endedAt":"2026-`,
				`"url":"https://api.example.com/v1/orgs/acme/repos/website"`, `"nextCursor":"`}},
		{name: "the last page of its deliveries", viewer: olivia, document: deliveriesOf(``), want: []string{`"nextCursor":null`}},
		{name: "a page of no deliveries", viewer: olivia, document: deliveriesOf(`(first: 0)`), wantCode: badUserInput, wantReason: "limit.invalid"},
	})
}
