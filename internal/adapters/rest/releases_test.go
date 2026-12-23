package rest

import (
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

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
	t.Parallel()
	const path = "/v1/orgs/acme/repos/website/deliveries/2/releases"
	const installed = `{"root":"web","revision":2,"status":"deployed","chart":"web","chartVersion":"0.1.0","notes":"Visit http://web.shop\n",
		"chartDigest":"c1","valuesDigest":"v1","changes":[],"objects":[
		{"version":"v1","kind":"ConfigMap","namespace":"shop","name":"settings","action":"configured"},{"group":"apiextensions.k8s.io","version":"v1","kind":"CustomResourceDefinition","name":"widgets.example.com"}]}`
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
				if r.Root != "web" || r.Revision != 2 || r.Status != "deployed" || r.Chart != "web" || r.ChartVersion != "0.1.0" ||
					r.Notes != "Visit http://web.shop\n" || r.ChartDigest != "c1" || r.ValuesDigest != "v1" || len(r.Objects) != 2 ||
					r.Objects[0] != (code.ReleaseObject{Version: "v1", Kind: "ConfigMap", Namespace: "shop", Name: "settings", Action: code.ActionConfigured}) ||
					r.Objects[1].Group != "apiextensions.k8s.io" || r.Objects[1].Namespace != "" || r.Objects[1].Action != "" {
					t.Errorf("kept %+v, want the release's revision, status, chart, notes, digests and objects, the first with its action", r)
				}
			}},
		{name: "a root it doesn't run", viewer: runningHelm(false), method: http.MethodPost, path: fixed(path),
			body: `{"root":"api","revision":1,"changes":[],"objects":[]}`, header: json, wantStatus: 409, wantCode: "delivery.not_running_release", check: kept(0)},
		{name: "a negative revision", viewer: runningHelm(false), method: http.MethodPost, path: fixed(path),
			body: `{"root":"web","revision":-1,"changes":[],"objects":[]}`, header: json, wantStatus: 400, check: kept(0)},
		{name: "too many changes", viewer: runningHelm(false), method: http.MethodPost, path: fixed(path),
			body:   `{"root":"web","revision":1,"objects":[],"changes":[` + strings.TrimSuffix(strings.Repeat(`"x",`, code.MaxReleaseChanges+1), ",") + `]}`,
			header: json, wantStatus: 400, check: kept(0)},
		{name: "notes past their limit", viewer: runningHelm(false), method: http.MethodPost, path: fixed(path),
			body: `{"root":"web","revision":1,"changes":[],"objects":[],"notes":"` + strings.Repeat("x", code.MaxReleaseNotes+1) + `"}`, header: json,
			wantStatus: 400, check: kept(0)},
		{name: "a chart's name past its limit", viewer: runningHelm(false), method: http.MethodPost, path: fixed(path),
			body: `{"root":"web","revision":1,"changes":[],"objects":[],"chart":"` + strings.Repeat("x", 1025) + `"}`, header: json, wantStatus: 400, check: kept(0)},
		{name: "an object without a name", viewer: runningHelm(false), method: http.MethodPost, path: fixed(path),
			body: `{"root":"web","revision":1,"changes":[],"objects":[{"version":"v1","kind":"ConfigMap","name":""}]}`, header: json, wantStatus: 400, check: kept(0)},
		{name: "an object its uninstall deleted", viewer: runningHelm(false), method: http.MethodPost, path: fixed(path),
			body:   `{"root":"web","revision":1,"status":"uninstalled","changes":[],"objects":[{"version":"v1","kind":"ConfigMap","name":"x","action":"pruned"}]}`,
			header: json, wantStatus: 201, check: func(t *testing.T, f *orgFixture, body []byte) {
				kept(1)(t, f, body)
				if r := f.codeStore.ReleaseReports[f.codeStore.DeliveryList[f.website.ID][1].ID][0]; len(r.Objects) != 1 || r.Objects[0].Action != code.ActionPruned {
					t.Errorf("kept %+v, want the object pruned", r)
				}
			}},
		{name: "an object with an action of no apply's", viewer: runningHelm(false), method: http.MethodPost, path: fixed(path),
			body: `{"root":"web","revision":1,"changes":[],"objects":[{"version":"v1","kind":"ConfigMap","name":"x","action":"deleted"}]}`, header: json, wantStatus: 400, check: kept(0)},
		{name: "another delivery's token", viewer: runningHelm(true), method: http.MethodPost, path: fixed(path), body: installed, header: json,
			wantStatus: 403, wantCode: "auth.forbidden", check: kept(0)},
		{name: "a member who reads the repository", viewer: withEnvironments(maxReading), method: http.MethodPost, path: fixed(path), body: installed,
			header: json, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "anonymous", viewer: withEnvironments(nil), method: http.MethodPost, path: fixed(path), body: installed, header: json, wantStatus: 401,
			wantCode: "auth.unauthenticated"},
	})
}

// withReleases is withPlans with production holding Helm releases api, which delivery #1 recorded, and web, recorded
// before deliveries reported a chart.
func withReleases(viewer func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return withPlans(func(f *orgFixture) *auth.Authentication {
		f.codeStore.Releases[productionID] = []code.EnvironmentRelease{
			{Name: "api", Namespace: "shop", Root: "api", Revision: 3, Status: "deployed", Chart: "api", ChartVersion: "1.2.0",
				Notes: "Visit https://shop.example.com\n", DeliveryNumber: 1},
			{Name: "web", Namespace: "shop", Root: "web", Revision: 1}}
		if viewer == nil {
			return nil
		}
		return viewer(f)
	})
}

func TestEnvironmentReleasesAPI(t *testing.T) {
	t.Parallel()
	path := productionPath + "/releases"
	runOrgCases(t, []orgCase{
		{name: "its releases", viewer: withReleases(maxReading), method: http.MethodGet, path: fixed(path), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[struct{ Releases []EnvironmentRelease }](t, body).Releases
				if len(got) != 2 || got[0].Name != "api" || got[0].Namespace != "shop" || got[0].Root != "api" || got[0].Revision != 3 ||
					got[0].Status != "deployed" || got[0].Chart == nil || *got[0].Chart != "api" || got[0].ChartVersion == nil || *got[0].ChartVersion != "1.2.0" ||
					got[0].Notes == nil || *got[0].Notes != "Visit https://shop.example.com\n" || got[0].Delivery == nil || *got[0].Delivery != 1 {
					t.Fatalf("releases = %s", body)
				}
				if w := got[1]; w.Chart != nil || w.ChartVersion != nil || w.Notes != nil || w.Delivery != nil || w.Status != "" {
					t.Errorf("web = %+v, want no chart, notes or delivery", w)
				}
			}},
		{name: "the releases of one that isn't there", viewer: withReleases(maxReading), method: http.MethodGet,
			path: fixed(environmentsPath + "/" + uuid.NewString() + "/releases"), wantStatus: 404, wantCode: "environment.not_found"},
		{name: "someone who can't read it", viewer: withReleases(nia), method: http.MethodGet, path: fixed(path), wantStatus: 404},
	})
}
