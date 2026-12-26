package restclient

import (
	"context"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/harness"
)

// planID is the one artifact the API holds.
var planID = uuid.MustParse("0190f1b2-0000-7000-8000-0000000000a1")

// issueFile answers a file added to issue 12, recording it in chats as its query, its declared size and its bytes; it
// is out of room for one named full.log.
func (a *api) issueFile(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body) // a test's body always reads
	a.chats = append(a.chats, r.URL.RawQuery+" "+strconv.FormatInt(r.ContentLength, 10)+" "+string(body))
	if r.URL.Query().Get("name") == "full.log" {
		problem(w, http.StatusConflict, "limit.artifacts", "The organization is full.")
		return
	}
	answer(w, http.StatusCreated, IssueArtifact{Id: planID, Title: "crash.log", Kind: "file"})
}

func TestAddIssueFile(t *testing.T) {
	t.Parallel()
	a := &api{}
	c, _ := client(t, a)
	file := harness.IssueFile{Name: "crash.log", Body: strings.NewReader("it broke"), Size: 8, OpenToReaders: true}
	if id, err := c.AddIssueFile(context.Background(), "acme", 12, file); err != nil || id != planID {
		t.Errorf("AddIssueFile() = %s, %v", id, err)
	}
	if want := []string{"name=crash.log&openToReaders=true 8 it broke"}; !slices.Equal(a.chats, want) {
		t.Errorf("the API took %q, want %q", a.chats, want)
	}
	full := harness.IssueFile{Name: "full.log", Body: strings.NewReader("a"), Size: 1}
	if _, err := c.AddIssueFile(context.Background(), "acme", 12, full); err == nil || !strings.Contains(err.Error(), "409, limit.artifacts: The organization is full.") {
		t.Errorf("AddIssueFile() without room = %v", err)
	}
}

// raw answers the bytes of artifact planID alone.
func (a *api) raw(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path != "/v1/orgs/acme/artifacts/"+planID.String()+"/versions/0/raw" {
		problem(w, http.StatusNotFound, "artifact.not_found", "There is no such artifact.")
		return
	}
	_, _ = io.WriteString(w, "\x89PNG\x00") // a test's answer always writes
}

func TestArtifactBody(t *testing.T) {
	t.Parallel()
	c, _ := client(t, &api{})
	body, err := c.ArtifactBody(context.Background(), "acme", planID)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = body.Close() }()
	if got, err := io.ReadAll(body); err != nil || string(got) != "\x89PNG\x00" {
		t.Errorf("ArtifactBody() = %q, %v", got, err)
	}
	if _, err := c.ArtifactBody(context.Background(), "acme", uuid.New()); err == nil || !strings.Contains(err.Error(), "404, artifact.not_found") {
		t.Errorf("ArtifactBody() of none = %v", err)
	}
}
