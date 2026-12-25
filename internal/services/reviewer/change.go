package reviewer

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/harness"
	"cobranch.dev/internal/services/reviewers"
)

// reviewPermissions are what a review takes of its agent on the repository.
var reviewPermissions = []string{"repo.read", "reviews.submit"}

// permitted checks that the task's agent may review in its repository, before anything else is read. It ends a task
// whose agent may not read the repository, or may not submit reviews there, saying what a review takes.
func (rv *review) permitted(ctx context.Context) (*harness.Kit, error) {
	held, err := rv.api.Permissions(ctx, rv.org, rv.task.RepoSlug)
	if err != nil && !errors.Is(err, ErrNotFound) {
		return nil, fmt.Errorf("reading the agent's permissions on the repository: %w", err)
	}
	var missing []string
	for _, p := range reviewPermissions {
		if !slices.Contains(held, p) {
			missing = append(missing, p)
		}
	}
	if len(missing) == 0 {
		return nil, nil
	}
	endKit := forbidden(rv.task, strings.Join(missing, " and "))
	return &endKit, nil
}

// forbidden is the kit that fails task, whose agent lacks missing on its repository, saying what a review takes.
func forbidden(task agents.Task, missing string) harness.Kit {
	return ending(agents.TaskFailed, task.Agent.DisplayName+" lacks "+missing+" on repository "+task.RepoSlug+
		": a review takes repo.read and reviews.submit there, which an organization agent holds through a grant such as Automation, "+
		"and a repository's agent through its permissions.")
}

// reviewers reads every reviewer of the repository's pushes. It ends a task whose agent may not read the repository,
// saying what a review takes.
func (rv *review) reviewers(ctx context.Context) ([]reviewers.RepositoryReviewer, *harness.Kit, error) {
	list, err := rv.api.RepositoryReviewers(ctx, rv.org, rv.task.RepoSlug)
	if errors.Is(err, ErrForbidden) || errors.Is(err, ErrNotFound) {
		endKit := forbidden(rv.task, "repo.read")
		return nil, &endKit, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("reading the repository's reviewers: %w", err)
	}
	return list, nil, nil
}

// change reads the branch's change. It ends a task whose branch is gone or moved on.
func (rv *review) change(ctx context.Context) (code.Diff, *harness.Kit, error) {
	d, err := rv.api.BranchDiff(ctx, rv.org, rv.task.RepoSlug, rv.task.Branch)
	if errors.Is(err, ErrNotFound) {
		endKit := ending(agents.TaskFailed, "Branch "+rv.task.Branch+" is gone.")
		return code.Diff{}, &endKit, nil
	}
	if err != nil {
		return code.Diff{}, nil, fmt.Errorf("reading the branch's diff: %w", err)
	}
	if d.Head != rv.task.SHA {
		endKit := ending(agents.TaskFailed, "Branch "+rv.task.Branch+" moved on from "+short(rv.task.SHA)+" to "+short(d.Head)+
			", which a review task of its own reviews.")
		return code.Diff{}, &endKit, nil
	}
	return d, nil, nil
}

// changedPaths lists the paths change d touches, a renamed file's by both, which the push worker picks reviewers by too:
// nil when d leaves files out, so that they aren't all known.
func changedPaths(d code.Diff) []string {
	if d.FilesLeftOut > 0 {
		return nil
	}
	paths := []string{}
	for _, f := range d.Files {
		paths = append(paths, f.Path)
		if f.OldPath != "" {
			paths = append(paths, f.OldPath)
		}
	}
	return paths
}

// rules joins the rules of those of list that name the task's agent and take its branch and its change, which touches
// paths, the organization's first. It ends a task that none of them takes any more: one changed since the task was
// queued, or one queued while the change's paths weren't known. A change of nothing is left to read, which says so.
func (rv *review) rules(list []reviewers.RepositoryReviewer, paths []string) (reviewers.Joined, *harness.Kit) {
	var rules []reviewers.Rules
	takesBranch := false
	for _, r := range list {
		if r.Agent == nil || r.Agent.ID != rv.task.Agent.ID || !r.TakesBranch(rv.task.Branch) {
			continue
		}
		takesBranch = true
		if len(paths) == 0 || r.TakesChange(paths) {
			rules = append(rules, r.Rules)
		}
	}
	switch {
	case !takesBranch:
		endKit := ending(agents.TaskFailed, "No reviewer of "+rv.task.Agent.DisplayName+"'s takes branch "+rv.task.Branch+" any more.")
		return reviewers.Joined{}, &endKit
	case len(rules) == 0:
		endKit := ending(agents.TaskFailed, "No reviewer of "+rv.task.Agent.DisplayName+"'s that takes branch "+rv.task.Branch+
			" reads a file this change touches any more.")
		return reviewers.Joined{}, &endKit
	}
	return reviewers.Join(rules), nil
}

// read keeps the files of change d that the joined reviewers read, but for generated ones. It reviews a change it may
// not read as neutral, saying why: one that changes nothing, one that changes only generated files, and one larger
// than the reviewers' maxDiffLines.
func (rv *review) read(ctx context.Context, d code.Diff, j reviewers.Joined) (*harness.Kit, error) {
	rv.diff, rv.ignoredFileCount, rv.generatedFileCount = kept(d, j.Reads)
	lines := rv.diff.Additions + rv.diff.Deletions
	switch {
	case len(d.Files) == 0 && d.FilesLeftOut == 0:
		return rv.neutral(ctx, "This change changes nothing against "+git.DefaultBranch+", so there is nothing to review.")
	case len(rv.diff.Files) == 0 && rv.diff.FilesLeftOut == 0:
		return rv.neutral(ctx, "Every file of this change that my reviewers' paths pick is one that Cobranch recognizes as generated, which I don't review.")
	case lines > j.MaxDiffLines:
		return rv.neutral(ctx, "This change has "+strconv.Itoa(lines)+" changed lines in the files my reviewers' paths pick"+rv.generatedNote()+
			", more than the "+strconv.Itoa(j.MaxDiffLines)+" they let me review (`maxDiffLines`), so I reviewed none of it.")
	}
	return nil, nil
}

// generatedNote says how many generated files the review leaves out, after a count of lines; "" for none.
func (rv *review) generatedNote() string {
	if rv.generatedFileCount == 0 {
		return ""
	}
	return ", not counting " + fileCount(rv.generatedFileCount, "generated file")
}

// fileCount is n of what, a kind of file, as a count says it: "1 generated file", "2 generated files".
func fileCount(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	return strconv.Itoa(n) + " " + what + "s"
}

// neutral submits a neutral review that says why, and ends the task with it.
func (rv *review) neutral(ctx context.Context, why string) (*harness.Kit, error) {
	if _, err := rv.api.SubmitReview(ctx, rv.org, rv.task.RepoSlug, rv.task.SHA, code.ReviewInput{State: code.ReviewNeutral, Body: why}); err != nil {
		return nil, fmt.Errorf("submitting a neutral review: %w", err)
	}
	endKit := ending(agents.TaskSucceeded, why)
	return &endKit, nil
}

// kept is d with the files whose paths reads takes alone, a renamed file's by either path, but for those Cobranch
// recognizes as generated, and how many of each it left out: its counts are those of the files it keeps, and of the
// files d itself left out, which reads wasn't asked of.
func kept(d code.Diff, reads func(path string) bool) (code.Diff, int, int) {
	out := d
	out.Files, out.Additions, out.Deletions = nil, d.Additions, d.Deletions
	ignoredFileCount, generatedFileCount := 0, 0
	for _, f := range d.Files {
		switch {
		case !reads(f.Path) && (f.OldPath == "" || !reads(f.OldPath)):
			ignoredFileCount++
		case f.Generated:
			generatedFileCount++
		default:
			out.Files = append(out.Files, f)
			continue
		}
		out.Additions, out.Deletions = out.Additions-f.Additions, out.Deletions-f.Deletions
	}
	return out, ignoredFileCount, generatedFileCount
}
