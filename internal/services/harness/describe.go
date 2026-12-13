package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// describeBranchSpec describes describe_branch, the tool that writes the description of the task's branch, to the model.
var describeBranchSpec = Spec{
	Name: "describe_branch",
	Description: "Writes the description of the branch this task works on, which its page shows above everything else, " +
		"as a pull request's description does: what the branch changes and why, for whoever reviews it. It replaces " +
		"the whole description, so read the branch first (branches, action read) and keep what people wrote that " +
		"still holds. Markdown, at most 65536 characters; empty clears it.",
	Parameters: json.RawMessage(`{"type":"object","properties":{` +
		`"description":{"type":"string","description":"the branch's whole description, in Markdown"}},` +
		`"required":["description"]}`),
}

// describeTools are the tools of a task that works on a branch: describe_branch. None for a task on no branch, or of a
// quiet kind, such as a review, whose branch is someone else's to describe.
func (r *run) describeTools() []Tool {
	if t := r.work.Task; t.RepoSlug == "" || t.Branch == "" || r.work.BranchArchived || r.kit.Quiet {
		return nil
	}
	return []Tool{chatTool{spec: describeBranchSpec, run: r.describeBranch}}
}

// describeBranch replaces the description of the task's branch with the call's.
func (r *run) describeBranch(ctx context.Context, c Call) (string, error) {
	var a struct {
		Description *string `json:"description"`
	}
	if err := decode(c.Arguments, &a); err != nil {
		return "", err
	}
	if a.Description == nil {
		return "", errors.New("description is missing: give the branch's whole description, or an empty one to clear it")
	}
	t := r.work.Task
	if err := r.cobranch.DescribeBranch(ctx, r.work.OrgSlug, t.RepoSlug, t.Branch, *a.Description); err != nil {
		return "", fmt.Errorf("describing branch %s: %w", t.Branch, err)
	}
	if strings.TrimSpace(*a.Description) == "" {
		return "Branch " + t.Branch + " has no description now.", nil
	}
	return "Branch " + t.Branch + "'s description is now yours: its page shows it.", nil
}
