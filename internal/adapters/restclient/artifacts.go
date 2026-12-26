package restclient

import (
	"context"
	"fmt"
	"io"
	"net/http"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/harness"
)

// ArtifactBody answers the bytes of the newest version of one of the organization's artifacts, as they arrive; the
// caller closes them (harness.Cobranch).
func (c *API) ArtifactBody(ctx context.Context, org string, id uuid.UUID) (io.ReadCloser, error) {
	what := "reading the body of artifact " + id.String()
	resp, err := c.api.GetArtifactVersionRaw(ctx, org, id, 0, nil)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", what, err)
	}
	if resp.StatusCode == http.StatusOK {
		return resp.Body, nil
	}
	defer func() { _ = resp.Body.Close() }() // read only
	problem, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, fmt.Errorf("%s: reading the API's %d: %w", what, resp.StatusCode, err)
	}
	return nil, refused(what, resp.StatusCode, problem)
}

// AddIssueFile adds a file to one of the organization's issues, by its number, and answers the artifact it became
// (harness.Cobranch). It is sent once, since each file taken is another artifact.
func (c *API) AddIssueFile(ctx context.Context, org string, number int64, f harness.IssueFile) (uuid.UUID, error) {
	what := fmt.Sprintf("adding %s to issue #%d", f.Name, number)
	withSize := func(_ context.Context, req *http.Request) error {
		req.ContentLength = f.Size
		return nil
	}
	r, err := c.api.AddIssueFileWithBodyWithResponse(Once(ctx), org, int(number), &AddIssueFileParams{Name: f.Name, OpenToReaders: &f.OpenToReaders},
		"application/octet-stream", f.Body, withSize)
	if err != nil {
		return uuid.Nil, fmt.Errorf("%s: %w", what, err)
	}
	if r.JSON201 == nil {
		return uuid.Nil, refused(what, r.StatusCode(), r.Body)
	}
	return r.JSON201.Id, nil
}
