package rest

import (
	"net/http"
	"strings"
	"testing"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
)

// copyingImages is rendering's fixture whose delivery #2 copies image root api.
func copyingImages(other bool) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		token := rendering(other)(f)
		f.codeStore.ImageRootNames[f.codeStore.DeliveryList[f.website.ID][1].ID] = []string{"api"}
		return token
	}
}

func TestReportDeliveryImageRootAPI(t *testing.T) {
	t.Parallel()
	const path = "/v1/orgs/acme/repos/website/deliveries/2/image-roots"
	digest, replaced := "sha256:"+strings.Repeat("a", 64), "sha256:"+strings.Repeat("b", 64)
	published := `{"name":"api","state":"published","source":"ci.example.com/api:1","sourceDigest":"` + digest + `","destinations":[
		{"reference":"prod.example.com/api:1","digest":"` + digest + `","state":"copied","replacedDigest":"` + replaced + `"}]}`
	json := http.Header{"Content-Type": {"application/json"}}
	kept := func(want ...code.ImageRootState) func(*testing.T, *orgFixture, []byte) {
		return func(t *testing.T, f *orgFixture, _ []byte) {
			reports := f.codeStore.ImageReports[f.codeStore.DeliveryList[f.website.ID][1].ID]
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
	post := func(name, body string, status int, code string, check func(*testing.T, *orgFixture, []byte)) orgCase {
		return orgCase{name: name, viewer: copyingImages(false), method: http.MethodPost, path: fixed(path), body: body, header: json,
			wantStatus: status, wantCode: code, check: check}
	}
	runOrgCases(t, []orgCase{
		{name: "its pod reports a copy", viewer: copyingImages(false), method: http.MethodPost, path: fixed(path), body: published, header: json,
			wantStatus: 201, wantHeader: http.Header{"Location": {path}}, check: func(t *testing.T, f *orgFixture, body []byte) {
				kept(code.ImagePublished)(t, f, body)
				r := f.codeStore.ImageReports[f.codeStore.DeliveryList[f.website.ID][1].ID][0]
				if r.Source != "ci.example.com/api:1" || r.SourceDigest != digest || len(r.Destinations) != 1 ||
					r.Destinations[0] != (code.ImageDestination{Reference: "prod.example.com/api:1", Digest: digest, State: code.ImageCopied, ReplacedDigest: replaced}) {
					t.Errorf("kept %+v, want the source's digest and its destination, with the digest its copy replaced", r)
				}
			}},
		post("it starts, without a digest or destinations", `{"name":"api","state":"copying","source":"ci.example.com/api:1"}`, 201, "", kept(code.ImageCopying)),
		post("a root it doesn't copy", `{"name":"worker","state":"unchanged","source":"ci.example.com/worker:1"}`, 409, "delivery.not_copying_image", kept()),
		post("an unknown state", `{"name":"api","state":"signed","source":"ci.example.com/api:1"}`, 400, "", kept()),
		post("a digest that is none", `{"name":"api","state":"copying","source":"ci.example.com/api:1","sourceDigest":"latest"}`, 400, "", kept()),
		post("a destination's unknown state", `{"name":"api","state":"published","source":"ci.example.com/api:1","destinations":[
			{"reference":"prod.example.com/api:1","digest":"","state":"pushed"}]}`, 400, "", kept()),
		post("a replaced digest that is none", `{"name":"api","state":"published","source":"ci.example.com/api:1","destinations":[
			{"reference":"prod.example.com/api:1","digest":"","state":"copied","replacedDigest":"latest"}]}`, 400, "", kept()),
		post("too many destinations", `{"name":"api","state":"published","source":"ci.example.com/api:1","destinations":[`+
			strings.TrimSuffix(strings.Repeat(`{"reference":"prod.example.com/api:1","digest":"","state":"missing"},`, code.MaxImageTags+1), ",")+`]}`, 400, "", kept()),
		{name: "another delivery's token", viewer: copyingImages(true), method: http.MethodPost, path: fixed(path), body: published, header: json,
			wantStatus: 403, wantCode: "auth.forbidden", check: kept()},
		{name: "a member who reads the repository", viewer: withEnvironments(maxReading), method: http.MethodPost, path: fixed(path), body: published,
			header: json, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "anonymous", viewer: withEnvironments(nil), method: http.MethodPost, path: fixed(path), body: published, header: json, wantStatus: 401,
			wantCode: "auth.unauthenticated"},
	})
}

func TestListDeliveryImageRootsAPI(t *testing.T) {
	t.Parallel()
	const path = "/v1/orgs/acme/repos/website/deliveries/2/image-roots"
	digest := "sha256:" + strings.Repeat("a", 64)
	reported := func(viewer func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
		return withEnvironments(func(f *orgFixture) *auth.Authentication {
			f.codeStore.ImageReports[f.codeStore.DeliveryList[f.website.ID][1].ID] = []code.ImageRootReport{
				{Name: "api", State: code.ImagePublished, Source: "ci.example.com/api:1", SourceDigest: digest,
					Destinations: []code.ImageDestination{{Reference: "prod.example.com/api:1", Digest: digest, State: code.ImageCopied, ReplacedDigest: digest},
						{Reference: "prod.example.com/api:latest", Digest: digest, State: code.ImagePresent}}},
				{Name: "worker", State: code.ImageCopying, Source: "ci.example.com/worker:1"}}
			if viewer == nil {
				return nil
			}
			return viewer(f)
		})
	}
	type listed struct {
		Roots []DeliveryImageRoot `json:"roots"`
	}
	runOrgCases(t, []orgCase{
		{name: "a reader lists them in order", viewer: reported(maxReading), method: http.MethodGet, path: fixed(path), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[listed](t, body).Roots
				if len(got) != 2 || got[0].Name != "api" || got[0].State != "published" || got[0].SourceDigest != digest || len(got[0].Destinations) != 2 ||
					got[0].Destinations[0].State != "copied" || deref(got[0].Destinations[0].ReplacedDigest) != digest || got[0].Destinations[1].ReplacedDigest != nil ||
					got[1].Name != "worker" || got[1].Destinations == nil {
					t.Errorf("roots = %+v, want api published, with what its copy replaced, then worker copying, no list null", got)
				}
			}},
		{name: "none reported", viewer: withEnvironments(maxReading), method: http.MethodGet, path: fixed(path), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[listed](t, body).Roots; got == nil || len(got) != 0 {
					t.Errorf("roots = %+v, want an empty list", got)
				}
			}},
		{name: "no such delivery", viewer: reported(maxReading), method: http.MethodGet,
			path: fixed("/v1/orgs/acme/repos/website/deliveries/99/image-roots"), wantStatus: 404},
		{name: "anonymous", viewer: reported(nil), method: http.MethodGet, path: fixed(path), wantStatus: 401, wantCode: "auth.unauthenticated"},
	})
}
