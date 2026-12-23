package rest

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
)

// Two environments of website: production of main and previews of feature/login, by these IDs.
var (
	productionID = uuid.MustParse("0195d3c4-0000-7000-8000-000000000001")
	previewID    = uuid.MustParse("0195d3c4-0000-7000-8000-000000000002")
)

// withEnvironments adds website's production environment of main, whose delivery #1 of b succeeded and #2 of c is
// queued, and its preview of feature/login, whose #3 of c waits for a member, before the viewer's setup.
func withEnvironments(viewer func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		at := time.Date(2026, 11, 2, 9, 0, 0, 0, time.FixedZone("IST", 2*3600))
		f.codeStore.Now = at
		f.codeStore.AddEnvironment(f.website.ID, code.Environment{ID: productionID, Target: code.Principal{ID: uuid.New(), DisplayName: "production"},
			Branch: "main", Namespace: "shop", Revision: shaOf("b"), SyncedAt: &at, Sync: code.OutOfSync, State: code.Drift, Health: code.Healthy, CreatedAt: at})
		f.codeStore.AddEnvironment(f.website.ID, code.Environment{ID: previewID, Target: code.Principal{ID: uuid.New(), DisplayName: "previews"},
			Branch: "feature/login", Namespace: "shop-feature-login", Sync: code.OutOfSync, State: code.Drift, Health: code.Unknown, CreatedAt: at})
		for _, d := range []code.Delivery{
			{EnvironmentID: productionID, SHA: shaOf("b"), State: code.DeliverySucceeded, EndedAt: &at},
			{EnvironmentID: productionID, SHA: shaOf("c"), State: code.DeliveryQueued, Reason: jobs.CouldNotPrepareNamespace,
				StartProblem: &jobs.StartProblem{Reason: jobs.CouldNotPrepareNamespace, Since: at, AttemptCount: 7, RetryAt: at.Add(26 * time.Minute), Stalled: true}},
			{EnvironmentID: previewID, SHA: shaOf("c"), State: code.DeliveryWaiting, Reason: "waits for a member to start it"},
		} {
			d.Kind, d.Trigger, d.QueuedAt = code.DeliverCommit, code.TriggeredByPush, at
			f.codeStore.AddDelivery(f.website.ID, d)
		}
		if viewer == nil {
			return nil
		}
		return viewer(f)
	}
}

const environmentsPath = "/v1/orgs/acme/repos/website/environments"

var (
	productionPath = environmentsPath + "/" + productionID.String()
	previewPath    = environmentsPath + "/" + previewID.String()
)

func TestListEnvironmentsAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a Reader lists them, by target", viewer: withEnvironments(maxReading), method: http.MethodGet, path: fixed(environmentsPath), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[struct{ Environments []Environment }](t, body)
				if len(got.Environments) != 2 || got.Environments[0].Id != previewID || got.Environments[1].Id != productionID {
					t.Fatalf("environments = %s", body)
				}
				e := got.Environments[1]
				if e.Target.DisplayName != "production" || orEmpty(e.Branch) != "main" || e.Namespace != "shop" || e.ClusterSecretID != nil ||
					e.Revision == nil || *e.Revision != shaOf("b") || e.Sync != "out_of_sync" || e.Health != "healthy" ||
					e.SyncedAt == nil || e.SyncedAt.Location() != time.UTC || e.LatestDelivery == nil || e.LatestDelivery.Number != 2 ||
					e.LatestDelivery.State != "queued" || e.Version != 1 {
					t.Errorf("production = %+v", e)
				}
				if p := got.Environments[0]; p.Revision != nil || p.SyncedAt != nil || p.LatestDelivery == nil || p.LatestDelivery.Reason != "waits for a member to start it" {
					t.Errorf("preview = %+v", p)
				}
			}},
		{name: "of a branch", viewer: withEnvironments(maxReading), method: http.MethodGet, path: fixed(environmentsPath + "?branch=feature/login"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[struct{ Environments []Environment }](t, body); len(got.Environments) != 1 || got.Environments[0].Id != previewID {
					t.Errorf("environments = %s", body)
				}
			}},
		{name: "none yet", viewer: maxReading, method: http.MethodGet, path: fixed(environmentsPath), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[struct{ Environments []Environment }](t, body); got.Environments == nil || len(got.Environments) != 0 {
					t.Errorf("environments = %s, want []", body)
				}
			}},
		{name: "someone who can't read it", viewer: withEnvironments(nia), method: http.MethodGet, path: fixed(environmentsPath), wantStatus: 404},
		{name: "anonymous, who visits a private repository", viewer: withEnvironments(nil), method: http.MethodGet, path: fixed(environmentsPath), wantStatus: 404, wantCode: "repository.not_found"},
	})
}

func TestEnvironmentAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "one by ID", viewer: withEnvironments(maxReading), method: http.MethodGet, path: fixed(productionPath), wantStatus: 200,
			wantTag: `"1-`, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if e := decode[Environment](t, body); e.Id != productionID || e.LatestDelivery == nil || e.LatestDelivery.Number != 2 {
					t.Errorf("environment = %s", body)
				}
			}},
		{name: "one the caller holds", viewer: withEnvironments(maxReading), method: http.MethodGet, path: fixed(productionPath),
			headerFor: held(maxReading, fixed(productionPath)), wantStatus: 304, wantTag: `"1-`},
		{name: "one whose newest delivery changed since", viewer: withEnvironments(maxReading), method: http.MethodGet, path: fixed(previewPath),
			headerFor: heldThenStarted(maxReading, fixed(previewPath)), wantStatus: 200, wantTag: `"1-`,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if e := decode[Environment](t, body); e.LatestDelivery == nil || e.LatestDelivery.State != "queued" {
					t.Errorf("environment = %s, want its newest delivery queued", body)
				}
			}},
		{name: "one that isn't there", viewer: withEnvironments(maxReading), method: http.MethodGet, path: fixed(environmentsPath + "/" + uuid.NewString()),
			wantStatus: 404, wantCode: "environment.not_found"},
		{name: "an ID that isn't one", viewer: withEnvironments(maxReading), method: http.MethodGet, path: fixed(environmentsPath + "/production"), wantStatus: 400},
		{name: "its deliveries, newest first", viewer: withEnvironments(maxReading), method: http.MethodGet, path: fixed(productionPath + "/deliveries"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[struct{ Deliveries []Delivery }](t, body)
				if len(got.Deliveries) != 2 || got.Deliveries[0].Number != 2 || got.Deliveries[1].Number != 1 {
					t.Fatalf("deliveries = %s", body)
				}
				d := got.Deliveries[1]
				if d.EnvironmentID != productionID || d.Target != "production" || orEmpty(d.Branch) != "main" || d.Kind != "deliver" || d.Trigger != "push" ||
					d.Sha == nil || *d.Sha != shaOf("b") || d.State != "succeeded" || d.EndedAt == nil || d.QueuedAt.Location() != time.UTC {
					t.Errorf("delivery = %+v", d)
				}
			}},
		{name: "a page links the next", viewer: withEnvironments(maxReading), method: http.MethodGet, path: fixed(productionPath + "/deliveries?limit=1"), wantStatus: 200,
			wantHeader: http.Header{"Link": {`<?cursor=2&limit=1>; rel="next"`}}, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[struct{ Deliveries []Delivery }](t, body); len(got.Deliveries) != 1 || got.Deliveries[0].Number != 2 {
					t.Errorf("deliveries = %s", body)
				}
			}},
		{name: "the next page", viewer: withEnvironments(maxReading), method: http.MethodGet, path: fixed(productionPath + "/deliveries?limit=1&cursor=2"), wantStatus: 200,
			wantHeader: http.Header{"Link": {""}}, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[struct{ Deliveries []Delivery }](t, body); len(got.Deliveries) != 1 || got.Deliveries[0].Number != 1 {
					t.Errorf("deliveries = %s", body)
				}
			}},
		{name: "a cursor of nothing", viewer: withEnvironments(maxReading), method: http.MethodGet, path: fixed(productionPath + "/deliveries?cursor=next"), wantStatus: 400, wantCode: "cursor.invalid"},
		{name: "too many a page", viewer: withEnvironments(maxReading), method: http.MethodGet, path: fixed(productionPath + "/deliveries?limit=101"), wantStatus: 400},
		{name: "the deliveries of one that isn't there", viewer: withEnvironments(maxReading), method: http.MethodGet,
			path: fixed(environmentsPath + "/" + uuid.NewString() + "/deliveries"), wantStatus: 404, wantCode: "environment.not_found"},
	})
}

func TestEnvironmentActionsAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a Developer redelivers", viewer: withEnvironments(maxDeveloping), method: http.MethodPost, path: fixed(productionPath + "/redeliver"), wantStatus: 202,
			wantHeader: http.Header{"Location": {"/v1/orgs/acme/repos/website/deliveries/4"}}, wantTag: `"1-`, check: func(t *testing.T, f *orgFixture, body []byte) {
				d := decode[Delivery](t, body)
				if d.Number != 4 || d.State != "queued" || d.Trigger != "redeliver" || d.Sha == nil || *d.Sha != shaOf("c") ||
					d.StartedBy == nil || d.StartedBy.Id != f.max.User.ID || d.StartedBy.DisplayName != "Max" {
					t.Errorf("delivery = %s", body)
				}
				if superseded := f.codeStore.DeliveryList[f.website.ID][1]; superseded.State != code.DeliveryCancelled || superseded.Reason != "superseded by #4" {
					t.Errorf("#2 = %+v, want it superseded", superseded)
				}
			}},
		{name: "a Reader may not redeliver", viewer: withEnvironments(maxReading), method: http.MethodPost, path: fixed(productionPath + "/redeliver"), wantStatus: 403},
		{name: "a Developer pauses one", viewer: withEnvironments(maxDeveloping), method: http.MethodPost, path: fixed(productionPath + "/pause"), wantStatus: 200,
			wantTag: `"2-`, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if e := decode[Environment](t, body); !e.Paused || e.LatestDelivery == nil || e.LatestDelivery.State != "cancelled" || e.LatestDelivery.Reason != "paused by Max" {
					t.Errorf("environment = %s", body)
				}
			}},
		{name: "redelivering a paused one", viewer: withEnvironments(paused(maxDeveloping)), method: http.MethodPost, path: fixed(productionPath + "/redeliver"),
			wantStatus: 409, wantCode: "environment.paused"},
		{name: "pausing a paused one", viewer: withEnvironments(paused(maxDeveloping)), method: http.MethodPost, path: fixed(productionPath + "/pause"),
			wantStatus: 409, wantCode: "environment.paused"},
		{name: "a Developer resumes one", viewer: withEnvironments(paused(maxDeveloping)), method: http.MethodPost, path: fixed(productionPath + "/resume"), wantStatus: 200,
			wantTag: `"2-`, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if e := decode[Environment](t, body); e.Paused || e.LatestDelivery == nil || e.LatestDelivery.Number != 4 || e.LatestDelivery.Trigger != "resume" {
					t.Errorf("environment = %s", body)
				}
			}},
		{name: "resuming one that isn't paused", viewer: withEnvironments(maxDeveloping), method: http.MethodPost, path: fixed(productionPath + "/resume"),
			wantStatus: 409, wantCode: "environment.not_paused"},
		{name: "a Reader may not pause", viewer: withEnvironments(maxReading), method: http.MethodPost, path: fixed(productionPath + "/pause"), wantStatus: 403},
		{name: "someone who can't read it", viewer: withEnvironments(nia), method: http.MethodPost, path: fixed(previewPath + "/pause"), wantStatus: 404},
	})
}

// heldThenStarted is held's header, read before website's delivery #3 starts: #3 is its preview's newest, so starting
// it changes how the preview reads and not the preview's version.
func heldThenStarted(viewer func(*orgFixture) *auth.Authentication, path func(*orgFixture) string) func(*orgFixture) http.Header {
	return func(f *orgFixture) http.Header {
		header := held(viewer, path)(f)
		if _, err := f.codeStore.StartDelivery(context.Background(), uuid.New(), f.website.ID, 3); err != nil {
			panic(err)
		}
		return header
	}
}

// paused pauses website's production environment before the viewer's setup.
func paused(viewer func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		f.codeStore.EnvironmentList[f.website.ID][0].Paused = true
		return viewer(f)
	}
}

const deliveriesPath = "/v1/orgs/acme/repos/website/deliveries"

func TestDeliveryAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "one by number", viewer: withEnvironments(maxReading), method: http.MethodGet, path: fixed(deliveriesPath + "/3"), wantStatus: 200,
			wantTag: `"1-`, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if d := decode[Delivery](t, body); d.Number != 3 || d.State != "waiting" || d.EnvironmentID != previewID || orEmpty(d.Branch) != "feature/login" ||
					d.StartProblem != nil {
					t.Errorf("delivery = %s", body)
				}
			}},
		{name: "one that can't start says so, and since when", viewer: withEnvironments(maxReading), method: http.MethodGet, path: fixed(deliveriesPath + "/2"),
			wantStatus: 200, wantTag: `"1-`, check: func(t *testing.T, _ *orgFixture, body []byte) {
				at := time.Date(2026, 11, 2, 7, 0, 0, 0, time.UTC)
				want := StartProblem{Reason: jobs.CouldNotPrepareNamespace, Since: at, AttemptCount: 7, RetryAt: at.Add(26 * time.Minute), Stalled: true}
				if d := decode[Delivery](t, body); d.State != "queued" || d.StartProblem == nil || *d.StartProblem != want ||
					!strings.Contains(string(body), `"since":"2026-11-02T07:00:00Z"`) {
					t.Errorf("delivery = %s, want it queued with %+v", body, want)
				}
			}},
		{name: "one the caller holds", viewer: withEnvironments(maxReading), method: http.MethodGet, path: fixed(deliveriesPath + "/3"),
			headerFor: held(maxReading, fixed(deliveriesPath+"/3")), wantStatus: 304, wantTag: `"1-`},
		{name: "one that isn't there", viewer: withEnvironments(maxReading), method: http.MethodGet, path: fixed(deliveriesPath + "/9"), wantStatus: 404, wantCode: "delivery.not_found"},
		{name: "a Developer starts a waiting one", viewer: withEnvironments(maxDeveloping), method: http.MethodPost, path: fixed(deliveriesPath + "/3/start"), wantStatus: 202,
			wantHeader: http.Header{"Location": {deliveriesPath + "/3"}}, wantTag: `"2-`, check: func(t *testing.T, f *orgFixture, body []byte) {
				if d := decode[Delivery](t, body); d.State != "queued" || d.Reason != "" || d.StartedBy == nil || d.StartedBy.Id != f.max.User.ID {
					t.Errorf("delivery = %s", body)
				}
			}},
		{name: "one that doesn't wait", viewer: withEnvironments(maxDeveloping), method: http.MethodPost, path: fixed(deliveriesPath + "/2/start"), wantStatus: 409, wantCode: "delivery.not_waiting"},
		{name: "a Reader may not start", viewer: withEnvironments(maxReading), method: http.MethodPost, path: fixed(deliveriesPath + "/3/start"), wantStatus: 403},
		{name: "starting one that isn't there", viewer: withEnvironments(maxDeveloping), method: http.MethodPost, path: fixed(deliveriesPath + "/9/start"), wantStatus: 404},
	})
}

// rendering is the token of production's delivery #2, which renders: what its render pod uploads with. other is
// another delivery's token in its place.
func rendering(other bool) func(*orgFixture) *auth.Authentication {
	return withEnvironments(func(f *orgFixture) *auth.Authentication {
		d := &f.codeStore.DeliveryList[f.website.ID][1]
		d.State = code.DeliveryRendering
		target := auth.Principal{ID: uuid.New(), Kind: auth.KindTarget, DisplayName: "production"}
		id := d.ID
		if other {
			id = uuid.New()
		}
		return &auth.Authentication{User: auth.User{Principal: target}, Credential: auth.Credential{ID: id, Kind: auth.CredentialDeliveryToken,
			PrincipalID: target.ID, OrgID: f.acme.ID, RepoID: f.website.ID, Permissions: []string{"repo.read"}}}
	})
}

func TestUploadManifestsAPI(t *testing.T) {
	t.Parallel()
	const path = "/v1/orgs/acme/repos/website/deliveries/2/manifests"
	const render = "apiVersion: v1\nkind: ConfigMap\nmetadata:\n  name: site\n"
	yaml := http.Header{"Content-Type": {"application/yaml"}}
	kept := func(want string) func(*testing.T, *orgFixture, []byte) {
		return func(t *testing.T, f *orgFixture, _ []byte) {
			got, ok := f.codeStore.Renders[f.codeStore.DeliveryList[f.website.ID][1].ID]
			if ok != (want != "") || string(got) != want {
				t.Errorf("kept %q (%t), want %q", got, ok, want)
			}
		}
	}
	runOrgCases(t, []orgCase{
		{name: "its render pod keeps its render", viewer: rendering(false), method: http.MethodPost, path: fixed(path), body: render, header: yaml,
			wantStatus: 201, wantHeader: http.Header{"Location": {path}}, check: kept(render)},
		{name: "past 16 MiB", viewer: rendering(false), method: http.MethodPost, path: fixed(path), header: yaml,
			body: strings.Repeat("a", code.MaxRender+1), wantStatus: 413, wantCode: "render.too_large", check: kept("")},
		{name: "a second time", viewer: func(f *orgFixture) *auth.Authentication {
			token := rendering(false)(f)
			f.codeStore.Renders[f.codeStore.DeliveryList[f.website.ID][1].ID] = []byte("before")
			return token
		}, method: http.MethodPost, path: fixed(path), body: render, header: yaml, wantStatus: 409, wantCode: "delivery.not_rendering",
			check: kept("before")},
		{name: "another delivery's token", viewer: rendering(true), method: http.MethodPost, path: fixed(path), body: render, header: yaml,
			wantStatus: 403, wantCode: "auth.forbidden", check: kept("")},
		{name: "a delivery that doesn't render", viewer: rendering(false), method: http.MethodPost,
			path: fixed("/v1/orgs/acme/repos/website/deliveries/1/manifests"), body: render, header: yaml, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "a member who reads the repository", viewer: withEnvironments(maxReading), method: http.MethodPost, path: fixed(path), body: render,
			header: yaml, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "anonymous", viewer: withEnvironments(nil), method: http.MethodPost, path: fixed(path), body: render, header: yaml, wantStatus: 401,
			wantCode: "auth.unauthenticated"},
	})
}

// clusterID is the secret that holds the cluster website's production delivers to.
var clusterID = uuid.MustParse("0195d3c4-0000-7000-8000-0000000000c1")

// withPlans gives withEnvironments' production its cluster, its URL, what it renders and what it holds, and website
// its targets, before the viewer's setup.
func withPlans(viewer func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return withEnvironments(func(f *orgFixture) *auth.Authentication {
		created := time.Date(2026, 11, 2, 9, 0, 0, 0, time.FixedZone("IST", 2*3600))
		e := &f.codeStore.EnvironmentList[f.website.ID][0]
		e.ClusterSecretID, e.URL, e.Renders = &clusterID, "https://shop.example.com", []code.Render{{Kind: "helm", Path: "deploy/chart"},
			{Kind: "helm", Chart: &code.RenderChart{Name: "oci://ghcr.io/example/charts/metrics", Version: "1.0.0"}}}
		f.codeStore.Clusters = []code.ClusterSecret{{ID: clusterID, OrgID: f.acme.ID, RepoID: &f.website.ID, Name: "prod-gke"}}
		f.codeStore.Objects[productionID] = []code.EnvironmentObject{
			{Group: "apps", Version: "v1", Kind: "Deployment", Namespace: "shop", Name: "api", Health: code.Healthy, Ready: "2/2", CreatedAt: &created, DeliveryNumber: 1, Root: "app"},
			{Version: "v1", Kind: "Service", Namespace: "shop", Name: "api", Health: code.Missing, Message: "it is gone"}}
		f.codeStore.Targets[f.website.ID] = []code.Target{
			{Name: "production", Branches: []string{"main"}, ClusterSecretID: &clusterID, Namespace: "shop", URL: "https://shop.example.com"},
			{Name: "previews", Branches: []string{"feature/**"}, Namespace: "shop-${branch.slug}"}}
		f.codeStore.AddDelivery(f.website.ID, code.Delivery{EnvironmentID: productionID, Kind: code.Resync, SHA: shaOf("b"),
			Trigger: code.TriggeredBySchedule, State: code.DeliverySucceeded})
		return viewer(f)
	})
}

func TestEnvironmentPlansAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "its URL, renders and, to an Owner, its cluster's name", viewer: withPlans(olivia), method: http.MethodGet, path: fixed(productionPath),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				e := decode[Environment](t, body)
				if e.Url == nil || *e.Url != "https://shop.example.com" || len(e.Renders) != 2 || e.Renders[0] != (Render{Kind: "helm", Path: "deploy/chart"}) ||
					e.ClusterSecretID == nil || *e.ClusterSecretID != clusterID || e.ClusterName == nil || *e.ClusterName != "prod-gke" {
					t.Errorf("environment = %s", body)
				}
				if !strings.Contains(string(body), `{"chart":{"name":"oci://ghcr.io/example/charts/metrics","version":"1.0.0"},"kind":"helm","path":""}`) {
					t.Errorf("environment = %s, want its registry's chart without a repository", body)
				}
			}},
		{name: "a Reader sees no cluster's name", viewer: withPlans(maxReading), method: http.MethodGet, path: fixed(productionPath), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if e := decode[Environment](t, body); e.ClusterName != nil || e.ClusterSecretID == nil || e.Url == nil {
					t.Errorf("environment = %s, want its cluster unnamed", body)
				}
			}},
		{name: "a preview renders nothing yet", viewer: withPlans(maxReading), method: http.MethodGet, path: fixed(previewPath), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if !strings.Contains(string(body), `"renders":[]`) || strings.Contains(string(body), `"url"`) {
					t.Errorf("environment = %s, want renders [] and no url", body)
				}
			}},
	})
}

func TestEnvironmentObjectsAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "its objects", viewer: withPlans(maxReading), method: http.MethodGet, path: fixed(productionPath + "/objects"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[struct{ Objects []EnvironmentObject }](t, body).Objects
				if len(got) != 2 || got[0].Group == nil || *got[0].Group != "apps" || got[0].Readiness == nil || *got[0].Readiness != "2/2" ||
					got[0].CreatedAt == nil || got[0].CreatedAt.Location() != time.UTC || got[0].Delivery == nil || *got[0].Delivery != 1 || got[0].Root == nil || *got[0].Root != "app" {
					t.Fatalf("objects = %s", body)
				}
				if s := got[1]; s.Group != nil || s.Readiness != nil || s.CreatedAt != nil || s.Delivery != nil || s.Root != nil || s.Health != "missing" || s.Message != "it is gone" {
					t.Errorf("the Service = %+v", s)
				}
			}},
		{name: "the objects of one that isn't there", viewer: withPlans(maxReading), method: http.MethodGet,
			path: fixed(environmentsPath + "/" + uuid.NewString() + "/objects"), wantStatus: 404, wantCode: "environment.not_found"},
		{name: "the objects, to someone who can't read it", viewer: withPlans(nia), method: http.MethodGet, path: fixed(productionPath + "/objects"), wantStatus: 404},
	})
}

func TestEnvironmentDeliveryKindsAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "commits and teardowns, a page that links the next", viewer: withPlans(maxReading), method: http.MethodGet,
			path: fixed(productionPath + "/deliveries?kind=deliver&kind=teardown&limit=1"), wantStatus: 200,
			wantHeader: http.Header{"Link": {`<?cursor=2&kind=deliver&kind=teardown&limit=1>; rel="next"`}}, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[struct{ Deliveries []Delivery }](t, body); len(got.Deliveries) != 1 || got.Deliveries[0].Number != 2 {
					t.Errorf("deliveries = %s, want #2 and not the resync, #4", body)
				}
			}},
		{name: "resyncs", viewer: withPlans(maxReading), method: http.MethodGet, path: fixed(productionPath + "/deliveries?kind=resync"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[struct{ Deliveries []Delivery }](t, body); len(got.Deliveries) != 1 || got.Deliveries[0].Kind != "resync" {
					t.Errorf("deliveries = %s", body)
				}
			}},
		{name: "a kind there is none of", viewer: withPlans(maxReading), method: http.MethodGet, path: fixed(productionPath + "/deliveries?kind=rollback"), wantStatus: 400},
	})
}

func TestTargetsAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "the targets", viewer: withPlans(olivia), method: http.MethodGet, path: fixed("/v1/orgs/acme/repos/website/targets"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[struct{ Targets []DeliveryTarget }](t, body).Targets
				if len(got) != 2 || got[0].ClusterName == nil || *got[0].ClusterName != "prod-gke" || got[0].Url == nil || got[1].ClusterSecretID != nil ||
					got[1].Url != nil || got[1].Namespace != "shop-${branch.slug}" || len(got[1].Branches) != 1 {
					t.Errorf("targets = %s", body)
				}
			}},
		{name: "no targets yet", viewer: maxReading, method: http.MethodGet, path: fixed("/v1/orgs/acme/repos/website/targets"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if strings.TrimSpace(string(body)) != `{"targets":[]}` {
					t.Errorf("targets = %s, want []", body)
				}
			}},
		{name: "the targets, to someone who can't read them", viewer: withPlans(nia), method: http.MethodGet, path: fixed("/v1/orgs/acme/repos/website/targets"),
			wantStatus: 404},
	})
}
