package rest

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"cobranch.dev/internal/services/artifacts"
)

// issueFilesPattern is addIssueFile's route, whose body is a file.
const issueFilesPattern = http.MethodPost + " " + BaseURL + "/orgs/{org}/issues/{number}/files"

// uploadTimeout bounds how long a file's bytes may take to arrive: what a server otherwise waits for without end.
const uploadTimeout = 10 * time.Minute

// uploadSizeKey is the context's key of the size a request declares for the file it carries.
type uploadSizeKey struct{}

// uploads gives a request that carries a file uploadTimeout to send it, and keeps the size it declares for
// AddIssueFile, whose generated request leaves it out.
func uploads(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Pattern != issueFilesPattern {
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
