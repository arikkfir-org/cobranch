package graphql

import (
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
// queued, and its preview of feature/login, whose #3 of c waits for a member, before next's setup.
func withEnvironments(next func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		at := time.Date(2026, 11, 2, 9, 0, 0, 0, time.FixedZone("IST", 2*3600))
		f.codeStore.Now = at
		cluster := uuid.MustParse("6f1c2b8e-3d4a-4e5f-9a1b-2c3d4e5f6a7b")
		f.codeStore.AddEnvironment(f.website.ID, code.Environment{ID: productionID, Target: code.Principal{ID: uuid.New(), DisplayName: "production"},
			Branch: "main", Namespace: "shop", Revision: shaOf("b"), SyncedAt: &at, Sync: code.OutOfSync, Health: code.Healthy, CreatedAt: at})
		f.codeStore.AddEnvironment(f.website.ID, code.Environment{ID: previewID, Target: code.Principal{ID: uuid.New(), DisplayName: "previews"},
			Branch: "feature/login", ClusterSecretID: &cluster, Namespace: "shop-feature-login", Sync: code.OutOfSync, Health: code.Unknown, CreatedAt: at})
		for _, d := range []code.Delivery{
			{EnvironmentID: productionID, SHA: shaOf("b"), State: code.DeliverySucceeded, EndedAt: &at},
			{EnvironmentID: productionID, SHA: shaOf("c"), State: code.DeliveryQueued, Reason: jobs.CouldNotPrepareNamespace,
				StartProblem: &jobs.StartProblem{Reason: jobs.CouldNotPrepareNamespace, Since: at, AttemptCount: 7, RetryAt: at.Add(26 * time.Minute), Stalled: true}},
			{EnvironmentID: previewID, SHA: shaOf("c"), State: code.DeliveryWaiting, Reason: "waits for a member to start it"},
		} {
			d.Kind, d.Trigger, d.QueuedAt = code.DeliverCommit, code.TriggeredByPush, at
			f.codeStore.AddDelivery(f.website.ID, d)
		}
		return next(f)
	}
}

func TestEnvironmentQueries(t *testing.T) {
	repo := func(fields string) func(*orgFixture) string {
		return fixed(`{ organization(slug: "acme") { repository(slug: "website") { ` + fields + ` } } }`)
	}
	reader := withEnvironments(maxHolding(auth.RoleReader))
	runOrgCases(t, []orgCase{
		{name: "a Reader lists them, by target", viewer: reader,
			document: repo(`environments { target { displayName } branch namespace clusterSecretID revision syncedAt sync health paused latestDelivery { number state } version }`),
			want: []string{`"environments":[{"target":{"displayName":"previews"},"branch":"feature/login","namespace":"shop-feature-login",` +
				`"clusterSecretID":"6f1c2b8e-3d4a-4e5f-9a1b-2c3d4e5f6a7b","revision":null,"syncedAt":null,"sync":"OUT_OF_SYNC","health":"UNKNOWN","paused":false,` +
				`"latestDelivery":{"number":3,"state":"WAITING"},"version":1},{"target":{"displayName":"production"},"branch":"main","namespace":"shop","clusterSecretID":null,` +
				`"revision":"` + shaOf("b") + `","syncedAt":"2026-11-02T07:00:00Z","sync":"OUT_OF_SYNC","health":"HEALTHY","paused":false,` +
				`"latestDelivery":{"number":2,"state":"QUEUED"},"version":1}]`}},
		{name: "a branch's", viewer: reader, document: repo(`branch(name: "feature/login") { environments { id } }`),
			want: []string{`"environments":[{"id":"` + previewID.String() + `"}]`}},
		{name: "a branch without any", viewer: reader, document: repo(`branch(name: "feature") { environments { id } }`), want: []string{`"environments":[]`}},
		{name: "its deliveries, a page and the next", viewer: reader,
			document: repo(`environment(id: "` + productionID.String() + `") { first: deliveries(first: 1) { deliveries { number } nextCursor } ` +
				`next: deliveries(first: 1, after: "2") { deliveries { number kind sha trigger state endedAt environmentID target branch } nextCursor } }`),
			want: []string{`"first":{"deliveries":[{"number":2}],"nextCursor":"2"}`,
				`"next":{"deliveries":[{"number":1,"kind":"DELIVER","sha":"` + shaOf("b") + `","trigger":"PUSH","state":"SUCCEEDED","endedAt":"2026-11-02T07:00:00Z",` +
					`"environmentID":"` + productionID.String() + `","target":"production","branch":"main"}],"nextCursor":null}`}},
		{name: "one that isn't there", viewer: reader, document: repo(`environment(id: "` + uuid.NewString() + `") { id }`), want: []string{`"environment":null`}},
		{name: "an ID that isn't one", viewer: reader, document: repo(`environment(id: "production") { id }`), want: []string{`"environment":null`}},
		{name: "a delivery by number", viewer: reader, document: repo(`delivery(number: 3) { number state reason branch startedBy { displayName } }`),
			want: []string{`"delivery":{"number":3,"state":"WAITING","reason":"waits for a member to start it","branch":"feature/login","startedBy":null}`}},
		{name: "a delivery that can't start, and one that can", viewer: reader,
			document: repo(`delivery(number: 2) { state startProblem { reason since attemptCount retryAt stalled } } waits: delivery(number: 3) { startProblem { reason } }`),
			want: []string{`"delivery":{"state":"QUEUED","startProblem":{"reason":"Cobranch couldn't prepare this organization's job namespace",` +
				`"since":"2026-11-02T07:00:00Z","attemptCount":7,"retryAt":"2026-11-02T07:26:00Z","stalled":true}}`, `"waits":{"startProblem":null}`}},
		{name: "a queued delivery is estimated from how its target did, and one that waits for a member isn't", viewer: reader,
			before: func(f *orgFixture) {
				f.codeStore.Performance = map[uuid.UUID][]code.Performance{productionID: did(0, 4, 9)}
			},
			document: repo(`delivery(number: 2) { estimate { days successCount failureCount waitSeconds runSeconds } performance { days successCount runSeconds } } ` +
				`waits: delivery(number: 3) { estimate { days } performance { days successCount } }`),
			want: []string{`"delivery":{"estimate":{"days":90,"successCount":9,"failureCount":2,"waitSeconds":40,"runSeconds":250},` +
				`"performance":[{"days":7,"successCount":0,"runSeconds":null},{"days":30,"successCount":4,"runSeconds":250},{"days":90,"successCount":9,"runSeconds":250}]}`,
				`"waits":{"estimate":null,"performance":[{"days":7,"successCount":0},{"days":30,"successCount":0},{"days":90,"successCount":0}]}`}},
		{name: "an environment's newest delivery says what to estimate it from", viewer: reader,
			before: func(f *orgFixture) {
				f.codeStore.Performance = map[uuid.UUID][]code.Performance{productionID: did(5, 6, 7)}
			},
			document: repo(`environment(id: "` + productionID.String() + `") { latestDelivery { number estimate { days } performance { days } } }`),
			want:     []string{`"latestDelivery":{"number":2,"estimate":{"days":7},"performance":null}`}},
		{name: "a delivery that isn't there", viewer: reader, document: repo(`delivery(number: 9) { number }`), want: []string{`"delivery":null`}},
		{name: "a cursor of nothing", viewer: reader, document: repo(`environment(id: "` + productionID.String() + `") { deliveries(after: "next") { nextCursor } }`),
			wantCode: badUserInput, wantReason: "cursor.invalid"},
		{name: "too many a page", viewer: reader, document: repo(`environment(id: "` + productionID.String() + `") { deliveries(first: 101) { nextCursor } }`),
			wantCode: badUserInput, wantReason: "limit.invalid"},
	})
}

func TestEnvironmentMutations(t *testing.T) {
	onEnvironment := func(mutation string, id uuid.UUID, fields string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			return `mutation { ` + mutation + `(repositoryID: "` + f.website.ID.String() + `", environmentID: "` + id.String() + `") { ` + fields + ` } }`
		}
	}
	start := func(number string) func(*orgFixture) string {
		return func(f *orgFixture) string {
			return `mutation { startDelivery(repositoryID: "` + f.website.ID.String() + `", number: ` + number + `) { number state reason startedBy { displayName } version } }`
		}
	}
	developer, reader := withEnvironments(maxHolding(auth.RoleDeveloper)), withEnvironments(maxHolding(auth.RoleReader))
	runOrgCases(t, []orgCase{
		{name: "a Developer redelivers", viewer: developer, document: onEnvironment("redeliver", productionID, "number state trigger sha startedBy { displayName }"),
			want: []string{`"redeliver":{"number":4,"state":"QUEUED","trigger":"REDELIVER","sha":"` + shaOf("c") + `","startedBy":{"displayName":"Max"}}`}},
		{name: "a Reader may not redeliver", viewer: reader, document: onEnvironment("redeliver", productionID, "number"), wantCode: forbidden},
		{name: "a Developer pauses one", viewer: developer, document: onEnvironment("pauseEnvironment", productionID, "paused latestDelivery { state reason } version"),
			want: []string{`"pauseEnvironment":{"paused":true,"latestDelivery":{"state":"CANCELLED","reason":"paused by Max"},"version":2}`}},
		{name: "pausing a paused one", viewer: withEnvironments(paused(maxHolding(auth.RoleDeveloper))), document: onEnvironment("pauseEnvironment", productionID, "paused"),
			wantCode: conflict, wantReason: "environment.paused"},
		{name: "a Developer resumes one", viewer: withEnvironments(paused(maxHolding(auth.RoleDeveloper))),
			document: onEnvironment("resumeEnvironment", productionID, "paused latestDelivery { number trigger }"),
			want:     []string{`"resumeEnvironment":{"paused":false,"latestDelivery":{"number":4,"trigger":"RESUME"}}`}},
		{name: "resuming one that isn't paused", viewer: developer, document: onEnvironment("resumeEnvironment", productionID, "paused"),
			wantCode: conflict, wantReason: "environment.not_paused"},
		{name: "one that isn't there", viewer: developer, document: onEnvironment("pauseEnvironment", uuid.New(), "paused"), wantCode: notFound, wantReason: "environment.not_found"},
		{name: "a Developer starts a waiting delivery", viewer: developer, document: start("3"),
			want: []string{`"startDelivery":{"number":3,"state":"QUEUED","reason":"","startedBy":{"displayName":"Max"},"version":2}`}},
		{name: "one that doesn't wait", viewer: developer, document: start("2"), wantCode: conflict, wantReason: "delivery.not_waiting"},
		{name: "a Reader may not start", viewer: reader, document: start("3"), wantCode: forbidden},
		{name: "a Member who doesn't read it finds nothing", viewer: withEnvironments(maxim), document: start("3"), wantCode: notFound, wantReason: "delivery.not_found"},
	})
}

// paused pauses website's production environment before next's setup.
func paused(next func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		f.codeStore.EnvironmentList[f.website.ID][0].Paused = true
		return next(f)
	}
}

// withPlans gives withEnvironments' preview its URL and what it renders, production what it holds, its Helm releases
// and a resync, and website its targets, before next's setup; the preview's cluster is website's secret previews-gke.
func withPlans(next func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return withEnvironments(func(f *orgFixture) *auth.Authentication {
		created := time.Date(2026, 11, 2, 9, 0, 0, 0, time.FixedZone("IST", 2*3600))
		e := &f.codeStore.EnvironmentList[f.website.ID][1]
		e.URL, e.Renders = "https://feature-login.example.com", []code.Render{{Kind: "helm", Path: "deploy/chart"}, {Kind: "kustomize", Path: "deploy/previews"},
			{Kind: "helm", Chart: &code.RenderChart{Name: "traefik", Repository: "https://traefik.github.io/charts", Version: "42.0.0"}},
			{Kind: "helm", Chart: &code.RenderChart{Name: "oci://ghcr.io/example/charts/metrics", Version: "1.0.0"}}}
		f.codeStore.Clusters = []code.ClusterSecret{{ID: *e.ClusterSecretID, OrgID: f.acme.ID, RepoID: &f.website.ID, Name: "previews-gke"}}
		f.codeStore.Objects[productionID] = []code.EnvironmentObject{
			{Group: "apps", Version: "v1", Kind: "Deployment", Namespace: "shop", Name: "api", Health: code.Progressing, Message: "Ready: 1/2",
				Ready: "1/2", CreatedAt: &created, DeliveryNumber: 1, Root: "app"},
			{Version: "v1", Kind: "Service", Namespace: "shop", Name: "api", Health: code.Healthy}}
		f.codeStore.Releases[productionID] = []code.EnvironmentRelease{
			{Name: "api", Namespace: "shop", Root: "api", Revision: 3, Status: "deployed", Chart: "api", ChartVersion: "1.2.0", Notes: "Visit the shop.", DeliveryNumber: 1},
			{Name: "web", Namespace: "shop", Root: "web", Revision: 1}}
		f.codeStore.Targets[f.website.ID] = []code.Target{{Name: "previews", Branches: []string{"feature/**"}, ClusterSecretID: e.ClusterSecretID,
			Namespace: "shop-${branch.slug}", URL: "https://${branch.slug}.example.com"}}
		f.codeStore.AddDelivery(f.website.ID, code.Delivery{EnvironmentID: productionID, Kind: code.Resync, SHA: shaOf("b"),
			Trigger: code.TriggeredBySchedule, State: code.DeliverySucceeded})
		return next(f)
	})
}

func TestEnvironmentPlanQueries(t *testing.T) {
	repo := func(fields string) func(*orgFixture) string {
		return fixed(`{ organization(slug: "acme") { repository(slug: "website") { ` + fields + ` } } }`)
	}
	reader, maintainer := withPlans(maxHolding(auth.RoleReader)), withPlans(maxHolding(auth.RoleMaintainer))
	preview, production := `environment(id: "`+previewID.String()+`")`, `environment(id: "`+productionID.String()+`")`
	runOrgCases(t, []orgCase{
		{name: "a Maintainer sees its URL, renders and cluster's name", viewer: maintainer, document: repo(preview + ` { url clusterName renders { kind path chart { name repository version } } }`),
			want: []string{`"environment":{"url":"https://feature-login.example.com","clusterName":"previews-gke",` +
				`"renders":[{"kind":"HELM","path":"deploy/chart","chart":null},{"kind":"KUSTOMIZE","path":"deploy/previews","chart":null},` +
				`{"kind":"HELM","path":"","chart":{"name":"traefik","repository":"https://traefik.github.io/charts","version":"42.0.0"}},` +
				`{"kind":"HELM","path":"","chart":{"name":"oci://ghcr.io/example/charts/metrics","repository":null,"version":"1.0.0"}}]}`}},
		{name: "a Reader sees no cluster's name", viewer: reader, document: repo(preview + ` { clusterSecretID clusterName }`),
			want: []string{`"environment":{"clusterSecretID":"6f1c2b8e-3d4a-4e5f-9a1b-2c3d4e5f6a7b","clusterName":null}`}},
		{name: "one without a URL or renders", viewer: reader, document: repo(production + ` { url renders { path } }`),
			want: []string{`"environment":{"url":null,"renders":[]}`}},
		{name: "what it holds", viewer: reader, document: repo(production + ` { objects { group version kind namespace name health message readiness createdAt delivery root } }`),
			want: []string{`"objects":[{"group":"apps","version":"v1","kind":"Deployment","namespace":"shop","name":"api","health":"PROGRESSING",` +
				`"message":"Ready: 1/2","readiness":"1/2","createdAt":"2026-11-02T07:00:00Z","delivery":1,"root":"app"},` +
				`{"group":"","version":"v1","kind":"Service","namespace":"shop","name":"api","health":"HEALTHY","message":"","readiness":null,"createdAt":null,"delivery":null,"root":null}]`}},
		{name: "its Helm releases", viewer: reader,
			document: repo(production + ` { releases { name namespace root revision status chart chartVersion notes delivery } }`),
			want: []string{`"releases":[{"name":"api","namespace":"shop","root":"api","revision":3,"status":"deployed","chart":"api","chartVersion":"1.2.0",` +
				`"notes":"Visit the shop.","delivery":1},{"name":"web","namespace":"shop","root":"web","revision":1,"status":"","chart":null,` +
				`"chartVersion":null,"notes":null,"delivery":null}]`}},
		{name: "its deliveries of some kinds", viewer: reader,
			document: repo(production + ` { commits: deliveries(kinds: [DELIVER, TEARDOWN]) { deliveries { number } } resyncs: deliveries(kinds: [RESYNC]) { deliveries { number kind } } }`),
			want:     []string{`"commits":{"deliveries":[{"number":2},{"number":1}]}`, `"resyncs":{"deliveries":[{"number":4,"kind":"RESYNC"}]}`}},
		{name: "the targets", viewer: maintainer, document: repo(`deliveryTargets { name branches clusterSecretID clusterName namespace url }`),
			want: []string{`"deliveryTargets":[{"name":"previews","branches":["feature/**"],"clusterSecretID":"6f1c2b8e-3d4a-4e5f-9a1b-2c3d4e5f6a7b",` +
				`"clusterName":"previews-gke","namespace":"shop-${branch.slug}","url":"https://${branch.slug}.example.com"}]`}},
		{name: "no targets yet", viewer: maxHolding(auth.RoleReader), document: repo(`deliveryTargets { name }`), want: []string{`"deliveryTargets":[]`}},
	})
}
