package rest

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"time"

	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/auth"
)

// issueFilesPattern and fileUploadsPattern are addIssueFile's route and uploadIssueFile's, whose body is a file.
const (
	issueFilesPattern  = http.MethodPost + " " + BaseURL + "/orgs/{org}/issues/{number}/files"
	fileUploadsPattern = http.MethodPost + " " + BaseURL + fileUploadsPath
	fileUploadsPath    = "/file-uploads"
)

// uploadTimeout bounds how long a file's bytes may take to arrive: what a server otherwise waits for without end.
const uploadTimeout = 10 * time.Minute

// uploadSizeKey is the context's key of the size a request declares for the file it carries.
type uploadSizeKey struct{}

// uploads gives a request that carries a file uploadTimeout to send it, and keeps the size it declares for
// its operation, whose generated request leaves it out.
func uploads(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Pattern != issueFilesPattern && r.Pattern != fileUploadsPattern {
			next.ServeHTTP(w, r)
			return
		}
		if err := http.NewResponseController(w).SetReadDeadline(time.Now().Add(uploadTimeout)); err != nil {
			slog.WarnContext(r.Context(), "Couldn't bound how long an upload lasts", "error", err)
		}
		next.ServeHTTP(w, r.WithContext(context.WithValue(r.Context(), uploadSizeKey{}, r.ContentLength)))
	})
}

// uploadSize is the size the request declares for the file it carries, or -1.
func uploadSize(ctx context.Context) int64 {
	if size, ok := ctx.Value(uploadSizeKey{}).(int64); ok {
		return size
	}
	return -1
}

// AddIssueFile adds a file to one of the organization's issues.
func (a api) AddIssueFile(ctx context.Context, req AddIssueFileRequestObject) (AddIssueFileResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	addedFile, err := a.issues.AddFile(ctx, v, org.ID, req.Number, artifacts.Upload{Name: req.Params.Name, Body: req.Body, Size: uploadSize(ctx)},
		req.Params.OpenToReaders)
	if err != nil {
		return nil, failIssue(err)
	}
	return AddIssueFile201JSONResponse{Body: issueArtifact(addedFile), Headers: AddIssueFile201ResponseHeaders{
		ETag: issueArtifactTag(addedFile), Location: artifactLocation(org.Slug, addedFile.ID)}}, nil
}

// WithRESTURL answers each upload password with its address under restURL, the REST API's public URL; without it,
// createIssueFileUpload makes none.
func WithRESTURL(restURL *url.URL) Option {
	return func(o *options) { o.restURL = restURL }
}

// CreateIssueFileUpload makes a password that adds one file to one of the organization's issues, and answers it with
// the address to send the file to, never to be cached.
func (a api) CreateIssueFileUpload(ctx context.Context, req CreateIssueFileUploadRequestObject) (CreateIssueFileUploadResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	if a.restURL == nil {
		return nil, refuse(http.StatusServiceUnavailable, "file_upload.unavailable", "This installation names no address of its REST API to send files to.")
	}
	org, err := a.org(ctx, v, req.Org)
	if err != nil {
		return nil, err
	}
	upload, password, err := a.issues.CreateFileUpload(ctx, v, org.ID, req.Number, req.Body.Name, req.Body.OpenToReaders)
	if err != nil {
		return nil, failIssue(err)
	}
	return CreateIssueFileUpload201JSONResponse{Body: IssueFileUpload{Password: password, ExpiresAt: upload.ExpiresAt.UTC(),
		Url: a.restURL.JoinPath(BaseURL, fileUploadsPath).String()}, Headers: CreateIssueFileUpload201ResponseHeaders{CacheControl: "no-store"}}, nil
}

// UploadIssueFile adds the file that an upload password was made for, as whoever asked for the password.
func (a api) UploadIssueFile(ctx context.Context, req UploadIssueFileRequestObject) (UploadIssueFileResponseObject, error) {
	addedFile, orgSlug, err := a.issues.UploadFile(ctx, req.Params.CobranchUploadPassword, req.Body, uploadSize(ctx))
	if errors.Is(err, auth.ErrUnauthenticated) {
		return nil, refuse(http.StatusUnauthorized, "file_upload.password_invalid", "The upload password is unknown, used already or expired: ask for another.")
	}
	if errors.Is(err, auth.ErrReadOnlyApp) {
		return nil, errReadOnlyApp
	}
	if err != nil {
		return nil, failIssue(err)
	}
	return UploadIssueFile201JSONResponse{Body: issueArtifact(addedFile), Headers: UploadIssueFile201ResponseHeaders{
		ETag: issueArtifactTag(addedFile), Location: artifactLocation(orgSlug, addedFile.ID)}}, nil
}
