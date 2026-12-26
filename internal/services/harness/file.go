package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strconv"

	"github.com/google/uuid"
)

// addIssueFileSpec describes add_issue_file, the tool that adds a file of the workspace to an issue, to the model.
var addIssueFileSpec = Spec{
	Name: "add_issue_file",
	Description: "Adds a file of the workspace, such as a screenshot or a log, to one of the organization's issues, " +
		"where whoever assigned the task owns it. Say with open_to_readers who else may open it: true for everyone " +
		"who can read the issue, visitors included while the issue is public, false for nobody until its owner " +
		"shares it. It has no default: choose false unless you were told to open it, or it plainly holds nothing private.",
	Parameters: json.RawMessage(`{"type":"object","properties":{` +
		`"issue":{"type":"integer","minimum":1,"description":"The issue's number, 42 for ACME-42"},` +
		`"path":{"type":"string","description":"The file, relative to the workspace"},` +
		`"open_to_readers":{"type":"boolean","description":"Whether everyone who can read the issue may open the file"}},` +
		`"required":["issue","path","open_to_readers"]}`),
}

// saveArtifactSpec describes save_artifact, the tool that brings an artifact, such as an issue's file, into the
// workspace, to the model.
var saveArtifactSpec = Spec{
	Name: "save_artifact",
	Description: "Saves the newest version of one of the organization's artifacts that you may read in the workspace, " +
		"such as a log or a picture that an issue holds, whose ID is in its address. It replaces what the path held.",
	Parameters: json.RawMessage(`{"type":"object","properties":{` +
		`"id":{"type":"string","description":"The artifact's ID"},` +
		`"path":{"type":"string","description":"Where to save it, relative to the workspace"}},` +
		`"required":["id","path"]}`),
}

// IssueFile is a file of the workspace to add to an issue, open to the issue's readers or not.
type IssueFile struct {
	Name          string
	Body          io.Reader
	Size          int64
	OpenToReaders bool
}

// fileTools are the tools that move files between the workspace and Cobranch: none for a task without a workspace, or that its kind keeps
// quiet.
func (r *run) fileTools() []Tool {
	if r.checkout == nil || r.kit.Quiet {
		return nil
	}
	return []Tool{chatTool{spec: addIssueFileSpec, run: r.addIssueFile}, chatTool{spec: saveArtifactSpec, run: r.saveArtifact}}
}

// saveArtifact saves the artifact the call names at the path it names.
func (r *run) saveArtifact(ctx context.Context, c Call) (string, error) {
	var a struct {
		ID   string `json:"id"`
		Path string `json:"path"`
	}
	if err := decode(c.Arguments, &a); err != nil {
		return "", err
	}
	id, err := uuid.Parse(a.ID)
	if err != nil {
		return "", fmt.Errorf("%q is no artifact's ID: %w", a.ID, err)
	}
	body, err := r.cobranch.ArtifactBody(ctx, r.work.OrgSlug, id)
	if err != nil {
		return "", fmt.Errorf("reading the artifact: %w", err)
	}
	defer func() { _ = body.Close() }() // read only
	size, err := r.checkout.Save(a.Path, body)
	if err != nil {
		return "", fmt.Errorf("saving the artifact: %w", err)
	}
	return "Saved artifact " + id.String() + ", " + strconv.FormatInt(size, 10) + " bytes, to " + a.Path + ".", nil
}

// addIssueFile adds the file the call names to the issue it names.
func (r *run) addIssueFile(ctx context.Context, c Call) (string, error) {
	var a struct {
		Issue         int64  `json:"issue"`
		Path          string `json:"path"`
		OpenToReaders *bool  `json:"open_to_readers"`
	}
	if err := decode(c.Arguments, &a); err != nil {
		return "", err
	}
	if a.OpenToReaders == nil {
		return "", errors.New("open_to_readers is missing: say whether everyone who can read the issue may open the file")
	}
	file, size, err := r.checkout.Open(a.Path)
	if err != nil {
		return "", fmt.Errorf("opening the file: %w", err)
	}
	defer func() { _ = file.Close() }() // read only
	name := path.Base(a.Path)
	id, err := r.cobranch.AddIssueFile(ctx, r.work.OrgSlug, a.Issue, IssueFile{Name: name, Body: file, Size: size, OpenToReaders: *a.OpenToReaders})
	if err != nil {
		return "", fmt.Errorf("adding the file: %w", err)
	}
	return fileAdded(name, a.Issue, id, *a.OpenToReaders), nil
}

// fileAdded says where a file went and who may open it.
func fileAdded(name string, issue int64, id uuid.UUID, openToReaders bool) string {
	out := "Added " + name + " to issue #" + strconv.FormatInt(issue, 10) + " as artifact " + id.String()
	if openToReaders {
		return out + ": everyone who can read the issue may open it."
	}
	return out + ": only its owner, whoever assigned the task, and those they share it with may open it."
}
