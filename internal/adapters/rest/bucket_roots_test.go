package rest

import (
	"net/http"
	"reflect"
	"strings"
	"testing"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
)

// publishingBuckets is rendering's fixture whose delivery #2 publishes bucket root site.
func publishingBuckets(other bool) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		token := rendering(other)(f)
		f.codeStore.BucketRootNames[f.codeStore.DeliveryList[f.website.ID][1].ID] = []string{"site"}
		return token
	}
}

func TestReportDeliveryBucketRootAPI(t *testing.T) {
	t.Parallel()
	const path = "/v1/orgs/acme/repos/website/deliveries/2/bucket-roots"
	const start = `{"name":"site","state":"published","source":"artifact dist of run #4","bucket":"web","destination":"gs://example-bucket/"`
	published := start + `,"counts":{"written":1,"deleted":1},"objects":[{"key":"setup.sh","state":"written"},{"key":"bundles/a.tar.gz","state":"deleted"}]}`
	json := http.Header{"Content-Type": {"application/json"}}
	kept := func(want ...code.BucketRootState) func(*testing.T, *orgFixture, []byte) {
		return func(t *testing.T, f *orgFixture, _ []byte) {
			reports := f.codeStore.BucketReports[f.codeStore.DeliveryList[f.website.ID][1].ID]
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
		return orgCase{name: name, viewer: publishingBuckets(false), method: http.MethodPost, path: fixed(path), body: body, header: json,
			wantStatus: status, wantCode: code, check: check}
	}
	runOrgCases(t, []orgCase{
		{name: "its pod reports an upload", viewer: publishingBuckets(false), method: http.MethodPost, path: fixed(path), body: published, header: json,
			wantStatus: 201, wantHeader: http.Header{"Location": {path}}, check: func(t *testing.T, f *orgFixture, body []byte) {
				kept(code.BucketPublished)(t, f, body)
				r := f.codeStore.BucketReports[f.codeStore.DeliveryList[f.website.ID][1].ID][0]
				want := code.BucketRootReport{Name: "site", State: code.BucketPublished, Source: "artifact dist of run #4", Bucket: "web", Destination: "gs://example-bucket/",
					Counts:  map[code.ObjectState]int{code.ObjectWritten: 1, code.ObjectDeleted: 1},
					Objects: []code.BucketObject{{Key: "setup.sh", State: code.ObjectWritten}, {Key: "bundles/a.tar.gz", State: code.ObjectDeleted}}}
				if !reflect.DeepEqual(r, want) {
					t.Errorf("kept %+v, want %+v", r, want)
				}
			}},
		post("it starts, without counts or objects", strings.Replace(start, "published", "publishing", 1)+`}`, 201, "", kept(code.BucketPublishing)),
		post("a root it doesn't publish", strings.Replace(start, "site", "docs", 1)+`}`, 409, "delivery.not_publishing_bucket", kept()),
		post("an unknown state", strings.Replace(start, "published", "uploaded", 1)+`}`, 400, "", kept()),
		post("no destination", `{"name":"site","state":"published","source":"artifact dist of run #4"}`, 400, "", kept()),
		post("a count of an unknown state", start+`,"counts":{"kept":1}}`, 400, "", kept()),
		post("an object's unknown state", start+`,"objects":[{"key":"setup.sh","state":"kept"}]}`, 400, "", kept()),
		post("an object without a key", start+`,"objects":[{"key":"","state":"written"}]}`, 400, "", kept()),
		post("too many objects", start+`,"objects":[`+
			strings.TrimSuffix(strings.Repeat(`{"key":"a","state":"unchanged"},`, code.MaxReportedObjects+1), ",")+`]}`, 400, "", kept()),
		{name: "another delivery's token", viewer: publishingBuckets(true), method: http.MethodPost, path: fixed(path), body: published, header: json,
			wantStatus: 403, wantCode: "auth.forbidden", check: kept()},
		{name: "a member who reads the repository", viewer: withEnvironments(maxReading), method: http.MethodPost, path: fixed(path), body: published,
			header: json, wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "anonymous", viewer: withEnvironments(nil), method: http.MethodPost, path: fixed(path), body: published, header: json, wantStatus: 401,
			wantCode: "auth.unauthenticated"},
	})
}

func TestListDeliveryBucketRootsAPI(t *testing.T) {
	t.Parallel()
	const path = "/v1/orgs/acme/repos/website/deliveries/2/bucket-roots"
	reported := func(viewer func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
		return withEnvironments(func(f *orgFixture) *auth.Authentication {
			f.codeStore.BucketReports[f.codeStore.DeliveryList[f.website.ID][1].ID] = []code.BucketRootReport{
				{Name: "site", State: code.BucketPublished, Source: "artifact dist of run #4", Bucket: "web", Destination: "gs://example-bucket/",
					Counts:  map[code.ObjectState]int{code.ObjectWritten: 1, code.ObjectUnchanged: 7},
					Objects: []code.BucketObject{{Key: "setup.sh", State: code.ObjectWritten}}},
				{Name: "docs", State: code.BucketPublishing, Source: "artifact docs of run #4", Destination: "gs://example-bucket/docs/"}}
			if viewer == nil {
				return nil
			}
			return viewer(f)
		})
	}
	type listed struct {
		Roots []DeliveryBucketRoot `json:"roots"`
	}
	runOrgCases(t, []orgCase{
		{name: "a reader lists them in order", viewer: reported(maxReading), method: http.MethodGet, path: fixed(path), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[listed](t, body).Roots
				if len(got) != 2 || got[0].Name != "site" || got[0].State != "published" || got[0].Destination != "gs://example-bucket/" ||
					got[0].Counts["written"] != 1 || got[0].Counts["unchanged"] != 7 || len(got[0].Objects) != 1 || got[0].Objects[0].State != "written" ||
					got[1].Name != "docs" || got[1].Objects == nil || got[1].Counts == nil || deref(got[0].Bucket) != "web" || got[1].Bucket != nil {
					t.Errorf("roots = %+v, want site published to bucket web, with its counts and its object, then docs publishing, nothing null", got)
				}
			}},
		{name: "none reported", viewer: withEnvironments(maxReading), method: http.MethodGet, path: fixed(path), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[listed](t, body).Roots; got == nil || len(got) != 0 {
					t.Errorf("roots = %+v, want an empty list", got)
				}
			}},
		{name: "no such delivery", viewer: reported(maxReading), method: http.MethodGet,
			path: fixed("/v1/orgs/acme/repos/website/deliveries/99/bucket-roots"), wantStatus: 404},
		{name: "anonymous", viewer: reported(nil), method: http.MethodGet, path: fixed(path), wantStatus: 401, wantCode: "auth.unauthenticated"},
	})
}
