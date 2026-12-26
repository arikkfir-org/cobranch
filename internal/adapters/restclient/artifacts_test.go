package restclient

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/harness"
)

// planID is the one artifact the API holds, at version 2 and ETag "4"; versions made from another ETag are refused.
var planID = uuid.MustParse("0190f1b2-0000-7000-8000-0000000000a1")

// artifact answers the artifact calls, recording each in chats as its method, its path and its body.
func (a *api) artifact(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body) // a test's body always reads
	a.chats = append(a.chats, r.Method+" "+r.URL.EscapedPath()+" "+r.Header.Get("If-Match")+" "+strings.TrimSpace(string(body)))
	at := time.Date(2026, 11, 5, 9, 0, 0, 0, time.UTC)
	plan := Artifact{Id: planID, Title: "Plan", Kind: "document", Head: ptr[int32](2), MediaType: ptr("text/markdown"), CreatedAt: &at, UpdatedAt: &at}
	switch path := strings.TrimPrefix(r.URL.Path, "/v1/orgs/acme/"); {
	case r.Method == http.MethodPost && (path == "artifacts" || path == "repos/website/artifacts"):
		var in NewArtifact
		_ = json.Unmarshal(body, &in) // the client sends what it built
		made := Artifact{Id: *in.Id, Title: in.Title, Kind: in.Kind, Head: ptr[int32](1), MediaType: ptr(string(in.MediaType)), CreatedAt: &at, UpdatedAt: &at}
		if path != "artifacts" {
			made.Repository = &ArtifactRepository{Id: uuid.New(), Slug: "website"}
		}
		w.Header().Set("ETag", `"1"`)
		answer(w, http.StatusCreated, made)
	case path == "artifacts/"+planID.String():
		w.Header().Set("ETag", `"4"`)
		answer(w, http.StatusOK, plan)
	case path == "artifacts/"+planID.String()+"/versions/0":
		answer(w, http.StatusOK, ArtifactVersion{Id: uuid.New(), ArtifactID: planID, Number: 2, MediaType: "text/markdown", Body: ptr("# Plan\n"),
			Note: "Added the rollout", CreatedAt: at})
	case path == "artifacts/"+planID.String()+"/versions" && r.Header.Get("If-Match") != `"4"`:
		problem(w, http.StatusPreconditionFailed, "precondition.failed", "The artifact changed.")
	case path == "artifacts/"+planID.String()+"/versions":
		w.Header().Set("ETag", `"5"`)
		answer(w, http.StatusCreated, ArtifactVersion{Id: uuid.New(), ArtifactID: planID, Number: 3, MediaType: "text/markdown", CreatedAt: at})
	default:
		problem(w, http.StatusNotFound, "artifact.not_found", "No such artifact.")
	}
}

func TestArtifacts(t *testing.T) {
	t.Parallel()
	a := &api{}
	c, _ := client(t, a)
	ctx, made := context.Background(), uuid.MustParse("0190f1b2-0000-7000-8000-0000000000a2")
	got, err := c.CreateArtifact(ctx, "acme", harness.NewArtifact{ID: made, Repo: "website", Branch: "tidy", Title: "Notes", Kind: "report",
		Format: "text/markdown", Body: "# Notes", Note: "First"})
	if err != nil || got.ID != made || got.Repo != "website" || got.LatestVersion != 1 || got.ETag != `"1"` {
		t.Errorf("CreateArtifact() = %+v, %v", got, err)
	}
	if got, err := c.CreateArtifact(ctx, "acme", harness.NewArtifact{ID: made, Title: "Notes", Kind: "report", Format: "text/markdown", Body: "# Notes"}); err != nil || got.Repo != "" {
		t.Errorf("CreateArtifact() of none = %+v, %v", got, err)
	}
	read, err := c.Artifact(ctx, "acme", planID, 0)
	if err != nil || read.Title != "Plan" || read.LatestVersion != 2 || read.ETag != `"4"` || read.Version.Number != 2 || read.Version.Body != "# Plan\n" ||
		read.Version.Format != "text/markdown" || read.Version.Note != "Added the rollout" {
		t.Errorf("Artifact() = %+v, %v", read, err)
	}
	if _, err := c.Artifact(ctx, "acme", made, 0); err == nil || !strings.Contains(err.Error(), "404") {
		t.Errorf("Artifact() of none = %v", err)
	}
	version := harness.ArtifactVersion{ID: made, Format: "text/markdown", Body: "# Plan, again"}
	if n, tag, err := c.AddArtifactVersion(ctx, "acme", planID, `"4"`, version); err != nil || n != 3 || tag != `"5"` {
		t.Errorf("AddArtifactVersion() = %d, %q, %v", n, tag, err)
	}
	if _, _, err := c.AddArtifactVersion(ctx, "acme", planID, `"3"`, version); !errors.Is(err, harness.ErrArtifactChanged) {
		t.Errorf("AddArtifactVersion() from an old ETag = %v", err)
	}
	checkArtifactCalls(t, a.chats, made)
}

// checkArtifactCalls checks the calls TestArtifacts made, as the API took them.
func checkArtifactCalls(t *testing.T, calls []string, made uuid.UUID) {
	t.Helper()
	plan := "/v1/orgs/acme/artifacts/" + planID.String()
	want := []string{
		`POST /v1/orgs/acme/repos/website/artifacts  {"body":"# Notes","branch":"tidy","id":"` + made.String() + `","kind":"report","mediaType":"text/markdown","note":"First","title":"Notes"}`,
		`POST /v1/orgs/acme/artifacts  {"body":"# Notes","id":"` + made.String() + `","kind":"report","mediaType":"text/markdown","title":"Notes"}`,
		"GET " + plan + "  ",
		"GET " + plan + "/versions/0  ",
		"GET /v1/orgs/acme/artifacts/" + made.String() + "  ",
		`POST ` + plan + `/versions "4" {"body":"# Plan, again","id":"` + made.String() + `","mediaType":"text/markdown"}`,
		`POST ` + plan + `/versions "3" {"body":"# Plan, again","id":"` + made.String() + `","mediaType":"text/markdown"}`,
	}
	if len(calls) != len(want) {
		t.Fatalf("the API took %q", calls)
	}
	for i, w := range want {
		if strings.TrimSpace(calls[i]) != strings.TrimSpace(w) {
			t.Errorf("call %d = %q, want %q", i+1, calls[i], w)
		}
	}
}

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
