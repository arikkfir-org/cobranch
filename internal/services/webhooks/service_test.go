package webhooks_test

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/auth/authtest"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/orgs/orgstest"
	"cobranch.dev/internal/services/webhooks"
	"cobranch.dev/internal/services/webhooks/webhookstest"
)

// fixture is Acme, with Olivia its Owner, Max a Member who maintains website and Gwen a Guest who reads its code but
// none of its issues; Nia belongs nowhere. Acme keeps one webhook, claude, with an Authorization header, and website
// one, ci.
type fixture struct {
	orgs                   *orgstest.Store
	store                  *webhookstest.Store
	service                *webhooks.Service
	acme, website          uuid.UUID
	olivia, max, gwen, nia webhooks.Viewer
	claude, ci             webhooks.Webhook
	claudeHeaders          []byte
}

func user(name string) webhooks.Viewer {
	return webhooks.Viewer{Principal: auth.Principal{ID: uuid.New(), Kind: auth.KindUser, DisplayName: name}}
}

// sealedHeaders are headers as authtest.Sealer seals them for the webhook id.
func sealedHeaders(t *testing.T, id uuid.UUID, headers map[string]string) []byte {
	t.Helper()
	plain, err := json.Marshal(headers)
	if err != nil {
		t.Fatal(err)
	}
	sealed, err := authtest.Sealer{}.Seal(plain, webhooks.HeadersAbout(id))
	if err != nil {
		t.Fatal(err)
	}
	return sealed
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	o := orgstest.NewStore()
	s := webhookstest.NewStore(o)
	f := &fixture{orgs: o, store: s, service: webhooks.NewService(s, auth.NewAuthorizer(o), authtest.Sealer{}).WithRESTURL("https://api.example.com"),
		acme: uuid.New(), website: uuid.New()}
	f.olivia, f.max, f.gwen, f.nia = user("Olivia"), user("Max"), user("Gwen"), user("Nia")
	for _, v := range []webhooks.Viewer{f.olivia, f.max, f.gwen, f.nia} {
		o.AddUser(v.ID, v.DisplayName)
	}
	o.Orgs[f.acme] = orgs.Organization{ID: f.acme, Slug: "acme"}
	o.Repos[f.website] = f.acme
	o.AddMember(f.acme, f.olivia.ID, auth.RoleOwner)
	o.AddMember(f.acme, f.max.ID, auth.RoleMember)
	o.AddMember(f.acme, f.gwen.ID, auth.RoleGuest)
	o.Grant(f.max.ID, auth.RoleMaintainer, auth.ScopeRepository, f.website)
	coder := orgs.Role{ID: uuid.New(), Name: "Coder", Permissions: []string{"repo.read"}}
	o.RepositoryRoles = append(o.RepositoryRoles, coder)
	o.Grant(f.gwen.ID, coder.ID, auth.ScopeRepository, f.website)
	f.claude = webhooks.Webhook{ID: uuid.New(), OrgID: f.acme, URL: "https://api.anthropic.com/v1/claude_code/routines/trig_1/fire",
		Events: []webhooks.Kind{webhooks.KindReviewSubmitted}, BodyFormat: webhooks.BodyText, HeaderNames: []string{"Authorization", "anthropic-version"}}
	f.claudeHeaders = sealedHeaders(t, f.claude.ID, map[string]string{"Authorization": "Bearer sk-ant-oat01-x", "anthropic-version": "2023-06-01"})
	s.Add(f.claude, f.claudeHeaders, []byte("sealed"))
	f.ci = webhooks.Webhook{ID: uuid.New(), OrgID: f.acme, RepoID: f.website, URL: "https://ci.example.com/hook", Events: []webhooks.Kind{webhooks.KindPush},
		BodyFormat: webhooks.BodyEvent, Version: 2}
	s.Add(f.ci, nil, []byte("sealed"))
	return f
}

// issueEvents are the events that carry an issue: its changes, and the messages of its chat.
var issueEvents = []webhooks.Kind{webhooks.KindMessagePosted, webhooks.KindIssueChanged}

// hookKeeper is a member of Acme whose custom role manages webhooks but reads none of its repositories.
func (f *fixture) hookKeeper() webhooks.Viewer {
	keeper := orgs.Role{ID: uuid.New(), Name: "Hook keeper", Permissions: []string{"org.view", "org.read", "webhooks.manage"}}
	f.orgs.RoleList = append(f.orgs.RoleList, keeper)
	v := user("Kim")
	f.orgs.AddMember(f.acme, v.ID, keeper.ID)
	return v
}

// guestMaintainer is Gwen once a custom role lets her manage website's webhooks too: she reads its code, but none of
// its issues.
func (f *fixture) guestMaintainer() webhooks.Viewer {
	keeper := orgs.Role{ID: uuid.New(), Name: "Website keeper", Permissions: []string{"repo.read", "repo.manage", "webhooks.manage"}}
	f.orgs.RepositoryRoles = append(f.orgs.RepositoryRoles, keeper)
	f.orgs.Grant(f.gwen.ID, keeper.ID, auth.ScopeRepository, f.website)
	return f.gwen
}

// manageCase is an operation of the service on the fixture, and the error it should answer.
type manageCase struct {
	name    string
	run     func(context.Context, *testing.T, *fixture) error
	wantErr error
}

// passed is err as the service answered it, which a case hands back for runManageCases to judge.
func passed(err error) error { return err }

func runManageCases(t *testing.T, tests []manageCase) {
	t.Helper()
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			err := tc.run(t.Context(), t, f)
			var verr *auth.ValidationError
			switch {
			case tc.wantErr == nil:
				if err != nil {
					t.Fatalf("err = %v", err)
				}
			case errors.As(tc.wantErr, &verr):
				if !errors.As(err, &verr) || verr.Code != tc.wantErr.(*auth.ValidationError).Code {
					t.Fatalf("err = %v, want %v", err, tc.wantErr)
				}
			case !errors.Is(err, tc.wantErr):
				t.Fatalf("err = %v, want %v", err, tc.wantErr)
			}
		})
	}
}

func TestReadWebhooks(t *testing.T) {
	t.Parallel()
	runManageCases(t, []manageCase{
		{name: "an Owner lists the organization's", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			list, err := f.service.List(ctx, f.olivia, f.acme, uuid.Nil)
			if err == nil && (len(list) != 1 || list[0].ID != f.claude.ID) {
				t.Errorf("list = %+v", list)
			}
			return passed(err)
		}},
		{name: "a Maintainer lists the repository's", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			list, err := f.service.List(ctx, f.max, f.acme, f.website)
			if err == nil && (len(list) != 1 || list[0].ID != f.ci.ID) {
				t.Errorf("list = %+v", list)
			}
			return passed(err)
		}},
		{name: "a Maintainer may not list the organization's", wantErr: auth.ErrForbidden, run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			_, err := f.service.List(ctx, f.max, f.acme, uuid.Nil)
			return passed(err)
		}},
		{name: "a Reader may not list the repository's", wantErr: auth.ErrForbidden, run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			_, err := f.service.List(ctx, f.gwen, f.acme, f.website)
			return passed(err)
		}},
		{name: "a stranger finds no organization", wantErr: webhooks.ErrNotFound, run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			_, err := f.service.List(ctx, f.nia, f.acme, uuid.Nil)
			return passed(err)
		}},
		{name: "a Maintainer reads one of the repository's", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			w, err := f.service.Get(ctx, f.max, f.acme, f.ci.ID)
			if err == nil && w.URL != f.ci.URL {
				t.Errorf("webhook = %+v", w)
			}
			return passed(err)
		}},
		{name: "a Maintainer may not read the organization's", wantErr: auth.ErrForbidden, run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			_, err := f.service.Get(ctx, f.max, f.acme, f.claude.ID)
			return passed(err)
		}},
		{name: "one of another organization", wantErr: webhooks.ErrNotFound, run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			_, err := f.service.Get(ctx, f.olivia, uuid.New(), f.claude.ID)
			return passed(err)
		}},
	})
}

func TestCreateWebhooks(t *testing.T) {
	t.Parallel()
	routine := webhooks.Input{URL: "https://api.anthropic.com/v1/claude_code/routines/trig_2/fire", Events: []webhooks.Kind{webhooks.KindReviewSubmitted},
		BodyFormat: webhooks.BodyText, Headers: []webhooks.Header{{Name: "Authorization", Value: "Bearer sk-ant-oat01-y"}}}
	runManageCases(t, []manageCase{
		{name: "an Owner adds one to the organization, signed", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			signed, err := f.service.Create(ctx, f.olivia, f.acme, uuid.Nil, routine)
			if err != nil {
				return passed(err)
			}
			if !strings.HasPrefix(signed.SigningSecret, auth.PrefixWebhookSecret) || signed.SigningSecretHint != auth.Hint(signed.SigningSecret) ||
				!slices.Equal(signed.HeaderNames, []string{"Authorization"}) || signed.CreatedBy != f.olivia.ID {
				t.Errorf("signed = %+v", signed)
			}
			secret, err := authtest.Sealer{}.Open(f.store.Secrets[signed.ID], webhooks.SigningSecretAbout(signed.ID))
			if err != nil || string(secret) != signed.SigningSecret {
				t.Errorf("sealed signing secret = %q, %v", secret, err)
			}
			headers, err := webhooks.OpenHeaders(authtest.Sealer{}, signed.ID, f.store.Headers[signed.ID])
			if err != nil || headers["Authorization"] != "Bearer sk-ant-oat01-y" {
				t.Errorf("sealed headers = %v, %v", headers, err)
			}
			return nil
		}},
		{name: "a Maintainer adds one to the repository", run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			_, err := f.service.Create(ctx, f.max, f.acme, f.website, routine)
			return passed(err)
		}},
		{name: "a Reader may not", wantErr: auth.ErrForbidden, run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			_, err := f.service.Create(ctx, f.gwen, f.acme, f.website, routine)
			return passed(err)
		}},
		{name: "an invalid one", wantErr: &auth.ValidationError{Code: "webhook.url_invalid"}, run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			_, err := f.service.Create(ctx, f.olivia, f.acme, uuid.Nil, webhooks.Input{URL: "http://x", Events: routine.Events})
			return passed(err)
		}},
		{name: "without a secrets key", wantErr: webhooks.ErrNoSecretsKey, run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			service := webhooks.NewService(f.store, auth.NewAuthorizer(f.orgs), nil)
			_, err := service.Create(ctx, f.olivia, f.acme, uuid.Nil, routine)
			return passed(err)
		}},
		{name: "one who reads no repository may not add one to the organization", wantErr: webhooks.ErrEventsUnreadable,
			run: func(ctx context.Context, _ *testing.T, f *fixture) error {
				_, err := f.service.Create(ctx, f.hookKeeper(), f.acme, uuid.Nil, webhooks.Input{URL: "https://hooks.example.com", Events: []webhooks.Kind{webhooks.KindPush}})
				return passed(err)
			}},
		{name: "a Maintainer who reads issues adds their events to the repository", run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			_, err := f.service.Create(ctx, f.max, f.acme, f.website, webhooks.Input{URL: "https://hooks.example.com", Events: issueEvents})
			return passed(err)
		}},
		{name: "a Maintainer who reads no issues may not add their events", wantErr: webhooks.ErrEventsUnreadable,
			run: func(ctx context.Context, _ *testing.T, f *fixture) error {
				_, err := f.service.Create(ctx, f.guestMaintainer(), f.acme, f.website, webhooks.Input{URL: "https://hooks.example.com", Events: issueEvents[1:]})
				return passed(err)
			}},
		{name: "a Maintainer who reads no issues adds a branch's events", run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			_, err := f.service.Create(ctx, f.guestMaintainer(), f.acme, f.website, webhooks.Input{URL: "https://hooks.example.com", Events: []webhooks.Kind{webhooks.KindPush}})
			return passed(err)
		}},
	})
}

func TestChangeWebhooks(t *testing.T) {
	t.Parallel()
	runManageCases(t, []manageCase{
		{name: "a change keeps a header's value and drops another", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			in := webhooks.Input{URL: f.claude.URL, Events: f.claude.Events, BodyFormat: webhooks.BodyText,
				Headers: []webhooks.Header{{Name: "authorization"}, {Name: "X-Extra", Value: "1"}}}
			w, err := f.service.Replace(ctx, f.olivia, f.acme, f.claude.ID, 1, in)
			if err != nil {
				return passed(err)
			}
			headers, err := webhooks.OpenHeaders(authtest.Sealer{}, w.ID, f.store.Headers[w.ID])
			if err != nil || len(headers) != 2 || headers["authorization"] != "Bearer sk-ant-oat01-x" || headers["X-Extra"] != "1" {
				t.Errorf("headers = %v, %v", headers, err)
			}
			if !slices.Equal(w.HeaderNames, []string{"authorization", "X-Extra"}) || w.Version != 2 {
				t.Errorf("webhook = %+v", w)
			}
			return nil
		}},
		{name: "a change at another version", wantErr: webhooks.ErrChanged, run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			_, err := f.service.Replace(ctx, f.max, f.acme, f.ci.ID, 1, webhooks.Input{URL: f.ci.URL, Events: f.ci.Events, BodyFormat: webhooks.BodyEvent})
			return passed(err)
		}},
		{name: "a change that names no body format", wantErr: &auth.ValidationError{Code: "webhook.body_format_invalid"},
			run: func(ctx context.Context, _ *testing.T, f *fixture) error {
				_, err := f.service.Replace(ctx, f.max, f.acme, f.ci.ID, 2, webhooks.Input{URL: f.ci.URL, Events: f.ci.Events})
				return passed(err)
			}},
		{name: "a change to issues' events by a Maintainer who reads no issues", wantErr: webhooks.ErrEventsUnreadable,
			run: func(ctx context.Context, _ *testing.T, f *fixture) error {
				_, err := f.service.Replace(ctx, f.guestMaintainer(), f.acme, f.ci.ID, 2, webhooks.Input{URL: f.ci.URL, Events: issueEvents, BodyFormat: webhooks.BodyEvent})
				return passed(err)
			}},
		{name: "a new signing secret", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			signed, err := f.service.RotateSigningSecret(ctx, f.max, f.acme, f.ci.ID)
			if err == nil && (!strings.HasPrefix(signed.SigningSecret, auth.PrefixWebhookSecret) || signed.Version != 3) {
				t.Errorf("signed = %+v", signed)
			}
			return passed(err)
		}},
		{name: "a Maintainer may not delete the organization's", wantErr: auth.ErrForbidden, run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			return passed(f.service.Delete(ctx, f.max, f.acme, f.claude.ID, webhooks.AnyVersion))
		}},
		{name: "an Owner deletes the repository's", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			if err := f.service.Delete(ctx, f.olivia, f.acme, f.ci.ID, 2); err != nil {
				return passed(err)
			}
			if !slices.Equal(f.store.Events, []string{"webhook.deleted"}) {
				t.Errorf("events = %v", f.store.Events)
			}
			return nil
		}},
	})
}

func TestWebhookDeliveries(t *testing.T) {
	t.Parallel()
	runManageCases(t, []manageCase{
		{name: "events as their posts carried them", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			f.store.DeliveriesByWebhook[f.ci.ID] = []webhooks.Delivery{{ID: uuid.New(), EventKind: webhooks.KindPush,
				Event: json.RawMessage(`{"kind": "push", "organization": {"slug": "acme"}, "repository": {"slug": "website"}}`)}}
			page, err := f.service.Deliveries(ctx, f.max, f.acme, f.ci.ID, webhooks.Cursor{}, 0)
			if err == nil && (len(page.Deliveries) != 1 || !strings.Contains(string(page.Deliveries[0].Event), `"url":"https://api.example.com/v1/orgs/acme/repos/website"`)) {
				t.Errorf("page = %+v", page)
			}
			return passed(err)
		}},
		{name: "a page too long", wantErr: &auth.ValidationError{Code: "limit.invalid"}, run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			_, err := f.service.Deliveries(ctx, f.max, f.acme, f.ci.ID, webhooks.Cursor{}, webhooks.MaxPageSize+1)
			return passed(err)
		}},
		{name: "a Reader may not read them", wantErr: auth.ErrForbidden, run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			_, err := f.service.Deliveries(ctx, f.gwen, f.acme, f.ci.ID, webhooks.Cursor{}, 0)
			return passed(err)
		}},
		{name: "a manager who reads no repository may not read the organization's", wantErr: webhooks.ErrEventsUnreadable,
			run: func(ctx context.Context, _ *testing.T, f *fixture) error {
				_, err := f.service.Deliveries(ctx, f.hookKeeper(), f.acme, f.claude.ID, webhooks.Cursor{}, 0)
				return passed(err)
			}},
		{name: "a Guest who maintains the repository may not read those of a webhook of issues", wantErr: webhooks.ErrEventsUnreadable,
			run: func(ctx context.Context, _ *testing.T, f *fixture) error {
				ci := f.store.Webhooks[f.ci.ID]
				ci.Events = issueEvents
				f.store.Webhooks[f.ci.ID] = ci
				_, err := f.service.Deliveries(ctx, f.guestMaintainer(), f.acme, f.ci.ID, webhooks.Cursor{}, 0)
				return passed(err)
			}},
		{name: "a Guest who maintains the repository may not read issues it posted before a change", wantErr: webhooks.ErrEventsUnreadable,
			run: func(ctx context.Context, _ *testing.T, f *fixture) error {
				f.store.DeliveriesByWebhook[f.ci.ID] = []webhooks.Delivery{{ID: uuid.New(), EventKind: webhooks.KindIssueChanged, Event: json.RawMessage(`{"kind": "issue.changed"}`)}}
				_, err := f.service.Deliveries(ctx, f.guestMaintainer(), f.acme, f.ci.ID, webhooks.Cursor{}, 0)
				return passed(err)
			}},
		{name: "a Guest who maintains the repository reads those of pushes", run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			f.store.DeliveriesByWebhook[f.ci.ID] = []webhooks.Delivery{{ID: uuid.New(), EventKind: webhooks.KindPush, Event: json.RawMessage(`{"kind": "push"}`)}}
			_, err := f.service.Deliveries(ctx, f.guestMaintainer(), f.acme, f.ci.ID, webhooks.Cursor{}, 0)
			return passed(err)
		}},
	})
}

// globex is a second organization, Globex, whose Owner is v.
func (f *fixture) globex(v webhooks.Viewer) uuid.UUID {
	id := uuid.New()
	f.orgs.Orgs[id] = orgs.Organization{ID: id, Slug: "globex"}
	f.orgs.AddMember(id, v.ID, auth.RoleOwner)
	return id
}

// copiedHeaders opens the headers sealed for the webhook id, failing t unless they are want.
func copiedHeaders(t *testing.T, f *fixture, id uuid.UUID, want map[string]string) {
	t.Helper()
	headers, err := webhooks.OpenHeaders(authtest.Sealer{}, id, f.store.Headers[id])
	if err != nil || len(headers) != len(want) {
		t.Fatalf("sealed headers = %v, %v, want %v", headers, err, want)
	}
	for name, value := range want {
		if headers[name] != value {
			t.Errorf("header %s = %q, want %q", name, headers[name], value)
		}
	}
}

func TestChangeWhatWebhooksWatch(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		branches     []string
		issues       []int
		wantBranches []string
		wantIssues   []int
	}{
		{name: "a change that names neither keeps both", wantBranches: []string{"live-3"}, wantIssues: []int{7}},
		{name: "a change that names both replaces both", branches: []string{"main"}, issues: []int{8}, wantBranches: []string{"main"}, wantIssues: []int{8}},
		{name: "an empty list watches none", branches: []string{}, wantBranches: []string{}, wantIssues: []int{7}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			ci := f.store.Webhooks[f.ci.ID]
			ci.Branches, ci.Issues = []string{"live-3"}, []int{7}
			f.store.Webhooks[f.ci.ID] = ci
			w, err := f.service.Replace(t.Context(), f.max, f.acme, f.ci.ID, webhooks.AnyVersion, webhooks.Input{URL: f.ci.URL, Events: f.ci.Events,
				Branches: tc.branches, Issues: tc.issues, BodyFormat: webhooks.BodyEvent, Headers: []webhooks.Header{}})
			if err != nil || !slices.Equal(w.Branches, tc.wantBranches) || !slices.Equal(w.Issues, tc.wantIssues) {
				t.Errorf("Replace() = %+v, %v; want branches %v and issues %v", w, err, tc.wantBranches, tc.wantIssues)
			}
		})
	}
}

func TestCopyWebhookHeaders(t *testing.T) {
	t.Parallel()
	copying := func(name string, from uuid.UUID) webhooks.Input {
		return webhooks.Input{URL: "https://api.anthropic.com/v1/claude_code/routines/trig_2/fire", Events: []webhooks.Kind{webhooks.KindRunEnded},
			BodyFormat: webhooks.BodyText, Branches: []string{"live-3"}, Headers: []webhooks.Header{{Name: name, FromWebhookID: from}, {Name: "anthropic-beta", Value: "x"}}}
	}
	runManageCases(t, []manageCase{
		{name: "an Owner copies a header of the organization's webhook", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			signed, err := f.service.Create(ctx, f.olivia, f.acme, f.website, copying("Authorization", f.claude.ID))
			if err == nil {
				copiedHeaders(t, f, signed.ID, map[string]string{"Authorization": "Bearer sk-ant-oat01-x", "anthropic-beta": "x"})
				if !slices.Equal(signed.HeaderNames, []string{"Authorization", "anthropic-beta"}) || !slices.Equal(signed.Branches, []string{"live-3"}) {
					t.Errorf("signed = %+v", signed)
				}
			}
			return passed(err)
		}},
		{name: "a header's name in another case", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			signed, err := f.service.Create(ctx, f.olivia, f.acme, uuid.Nil, copying("authorization", f.claude.ID))
			if err == nil {
				copiedHeaders(t, f, signed.ID, map[string]string{"authorization": "Bearer sk-ant-oat01-x", "anthropic-beta": "x"})
			}
			return passed(err)
		}},
		{name: "an Owner of both copies across organizations", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			signed, err := f.service.Create(ctx, f.olivia, f.globex(f.olivia), uuid.Nil, copying("Authorization", f.claude.ID))
			if err == nil {
				copiedHeaders(t, f, signed.ID, map[string]string{"Authorization": "Bearer sk-ant-oat01-x", "anthropic-beta": "x"})
			}
			return passed(err)
		}},
		{name: "a change copies a header", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			in := copying("anthropic-version", f.claude.ID)
			in.Headers = in.Headers[:1]
			w, err := f.service.Replace(ctx, f.olivia, f.acme, f.ci.ID, webhooks.AnyVersion, in)
			if err == nil {
				copiedHeaders(t, f, w.ID, map[string]string{"anthropic-version": "2023-06-01"})
			}
			return passed(err)
		}},
		{name: "a Maintainer of the repository may not copy from the organization's webhook", wantErr: auth.ErrForbidden,
			run: func(ctx context.Context, _ *testing.T, f *fixture) error {
				_, err := f.service.Create(ctx, f.max, f.acme, f.website, copying("Authorization", f.claude.ID))
				return passed(err)
			}},
		{name: "an Owner of another organization may not see the webhook", wantErr: &auth.ValidationError{Code: "webhook.header_copy_invalid"},
			run: func(ctx context.Context, _ *testing.T, f *fixture) error {
				_, err := f.service.Create(ctx, f.nia, f.globex(f.nia), uuid.Nil, copying("Authorization", f.claude.ID))
				return passed(err)
			}},
		{name: "a header the webhook lacks", wantErr: &auth.ValidationError{Code: "webhook.header_copy_invalid"},
			run: func(ctx context.Context, _ *testing.T, f *fixture) error {
				_, err := f.service.Create(ctx, f.olivia, f.acme, uuid.Nil, copying("X-Token", f.claude.ID))
				return passed(err)
			}},
		{name: "a webhook that isn't there", wantErr: &auth.ValidationError{Code: "webhook.header_copy_invalid"},
			run: func(ctx context.Context, _ *testing.T, f *fixture) error {
				_, err := f.service.Create(ctx, f.olivia, f.acme, uuid.Nil, copying("Authorization", uuid.New()))
				return passed(err)
			}},
	})
}
