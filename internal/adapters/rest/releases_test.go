package rest

import (
	"net/http"
	"strings"
	"testing"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
)

// runningHelm is rendering's fixture whose delivery #2 runs Helm root web.
func runningHelm(other bool) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		token := rendering(other)(f)
		f.codeStore.HelmRootNames[f.codeStore.DeliveryList[f.website.ID][1].ID] = []string{"web"}
		return token
	}
}

func TestReportDeliveryReleaseAPI(t *testing.T) {
	const path = "/v1/orgs/acme/repos/website/deliveries/2/releases"
	const installed = `{"root":"web","revision":2,"status":"deployed","chartDigest":"c1","valuesDigest":"v1","changes":[],"objects":[
		{"version":"v1","kind":"ConfigMap","namespace":"shop","name":"settings"},{"group":"apiextensions.k8s.io","version":"v1","kind":"CustomResourceDefinition","name":"widgets.example.com"}]}`
	json := http.Header{"Content-Type": {"application/json"}}
	kept := func(want int) func(*testing.T, *orgFixture, []byte) {
		return func(t *testing.T, f *orgFixture, _ []byte) {
			if reports := f.codeStore.ReleaseReports[f.codeStore.DeliveryList[f.website.ID][1].ID]; len(reports) != want {
				t.Fatalf("kept %+v, want %d reports", reports, want)
			}
		}
	}
	runOrgCases(t, []orgCase{
		{name: "its pod reports its release", viewer: runningHelm(false), method: http.MethodPost, path: fixed(path), body: installed, header: json,
			wantStatus: 201, wantHeader: http.Header{"Location": {"/v1/orgs/acme/repos/website/deliveries/2/roots"}},
			check: func(t *testing.T, f *orgFixture, body []byte) {
				kept(1)(t, f, body)
				r := f.codeStore.ReleaseReports[f.codeStore.DeliveryList[f.website.ID][1].ID][0]
				if r.Root != "web" || r.Revision != 2 || r.Status != "deployed" || r.ChartDigest != "c1" || r.ValuesDigest != "v1" || len(r.Objects) != 2 ||
					r.Objects[0] != (code.ReleaseObject{Version: "v1", Kind: "ConfigMap", Namespace: "shop", Name: "settings"}) ||
					r.Objects[1].Group != "apiextensions.k8s.io" || r.Objects[1].Namespace != "" {
					t.Errorf("kept %+v, want the release's revision, status, digests and objects", r)
				}
			}},
		{name: "a root it doesn't run", viewer: runningHelm(false), method: http.MethodPost, path: fixed(path),
			body: `{"root":"api","revision":1,"changes":[],"objects":[]}`, header: json, wantStatus: 409, wantCode: "delivery.not_running_release", check: kept(0)},
		{name: "a negative revision", viewer: runningHelm(false), method: http.MethodPost, path: fixed(path),
			body: `{"root":"web","revision":-1,"changes":[],"objects":[]}`, header: json, wantStatus: 400, check: kept(0)},
		{name: "too many changes", viewer: runningHelm(false), method: http.MethodPost, path: fixed(path),
			body:   `{"root":"web","revision":1,"objects":[],"changes":[` + strings.TrimSuffix(strings.Repeat(`"x",`, code.MaxReleaseChanges+1), ",") + `]}`,
			header: json, wantStatus: 400, check: kept(0)},
		{name: "an object without a name", viewer: runningHelm(false), method: http.MethodPost, path: fixed(path),
			body: `{"root":"web","revision":1,"changes":[],"objects":[{"version":"v1","kind":"ConfigMap","name":""}]}`, header: json, wantStatus: 400, check: kept(0)},
		{name: "another delivery's token", viewer: runningHelm(true), method: http.MethodPost, path: fixed(path), body: installed, header: json,
			wantStatus: 403, wantCode: "auth.forbidden", check: kept(0)},
		{name: "a member who reads the repository", viewer: withEnvironments(maxReading), method: http.MethodPost, path: fixed(path), body: installed,
			header: json, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "anonymous", viewer: withEnvironments(nil), method: http.MethodPost, path: fixed(path), body: installed, header: json, wantStatus: 401,
			wantCode: "auth.unauthenticated"},
	})
}
