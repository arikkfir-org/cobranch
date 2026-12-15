package graphql

import (
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
)

// withRoots has production's delivery #1, which withEnvironments adds, be a dry one of two roots that ended: Terraform
// root network, which failed, with its pod's logs kept as its terminal drew them, and Kubernetes root app after it,
// skipped. The preview's delivery #3 has Helm roots: web, which installed its release, and old, which uninstalls its.
func withRoots(next func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return withEnvironments(func(f *orgFixture) *auth.Authentication {
		first := &f.codeStore.DeliveryList[f.website.ID][0]
		first.DryRun = true
		f.codeStore.EnvironmentList[f.website.ID][0].DryRun = true
		started := first.QueuedAt
		network := code.DeliveryRoot{ID: uuid.New(), OrgID: f.acme.ID, Name: "network", Kind: code.RootTerraform, State: code.RootFailed,
			Reason: "Terraform failed: terraform plan exited 1: denied", StartedAt: &started, EndedAt: &started}
		f.codeStore.RootList[first.ID] = []code.DeliveryRoot{network,
			{ID: uuid.New(), OrgID: f.acme.ID, Name: "app", Kind: code.RootKubernetes, DependsOn: []string{"network"}, State: code.RootSkipped,
				Reason: "it depends on root network, which didn't succeed"}}
		f.codeStore.RootList[f.codeStore.DeliveryList[f.website.ID][2].ID] = []code.DeliveryRoot{
			{ID: uuid.New(), OrgID: f.acme.ID, Name: "web", Kind: code.RootHelm, State: code.RootSucceeded, Release: &code.DeliveryRelease{Name: "web",
				Namespace: "shop-feature-login", Revision: 2, Status: "deployed", Chart: "web", ChartVersion: "0.1.0", Notes: "Visit the preview."}},
			{ID: uuid.New(), OrgID: f.acme.ID, Name: "old", Kind: code.RootHelm, State: code.RootWaiting,
				Release: &code.DeliveryRelease{Name: "old", Namespace: "shop-feature-login", Uninstalled: true, Changes: []string{"ConfigMap old"}}}}
		f.code.WithRunLogs(logArchive{network.ID: {"terraform": []byte("Planning\n\x1b[31mError: \x1b[0mdenied \xff"), "cobranch-checkout": []byte("checked out")}}, nil, 0)
		return next(f)
	})
}

func TestDeliveryRootsAndLogs(t *testing.T) {
	repo := func(fields string) func(*orgFixture) string {
		return fixed(`{ organization(slug: "acme") { repository(slug: "website") { ` + fields + ` } } }`)
	}
	reader := withRoots(maxHolding(auth.RoleReader))
	runOrgCases(t, []orgCase{
		{name: "a Reader reads a delivery's roots, in the order planned", viewer: reader,
			document: repo(`deliveryRoots(number: 1) { name kind dependsOn state reason startedAt endedAt }`),
			want: []string{`"deliveryRoots":[{"name":"network","kind":"TERRAFORM","dependsOn":[],"state":"FAILED","reason":"Terraform failed: terraform plan exited 1: denied",` +
				`"startedAt":"2026-11-02T07:00:00Z","endedAt":"2026-11-02T07:00:00Z"},{"name":"app","kind":"KUBERNETES","dependsOn":["network"],"state":"SKIPPED",` +
				`"reason":"it depends on root network, which didn't succeed","startedAt":null,"endedAt":null}]`}},
		{name: "a Helm root's release", viewer: reader,
			document: repo(`deliveryRoots(number: 3) { name release { name namespace uninstalled revision status chart chartVersion notes changes } }`),
			want: []string{`"deliveryRoots":[{"name":"web","release":{"name":"web","namespace":"shop-feature-login","uninstalled":false,"revision":2,` +
				`"status":"deployed","chart":"web","chartVersion":"0.1.0","notes":"Visit the preview.","changes":[]}},{"name":"old","release":{"name":"old",` +
				`"namespace":"shop-feature-login","uninstalled":true,"revision":null,"status":null,"chart":null,"chartVersion":null,"notes":null,` +
				`"changes":["ConfigMap old"]}}]`}},
		{name: "no release of another root", viewer: reader, document: repo(`deliveryRoots(number: 1) { release { name } }`),
			want: []string{`"deliveryRoots":[{"release":null},{"release":null}]`}},
		{name: "none of a delivery that planned none", viewer: reader, document: repo(`deliveryRoots(number: 2) { name }`), want: []string{`"deliveryRoots":[]`}},
		{name: "null for a delivery that isn't there", viewer: reader, document: repo(`deliveryRoots(number: 9) { name } deliveryLogs(number: 9) { root }`),
			want: []string{`"deliveryRoots":null`, `"deliveryLogs":null`}},
		{name: "a Reader reads its roots' logs, the checkout's first, as written", viewer: reader,
			document: repo(`deliveryLogs(number: 1) { root container text live }`),
			want: []string{`"deliveryLogs":[{"root":"network","container":"cobranch-checkout","text":"checked out","live":false},` +
				`{"root":"network","container":"terraform","text":"Planning\n\u001B[31mError: \u001B[0mdenied �","live":false}]`}},
		{name: "each log's last line", viewer: reader, document: repo(`deliveryLogs(number: 1, lineCount: 1) { container text }`),
			want: []string{`"deliveryLogs":[{"container":"cobranch-checkout","text":"checked out"},{"container":"terraform","text":"\u001B[31mError: \u001B[0mdenied �"}]`}},
		{name: "each log's lines from the first", viewer: reader, document: repo(`deliveryLogs(number: 1, fromLine: 1, lineCount: 1) { container text }`),
			want: []string{`"deliveryLogs":[{"container":"cobranch-checkout","text":"checked out"},{"container":"terraform","text":"Planning\n"}]`}},
		{name: "a line before the first", viewer: reader, document: repo(`deliveryLogs(number: 1, fromLine: 0) { root }`), wantCode: "BAD_USER_INPUT",
			wantReason: "lines.invalid"},
		{name: "no logs of a delivery whose roots haven't started", viewer: reader, document: repo(`deliveryLogs(number: 2) { root }`), want: []string{`"deliveryLogs":[]`}},
		{name: "a dry delivery and its environment say so", viewer: reader,
			document: repo(`dry: delivery(number: 1) { dryRun } applies: delivery(number: 3) { dryRun } environments { dryRun latestDelivery { number } }`),
			want: []string{`"dry":{"dryRun":true}`, `"applies":{"dryRun":false}`,
				`"environments":[{"dryRun":false,"latestDelivery":{"number":3}},{"dryRun":true,"latestDelivery":{"number":2}}]`}},
	})
}
