package rest

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/limits"
)

// archives is code.ArtifactStore in memory, which signs URLs when signs is set.
type archives struct {
	signs   bool
	written map[string][]byte
}

func (a archives) SignedURL(_ context.Context, _, _ uuid.UUID, name, method string) (string, error) {
	if !a.signs {
		return "", nil
	}
	return "https://store.example/" + name + "?" + method, nil
}

func (a archives) Write(_ context.Context, _, _ uuid.UUID, name string, body io.Reader, size int64) error {
	b, err := io.ReadAll(body)
	if err != nil || int64(len(b)) != size {
		return code.ErrArtifactSize
	}
	a.written[name] = b
	return nil
}

func (a archives) Open(_ context.Context, _, _ uuid.UUID, name string) (io.ReadCloser, error) {
	return io.NopCloser(bytes.NewReader(a.written[name])), nil
}

// withArtifacts has the code service keep artifacts of up to 100 bytes, in a store that signs URLs when signs is set:
// run #1, which ended, kept image, 3 bytes, for the installation's day, and asRunningRun's run #4, whose job keeps
// report, registered it, 3 bytes. It answers viewer's
// caller, or the running run without one.
func withArtifacts(signs bool, viewer func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		run := asRunningRun(f)
		first := f.codeStore.RunList[f.website.ID][0].ID
		f.codeStore.Artifacts = map[uuid.UUID][]code.RunArtifact{
			first:             {{Name: "image", Size: 3, CreatedAt: time.Date(2026, 12, 21, 9, 0, 0, 0, time.UTC)}},
			run.Credential.ID: {{Name: "report", Size: 3}},
		}
		f.codeStore.Kept = map[uuid.UUID][]string{first: {"image"}}
		runs := f.codeStore.RunList[f.website.ID]
		runs[len(runs)-1].Definition.Artifacts = []jobs.Artifact{{Name: "report", Source: "/reports"}}
		f.code.WithRunArtifacts(archives{signs: signs, written: map[string][]byte{"image": []byte("tar")}}, nil, 100, 24*time.Hour, 0)
		if viewer == nil {
			return run
		}
		return viewer(f)
	}
}

// quotas are every organization's limits.
type quotas limits.Limits

func (q quotas) Organization(context.Context, uuid.UUID) (limits.Limits, error) {
	return limits.Limits(q), nil
}

// withArtifactLimits is withArtifacts in a store that signs none, as the running run, under l: the runs hold image's 3
// bytes beside the report's own.
func withArtifactLimits(l limits.Limits) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		run := withArtifacts(false, nil)(f)
		f.code.WithRunArtifacts(archives{written: map[string][]byte{}}, quotas(l), 100, 24*time.Hour, 0)
		return run
	}
}

// refusedBy checks a refusal's detail, which says what is kept, what the archive adds and the limit.
func refusedBy(holder string) func(*testing.T, *orgFixture, []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		t.Helper()
		want := "This " + holder + " keeps 3 B of run artifacts, and this one adds 3 B: over its limit of 5 B. It wasn't kept; artifacts make room as they expire, and an administrator can raise the limit."
		if got := decode[Problem](t, body); got.Detail == nil || *got.Detail != want {
			t.Errorf("problem = %s, want detail %q", body, want)
		}
	}
}

// keptImage checks a list of run #1's artifacts: image alone, which expires the installation's day after it was kept.
func keptImage(t *testing.T, _ *orgFixture, body []byte) {
	t.Helper()
	got := decode[RunArtifacts](t, body).Artifacts
	if len(got) != 1 || got[0].Name != "image" || got[0].SizeBytes != 3 || got[0].DownloadURL != nil || got[0].Held ||
		got[0].ExpiresAt == nil || !got[0].ExpiresAt.Equal(time.Date(2026, 12, 22, 9, 0, 0, 0, time.UTC)) {
		t.Errorf("artifacts = %s", body)
	}
}

func TestRunArtifactsAPI(t *testing.T) {
	t.Parallel()
	const own, kept = runsPath + "/4/artifacts", runsPath + "/1/artifacts"
	tar := http.Header{"Content-Type": {"application/x-tar"}}
	runOrgCases(t, []orgCase{
		{name: "a run registers where the store signs", viewer: withArtifacts(true, nil), method: http.MethodPost, path: fixed(own),
			body: `{"name":"report","sizeBytes":3,"saveOnFailures":true}`, wantStatus: 201,
			wantHeader: http.Header{"Location": {own + "/report"}}, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[RunArtifactUpload](t, body); got.UploadURL == nil || *got.UploadURL != "https://store.example/report?PUT" {
					t.Errorf("upload = %s", body)
				}
			}},
		{name: "a run registers where the store signs none", viewer: withArtifacts(false, nil), method: http.MethodPost, path: fixed(own),
			body: `{"name":"report","sizeBytes":3}`, wantStatus: 201, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[RunArtifactUpload](t, body); got.UploadURL != nil {
					t.Errorf("upload = %s, want no URL", body)
				}
			}},
		{name: "past the largest", viewer: withArtifacts(false, nil), method: http.MethodPost, path: fixed(own),
			body: `{"name":"report","sizeBytes":101}`, wantStatus: 400, wantCode: "artifact.size_invalid"},
		{name: "at its organization's limit", viewer: withArtifactLimits(limits.Limits{RunArtifactsPerOrganization: 6, RunArtifactsTotal: 6}), method: http.MethodPost, path: fixed(own), body: `{"name":"report","sizeBytes":3}`, wantStatus: 201},
		{name: "over its organization's limit", viewer: withArtifactLimits(limits.Limits{RunArtifactsPerOrganization: 5}), method: http.MethodPost, path: fixed(own), body: `{"name":"report","sizeBytes":3}`, wantStatus: 409, wantCode: "limit.run_artifacts", check: refusedBy("organization")},
		{name: "over the installation's limit", viewer: withArtifactLimits(limits.Limits{RunArtifactsTotal: 5}), method: http.MethodPost, path: fixed(own), body: `{"name":"report","sizeBytes":3}`, wantStatus: 409, wantCode: "limit.run_artifacts_total", check: refusedBy("installation")},
		{name: "one the run's job doesn't keep", viewer: withArtifacts(false, nil), method: http.MethodPost, path: fixed(own),
			body: `{"name":"other","sizeBytes":3}`, wantStatus: 400, wantCode: "artifact.name_invalid"},
		{name: "a member registers none", viewer: withArtifacts(false, maxDeveloping), method: http.MethodPost, path: fixed(own),
			body: `{"name":"report","sizeBytes":3}`, wantStatus: 404},
		{name: "another run's number", viewer: withArtifacts(false, nil), method: http.MethodPost, path: fixed(runsPath + "/3/artifacts"),
			body: `{"name":"report","sizeBytes":3}`, wantStatus: 404},
		{name: "a run uploads what it registered", viewer: withArtifacts(false, nil), method: http.MethodPut,
			path: fixed(own + "/report/content"), body: "tar", header: tar, wantStatus: 204},
		{name: "a body of another size", viewer: withArtifacts(false, nil), method: http.MethodPut,
			path: fixed(own + "/report/content"), body: "tarball", header: tar, wantStatus: 409, wantCode: "artifact.size_mismatch"},
		{name: "an upload of one never registered", viewer: withArtifacts(false, nil), method: http.MethodPut,
			path: fixed(own + "/other/content"), body: "tar", header: tar, wantStatus: 404},
		{name: "a member uploads none", viewer: withArtifacts(false, maxDeveloping), method: http.MethodPut,
			path: fixed(own + "/report/content"), body: "tar", header: tar, wantStatus: 404},
		{name: "a Reader lists what a run kept", viewer: withArtifacts(false, maxReading), method: http.MethodGet, path: fixed(kept), wantStatus: 200,
			check: keptImage},
		{name: "one, with its URL where the store signs", viewer: withArtifacts(true, maxReading), method: http.MethodGet, path: fixed(kept + "/image"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[RunArtifact](t, body); got.DownloadURL == nil || *got.DownloadURL != "https://store.example/image?GET" {
					t.Errorf("artifact = %s", body)
				}
			}},
		{name: "its archive, redirected where the store signs", viewer: withArtifacts(true, maxReading), method: http.MethodGet,
			path: fixed(kept + "/image/content"), wantStatus: 302, wantHeader: http.Header{"Location": {"https://store.example/image?GET"}}},
		{name: "its archive, answered where the store signs none", viewer: withArtifacts(false, maxReading), method: http.MethodGet,
			path: fixed(kept + "/image/content"), wantStatus: 200,
			wantHeader: http.Header{"Content-Type": {"application/x-tar"}, "Content-Length": {"3"}, "Content-Disposition": {`attachment; filename="image.tar"`}},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if string(body) != "tar" {
					t.Errorf("archive = %q", body)
				}
			}},
		{name: "one the run never kept", viewer: withArtifacts(false, maxReading), method: http.MethodGet, path: fixed(kept + "/report"),
			wantStatus: 404, wantCode: "artifact.not_found"},
		{name: "someone who can't read the run", viewer: withArtifacts(false, nia), method: http.MethodGet, path: fixed(kept), wantStatus: 404},
		{name: "someone who can't read the run asks for an archive", viewer: withArtifacts(false, nia), method: http.MethodGet,
			path: fixed(kept + "/image/content"), wantStatus: 404},
	})
}

// deliveryToken is the token of a delivery of website, or of another repository of acme's when elsewhere says so, as
// the pod of an image root holds it.
func deliveryToken(elsewhere bool) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		target := auth.Principal{ID: uuid.New(), Kind: auth.KindTarget, DisplayName: "production"}
		repoID := f.website.ID
		if elsewhere {
			repoID = uuid.New()
		}
		return &auth.Authentication{User: auth.User{Principal: target}, Credential: auth.Credential{ID: uuid.New(), Kind: auth.CredentialDeliveryToken,
			PrincipalID: target.ID, OrgID: f.acme.ID, RepoID: repoID, Permissions: []string{"repo.read"}}}
	}
}

// TestRunArtifactsDeliveryToken checks what a delivery's token does with run artifacts: it downloads what a run of
// the delivery's own repository kept, as it reads that repository, which is how an image root's pod takes its image.
// It reads none of another repository's runs, and registers and uploads none.
func TestRunArtifactsDeliveryToken(t *testing.T) {
	t.Parallel()
	const kept = runsPath + "/1/artifacts"
	runOrgCases(t, []orgCase{
		{name: "its own repository's", viewer: withArtifacts(false, deliveryToken(false)), method: http.MethodGet, path: fixed(kept + "/image/content"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if string(body) != "tar" {
					t.Errorf("archive = %q", body)
				}
			}},
		{name: "another repository's delivery lists none", viewer: withArtifacts(false, deliveryToken(true)), method: http.MethodGet, path: fixed(kept),
			wantStatus: 404},
		{name: "another repository's delivery downloads none", viewer: withArtifacts(false, deliveryToken(true)), method: http.MethodGet,
			path: fixed(kept + "/image/content"), wantStatus: 404},
		{name: "it registers none", viewer: withArtifacts(false, deliveryToken(false)), method: http.MethodPost, path: fixed(runsPath + "/4/artifacts"),
			body: `{"name":"report","sizeBytes":3}`, wantStatus: 404},
		{name: "it uploads none", viewer: withArtifacts(false, deliveryToken(false)), method: http.MethodPut, path: fixed(runsPath + "/4/artifacts/report/content"),
			body: "tar", header: http.Header{"Content-Type": {"application/x-tar"}}, wantStatus: 404},
	})
}
