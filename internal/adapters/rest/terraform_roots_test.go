package rest

import (
	"net/http"
	"strings"
	"testing"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
)

// runningTerraform is rendering's fixture whose delivery #2 runs Terraform root network.
func runningTerraform(other bool) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		token := rendering(other)(f)
		f.codeStore.TerraformRootNames[f.codeStore.DeliveryList[f.website.ID][1].ID] = []string{"network"}
		return token
	}
}

func TestReportDeliveryTerraformRootAPI(t *testing.T) {
	const path = "/v1/orgs/acme/repos/website/deliveries/2/terraform-roots"
	const planned = `{"name":"network","state":"planned","addCount":1,"changeCount":2,"resources":[
		{"address":"example_network.this","actions":["update"],"attributes":["name"]}]}`
	json := http.Header{"Content-Type": {"application/json"}}
	kept := func(want ...code.TerraformRootState) func(*testing.T, *orgFixture, []byte) {
		return func(t *testing.T, f *orgFixture, _ []byte) {
			reports := f.codeStore.TerraformReports[f.codeStore.DeliveryList[f.website.ID][1].ID]
			if len(reports) != len(want) {
				t.Fatalf("kept %+v, want %d reports", reports, len(want))
			}
			for i, r := range reports {
				if r.State != want[i] {
					t.Errorf("kept %+v, want it %s", r, want[i])
				}
			}
		}
	}
	runOrgCases(t, []orgCase{
		{name: "its pod reports a plan", viewer: runningTerraform(false), method: http.MethodPost, path: fixed(path), body: planned, header: json,
			wantStatus: 201, wantHeader: http.Header{"Location": {path}}, check: func(t *testing.T, f *orgFixture, body []byte) {
				kept(code.TerraformPlanned)(t, f, body)
				r := f.codeStore.TerraformReports[f.codeStore.DeliveryList[f.website.ID][1].ID][0]
				if r.AddCount != 1 || r.ChangeCount != 2 || r.DestroyCount != 0 || len(r.Resources) != 1 || r.Resources[0].Address != "example_network.this" {
					t.Errorf("kept %+v, want the plan's counts and its resource", r)
				}
			}},
		{name: "a root it doesn't run", viewer: runningTerraform(false), method: http.MethodPost, path: fixed(path),
			body: `{"name":"dns","state":"unchanged"}`, header: json, wantStatus: 409, wantCode: "delivery.not_running_terraform", check: kept()},
		{name: "an unknown state", viewer: runningTerraform(false), method: http.MethodPost, path: fixed(path),
			body: `{"name":"network","state":"imported"}`, header: json, wantStatus: 400, check: kept()},
		{name: "too many attributes", viewer: runningTerraform(false), method: http.MethodPost, path: fixed(path),
			body: `{"name":"network","state":"planned","resources":[{"address":"a.b","actions":["update"],"attributes":[` +
				strings.TrimSuffix(strings.Repeat(`"x",`, code.MaxTerraformAttributes+1), ",") + `]}]}`, header: json, wantStatus: 400, check: kept()},
		{name: "another delivery's token", viewer: runningTerraform(true), method: http.MethodPost, path: fixed(path), body: planned, header: json,
			wantStatus: 403, wantCode: "auth.forbidden", check: kept()},
		{name: "a member who reads the repository", viewer: withEnvironments(maxReading), method: http.MethodPost, path: fixed(path), body: planned,
			header: json, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "anonymous", viewer: withEnvironments(nil), method: http.MethodPost, path: fixed(path), body: planned, header: json, wantStatus: 401,
			wantCode: "auth.unauthenticated"},
	})
}

func TestListDeliveryTerraformRootsAPI(t *testing.T) {
	const path = "/v1/orgs/acme/repos/website/deliveries/2/terraform-roots"
	reported := func(viewer func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
		return withEnvironments(func(f *orgFixture) *auth.Authentication {
			f.codeStore.TerraformReports[f.codeStore.DeliveryList[f.website.ID][1].ID] = []code.TerraformRootReport{
				{Name: "network", State: code.TerraformApplied, AddCount: 1, Resources: []code.TerraformResource{{Address: "example_network.this", Actions: []string{"create"}}}},
				{Name: "dns", State: code.TerraformUnchanged}}
			if viewer == nil {
				return nil
			}
			return viewer(f)
		})
	}
	type listed struct {
		Roots []DeliveryTerraformRoot `json:"roots"`
	}
	runOrgCases(t, []orgCase{
		{name: "a reader lists them in order", viewer: reported(maxReading), method: http.MethodGet, path: fixed(path), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[listed](t, body).Roots
				if len(got) != 2 || got[0].Name != "network" || got[0].State != "applied" || got[0].AddCount != 1 || len(got[0].Resources) != 1 ||
					got[0].Resources[0].Attributes == nil || got[1].Name != "dns" || got[1].Resources == nil {
					t.Errorf("roots = %+v, want network applied, then dns unchanged, no list null", got)
				}
			}},
		{name: "none reported", viewer: withEnvironments(maxReading), method: http.MethodGet, path: fixed(path), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[listed](t, body).Roots; got == nil || len(got) != 0 {
					t.Errorf("roots = %+v, want an empty list", got)
				}
			}},
		{name: "no such delivery", viewer: reported(maxReading), method: http.MethodGet,
			path: fixed("/v1/orgs/acme/repos/website/deliveries/99/terraform-roots"), wantStatus: 404},
		{name: "anonymous", viewer: reported(nil), method: http.MethodGet, path: fixed(path), wantStatus: 401, wantCode: "auth.unauthenticated"},
	})
}
