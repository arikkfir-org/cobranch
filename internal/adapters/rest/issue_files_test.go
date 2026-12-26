package rest

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"testing/iotest"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/artifacts/artifactstest"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/limits"
)

// fileID is the artifact withFile makes.
var fileID = uuid.MustParse("0190f1b2-0000-7000-8000-0000000000f1")

// withFile gives the fixture Olivia's file name, which holds content and reaches nobody else.
func withFile(name, content string) func(f *orgFixture) {
	return func(f *orgFixture) {
		ctx := context.Background()
		n, _, err := f.artifacts.StoreFile(ctx, f.olivia.User, f.acme.ID, artifacts.Upload{Name: name, Body: strings.NewReader(content), Size: int64(len(content))})
		if err != nil {
			panic(err)
		}
		n.Artifact.ID, n.First.ID = fileID, fileID
		if _, err := f.artifactStore.Create(ctx, f.olivia.User.ID, n, 0); err != nil {
			panic(err)
		}
	}
}

// fileLimits caps every file at 20 bytes, and an organization's artifacts at 1000.
type fileLimits struct{}

func (fileLimits) Organization(context.Context, uuid.UUID) (limits.Limits, error) {
	return limits.Limits{ArtifactFileSize: 20, ArtifactsPerOrganization: 1000}, nil
}

func TestAddIssueFileAPI(t *testing.T) {
	t.Parallel()
	const files = "/v1/orgs/acme/issues/1/files"
	for _, tc := range []struct {
		name   string
		viewer func(f *orgFixture) *auth.Authentication
		path   string
		body   io.Reader
		// size is what the request declares, when it isn't its body's.
		size int64
		// fail is what the object store refuses the bytes with.
		fail       error
		wantStatus int
		wantCode   string
		wantHeader http.Header
	}{
		{name: "open", viewer: maxim, path: files + "?name=crash.log&openToReaders=true", body: strings.NewReader("it broke\n"), wantStatus: 201},
		{name: "closed, of an unsaid size", viewer: maxim, path: files + "?name=crash.log&openToReaders=false", body: strings.NewReader("it broke\n"), size: -1, wantStatus: 201},
		{name: "without the answer", viewer: maxim, path: files + "?name=crash.log", body: strings.NewReader("it broke\n"), wantStatus: 400,
			wantCode: "artifact.open_to_readers_required"},
		{name: "without a name", viewer: maxim, path: files + "?openToReaders=true", body: strings.NewReader("it broke\n"), wantStatus: 400, wantCode: "request.invalid"},
		{name: "an empty one", viewer: maxim, path: files + "?name=crash.log&openToReaders=true", body: strings.NewReader(""), wantStatus: 400, wantCode: "artifact.file_empty"},
		{name: "one too large", viewer: maxim, path: files + "?name=crash.log&openToReaders=true", body: strings.NewReader(strings.Repeat("a", 21)), wantStatus: 413,
			wantCode: "limit.artifact_file"},
		{name: "one too large that doesn't say so", viewer: maxim, path: files + "?name=crash.log&openToReaders=true", body: strings.NewReader(strings.Repeat("a", 90)), size: -1,
			wantStatus: 413, wantCode: "limit.artifact_file"},
		{name: "one said to be too large, before its bytes are read", viewer: maxim, path: files + "?name=crash.log&openToReaders=true", size: 1000,
			body: iotest.ErrReader(errors.New("read")), wantStatus: 413, wantCode: "limit.artifact_file"},
		{name: "one that stops", viewer: maxim, path: files + "?name=crash.log&openToReaders=true", size: 9,
			body: io.MultiReader(strings.NewReader("it"), iotest.ErrReader(errors.New("the connection broke"))), wantStatus: 408, wantCode: "artifact.upload_interrupted"},
		{name: "one more than the server takes at once", viewer: maxim, path: files + "?name=crash.log&openToReaders=true", body: strings.NewReader("a"), fail: artifacts.ErrFilesBusy,
			wantStatus: 503, wantCode: "artifact.uploads_busy", wantHeader: http.Header{"Retry-After": {"5"}}},
		{name: "on an issue that isn't", viewer: maxim, path: "/v1/orgs/acme/issues/99/files?name=crash.log&openToReaders=true", body: strings.NewReader("a"), wantStatus: 404,
			wantCode: "issue.not_found"},
		{name: "an outsider's", viewer: nia, path: files + "?name=crash.log&openToReaders=true", body: strings.NewReader("a"), wantStatus: 404},
		{name: "a visitor's on a public issue", viewer: publicly(nia), path: files + "?name=crash.log&openToReaders=true", body: strings.NewReader("a"), wantStatus: 404,
			wantCode: "organization.not_found"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newOrgFixture(t)
			f.artifacts.WithLimits(fileLimits{}).WithFiles(&artifactstest.Files{Fail: tc.fail})
			viewer := withIssues(tc.viewer)(f)
			req := httptest.NewRequest(http.MethodPost, tc.path, tc.body)
			if tc.size != 0 {
				req.ContentLength = tc.size
			}
			req.Header.Set("Content-Type", "application/octet-stream")
			rec := f.serve(viewer, req)
			orgCase{wantStatus: tc.wantStatus, wantCode: tc.wantCode, wantHeader: tc.wantHeader}.verify(t, f, rec)
			if tc.wantStatus != http.StatusCreated {
				return
			}
			got := decode[IssueArtifact](t, rec.Body.Bytes())
			if got.Title != "crash.log" || got.Kind != ArtifactKindFile || got.OpenToReaders != strings.Contains(tc.path, "openToReaders=true") || !got.Manageable ||
				rec.Header().Get("Etag") != `"1"` || rec.Header().Get("Location") != "/v1/orgs/acme/artifacts/"+got.Id.String() {
				t.Errorf("answered %v %s", rec.Header(), rec.Body)
			}
		})
	}
}

// passwords is issues.FileUploads over one password, "password", for crash.log on ACME-1, closed, as Max.
type passwords struct {
	f     *orgFixture
	asked []auth.FileUpload
}

func (p *passwords) IssueFileUpload(_ context.Context, a auth.Authentication, u auth.FileUpload) (auth.FileUpload, string, error) {
	u.RequestedBy, u.ExpiresAt = a.User.ID, now.Add(auth.FileUploadLifetime)
	p.asked = append(p.asked, u)
	return u, "password", nil
}

func (p *passwords) SpendFileUpload(_ context.Context, password string) (auth.FileUpload, auth.Authentication, error) {
	upload := auth.FileUpload{OrgID: p.f.acme.ID, OrgSlug: "acme", IssueNumber: 1, FileName: "crash.log"}
	switch password {
	case "password":
		return upload, *maxim(p.f), nil
	case "narrowed":
		return upload, *signedInApp(p.f.max, auth.OAuthRead), nil
	default:
		return auth.FileUpload{}, auth.Authentication{}, auth.ErrUnauthenticated
	}
}

// strangers knows no credential.
type strangers struct{}

func (strangers) Authenticate(context.Context, string) (auth.Authentication, error) {
	return auth.Authentication{}, auth.ErrUnauthenticated
}

func TestCreateIssueFileUploadAPI(t *testing.T) {
	t.Parallel()
	const path, open = "/v1/orgs/acme/issues/1/file-uploads", `{"name":"crash.log","openToReaders":true}`
	for _, tc := range []struct {
		name       string
		viewer     func(f *orgFixture) *auth.Authentication
		path       string
		body       string
		noURL      bool
		wantStatus int
		wantCode   string
	}{
		{name: "for a file", viewer: maxim, path: path, body: open, wantStatus: 201},
		{name: "without the answer", viewer: maxim, path: path, body: `{"name":"crash.log"}`, wantStatus: 400, wantCode: "artifact.open_to_readers_required"},
		{name: "without a name", viewer: maxim, path: path, body: `{"openToReaders":true}`, wantStatus: 400, wantCode: "artifact.title_invalid"},
		{name: "on an issue that isn't", viewer: maxim, path: "/v1/orgs/acme/issues/99/file-uploads", body: open, wantStatus: 404, wantCode: "issue.not_found"},
		{name: "an outsider's", viewer: nia, path: path, body: open, wantStatus: 404, wantCode: "organization.not_found"},
		{name: "a visitor's on a public issue", viewer: publicly(nia), path: path, body: open, wantStatus: 404, wantCode: "organization.not_found"},
		{name: "of an app that may only read", viewer: func(f *orgFixture) *auth.Authentication { return signedInApp(f.max, auth.OAuthRead) }, path: path, body: open,
			wantStatus: 403, wantCode: "app.read_only"},
		{name: "nobody's", viewer: func(*orgFixture) *auth.Authentication { return nil }, path: path, body: open, wantStatus: 401, wantCode: "auth.unauthenticated"},
		{name: "on an installation that names no address", viewer: maxim, path: path, body: open, noURL: true, wantStatus: 503, wantCode: "file_upload.unavailable"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newOrgFixture(t)
			uploads := &passwords{f: f}
			f.artifacts.WithFiles(&artifactstest.Files{})
			f.issues.WithFileUploads(uploads)
			restURL := &url.URL{Scheme: "https", Host: "acme.example", Path: "/api"}
			if tc.noURL {
				restURL = nil
			}
			req := httptest.NewRequest(http.MethodPost, tc.path, strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/json")
			rec := f.serve(withIssues(tc.viewer)(f), req, WithRESTURL(restURL))
			orgCase{wantStatus: tc.wantStatus, wantCode: tc.wantCode}.verify(t, f, rec)
			if tc.wantStatus != http.StatusCreated {
				if len(uploads.asked) != 0 {
					t.Errorf("made %+v", uploads.asked)
				}
				return
			}
			got := decode[IssueFileUpload](t, rec.Body.Bytes())
			if got.Password != "password" || got.Url != "https://acme.example/api/v1/file-uploads" || !got.ExpiresAt.Equal(now.Add(time.Hour)) ||
				rec.Header().Get("Cache-Control") != "no-store" || len(uploads.asked) != 1 || !uploads.asked[0].OpenToReaders || uploads.asked[0].FileName != "crash.log" {
				t.Errorf("answered %v %s for %+v", rec.Header(), rec.Body, uploads.asked)
			}
		})
	}
}

func TestUploadIssueFileAPI(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name string
		// bearer is another credential on the request, which nobody knows.
		bearer     string
		password   string
		body       string
		wantStatus int
		wantCode   string
	}{
		{name: "with the password alone", password: "password", body: "it broke\n", wantStatus: 201},
		{name: "beside a credential that is nobody's", bearer: "put-there-by-a-network", password: "password", body: "it broke\n", wantStatus: 201},
		{name: "as an app that may only read since", password: "narrowed", body: "it broke\n", wantStatus: 403, wantCode: "app.read_only"},
		{name: "with another password", password: "guess", body: "it broke\n", wantStatus: 401, wantCode: "file_upload.password_invalid"},
		{name: "without one", body: "it broke\n", wantStatus: 400, wantCode: "request.invalid"},
		{name: "one too large", password: "password", body: strings.Repeat("a", 21), wantStatus: 413, wantCode: "limit.artifact_file"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newOrgFixture(t)
			f.artifacts.WithLimits(fileLimits{}).WithFiles(&artifactstest.Files{})
			f.issues.WithFileUploads(&passwords{f: f})
			withIssues(maxim)(f)
			req := httptest.NewRequest(http.MethodPost, "/v1/file-uploads", strings.NewReader(tc.body))
			req.Header.Set("Content-Type", "application/octet-stream")
			if tc.password != "" {
				req.Header.Set("Cobranch-Upload-Password", tc.password)
			}
			if tc.bearer != "" {
				req.Header.Set("Authorization", "Bearer "+tc.bearer)
			}
			rec := httptest.NewRecorder()
			server.Authenticate("cobranch-session", strangers{}, "", f.handler()).ServeHTTP(rec, req)
			orgCase{wantStatus: tc.wantStatus, wantCode: tc.wantCode}.verify(t, f, rec)
			if tc.wantStatus != http.StatusCreated {
				return
			}
			got := decode[IssueArtifact](t, rec.Body.Bytes())
			if got.Title != "crash.log" || got.OpenToReaders || got.AttachedBy == nil || got.AttachedBy.Id != f.max.User.ID ||
				rec.Header().Get("Etag") != `"1"` || rec.Header().Get("Location") != "/v1/orgs/acme/artifacts/"+got.Id.String() {
				t.Errorf("answered %v %s", rec.Header(), rec.Body)
			}
		})
	}
}

// deadlineRecorder records the deadline a handler sets for reading the request.
type deadlineRecorder struct {
	*httptest.ResponseRecorder
	readDeadline time.Time
}

func (d *deadlineRecorder) SetReadDeadline(t time.Time) error {
	d.readDeadline = t
	return nil
}

func TestUploads(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		pattern     string
		wantTimeout time.Duration
		wantSize    int64
	}{
		{name: "a file", pattern: issueFilesPattern, wantTimeout: uploadTimeout, wantSize: 9},
		{name: "a file with a password", pattern: fileUploadsPattern, wantTimeout: uploadTimeout, wantSize: 9},
		{name: "another request", pattern: http.MethodPost + " " + BaseURL + "/orgs/{org}/issues", wantSize: -1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var size int64
			mux := http.NewServeMux()
			mux.Handle(tc.pattern, uploads(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) { size = uploadSize(r.Context()) })))
			path := strings.NewReplacer(http.MethodPost+" ", "", "{org}", "acme", "{number}", "1").Replace(tc.pattern)
			rec := &deadlineRecorder{ResponseRecorder: httptest.NewRecorder()}
			before := time.Now()
			mux.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, path, strings.NewReader("it broke\n")))
			if size != tc.wantSize {
				t.Errorf("the size is %d, want %d", size, tc.wantSize)
			}
			if tc.wantTimeout == 0 {
				if !rec.readDeadline.IsZero() {
					t.Errorf("the deadline is %s, want none", rec.readDeadline)
				}
				return
			}
			if got := rec.readDeadline.Sub(before); got < tc.wantTimeout || got > tc.wantTimeout+time.Minute {
				t.Errorf("the deadline is in %s, want %s", got, tc.wantTimeout)
			}
		})
	}
}
