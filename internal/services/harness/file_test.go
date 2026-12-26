package harness_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/harness"
)

// screenID is the artifact that every file added to an issue becomes.
var screenID = uuid.MustParse("0190f1b2-0000-7000-8000-0000000000d1")

func (c *cobranch) AddIssueFile(_ context.Context, org string, number int64, f harness.IssueFile) (uuid.UUID, error) {
	if org != c.work.OrgSlug || number != 42 {
		return uuid.Nil, errors.New("the API answered 404, issue.not_found")
	}
	body, err := io.ReadAll(f.Body)
	if err != nil {
		return uuid.Nil, fmt.Errorf("reading the file: %w", err)
	}
	c.files = append(c.files, f.Name+" "+string(body)+" "+strconv.FormatInt(f.Size, 10)+" "+strconv.FormatBool(f.OpenToReaders))
	return screenID, nil
}

// issueFileCases are TestChat's cases of a task adding a file of its workspace to an issue.
func issueFileCases() []chatCase {
	add := func(args string) []harness.Turn {
		return []harness.Turn{calling(call("a", "add_issue_file", args)), done}
	}
	added := func(file, answer string) func(t *testing.T, c *cobranch, m *model) {
		return func(t *testing.T, c *cobranch, m *model) {
			if len(c.files) != 1 || c.files[0] != file {
				t.Errorf("added %q, want %q", c.files, file)
			}
			resultAtChat(2, answer, false)(t, c, m)
			prompts(t, m, []string{"add it there with add_issue_file"}, nil)
		}
	}
	return []chatCase{
		{name: "a file open to the issue's readers", branch: "tidy", checkout: &checkout{}, turns: add(`{"issue":42,"path":"shots/screen.png","open_to_readers":true}`),
			check: added("screen.png PNG 3 true", "Added screen.png to issue #42 as artifact "+screenID.String()+": everyone who can read the issue may open it.")},
		{name: "a closed file", branch: "tidy", checkout: &checkout{}, turns: add(`{"issue":42,"path":"shots/screen.png","open_to_readers":false}`),
			check: added("screen.png PNG 3 false", "Added screen.png to issue #42 as artifact "+screenID.String()+": only its owner")},
		{name: "a file without the answer", branch: "tidy", checkout: &checkout{}, turns: add(`{"issue":42,"path":"shots/screen.png"}`),
			check: resultAtChat(2, "add_issue_file failed: open_to_readers is missing", true)},
		{name: "a file that isn't there", branch: "tidy", checkout: &checkout{}, turns: add(`{"issue":42,"path":"gone.png","open_to_readers":true}`),
			check: resultAtChat(2, "add_issue_file failed: opening the file: no such file", true)},
		{name: "a file for an issue that isn't there", branch: "tidy", checkout: &checkout{}, turns: add(`{"issue":9,"path":"shots/screen.png","open_to_readers":true}`),
			check: resultAtChat(2, "add_issue_file failed: adding the file: the API answered 404", true)},
		{name: "a file without a workspace", branch: "tidy", turns: add(`{"issue":42,"path":"shots/screen.png","open_to_readers":true}`),
			check: func(t *testing.T, _ *cobranch, m *model) {
				if strings.Contains(strings.Join(toolNames(m.requests[0]), " "), "add_issue_file") {
					t.Error("a task without a workspace is offered add_issue_file")
				}
			}},
	}
}

func (c *cobranch) ArtifactBody(_ context.Context, org string, id uuid.UUID) (io.ReadCloser, error) {
	if org != c.work.OrgSlug || id != screenID {
		return nil, errors.New("the API answered 404, artifact.not_found")
	}
	return io.NopCloser(strings.NewReader("PNG")), nil
}

// saveArtifactCases are TestChat's cases of a task saving a file that an issue holds in its workspace.
func saveArtifactCases() []chatCase {
	save := func(id uuid.UUID, path string) []harness.Turn {
		return []harness.Turn{calling(call("a", "save_artifact", `{"id":"`+id.String()+`","path":"`+path+`"}`)), done}
	}
	workspace := &checkout{}
	return []chatCase{
		{name: "an issue's file saved", branch: "tidy", checkout: workspace, turns: save(screenID, "shots/screen.png"),
			check: func(t *testing.T, c *cobranch, m *model) {
				if len(workspace.saved) != 1 || workspace.saved[0] != "shots/screen.png PNG" {
					t.Errorf("saved %q", workspace.saved)
				}
				resultAtChat(2, "Saved artifact "+screenID.String()+", 3 bytes, to shots/screen.png.", false)(t, c, m)
			}},
		{name: "an artifact that isn't there saved", branch: "tidy", checkout: &checkout{}, turns: save(uuid.New(), "a"),
			check: resultAtChat(2, "save_artifact failed: reading the artifact: the API answered 404", true)},
		{name: "a file saved outside", branch: "tidy", checkout: &checkout{}, turns: save(screenID, "../a"),
			check: resultAtChat(2, "save_artifact failed: saving the artifact: ../a is outside", true)},
	}
}
