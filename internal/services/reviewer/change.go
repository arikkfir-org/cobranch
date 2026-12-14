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

// rules joins the rules of those of list that name the task's agent and take its branch, the organization's first. It
// ends a task that none of them takes any more: one changed since the task was queued.
func (rv *review) rules(list []reviewers.RepositoryReviewer) (reviewers.Joined, *harness.Kit) {
	var rules []reviewers.Rules
	for _, r := range list {
		if r.Agent != nil && r.Agent.ID == rv.task.Agent.ID && r.TakesBranch(rv.task.Branch) {
			rules = append(rules, r.Rules)
		}
	}
	if len(rules) == 0 {
		endKit := ending(agents.TaskFailed, "No reviewer of "+rv.task.Agent.DisplayName+"'s takes branch "+rv.task.Branch+" any more.")
		return reviewers.Joined{}, &endKit
	}
	return reviewers.Join(rules), nil
}

// read reads the branch's change, keeping the files the joined reviewers read. It ends a task whose branch is gone or
// moved on, and reviews a change it may not read as neutral, saying why: one that changes nothing, or none of those
// files, and one larger than the reviewers' maxDiffLines.
func (rv *review) read(ctx context.Context, j reviewers.Joined) (*harness.Kit, error) {
	d, err := rv.api.BranchDiff(ctx, rv.org, rv.task.RepoSlug, rv.task.Branch)
	if errors.Is(err, ErrNotFound) {
		endKit := ending(agents.TaskFailed, "Branch "+rv.task.Branch+" is gone.")
		return &endKit, nil
	}
	if err != nil {
		return nil, fmt.Errorf("reading the branch's diff: %w", err)
	}
	if d.Head != rv.task.SHA {
		endKit := ending(agents.TaskFailed, "Branch "+rv.task.Branch+" moved on from "+short(rv.task.SHA)+" to "+short(d.Head)+
			", which a review task of its own reviews.")
		return &endKit, nil
	}
	rv.diff, rv.ignoredFileCount = kept(d, j.Reads)
	lines := rv.diff.Additions + rv.diff.Deletions
	switch {
	case len(d.Files) == 0 && d.FilesLeftOut == 0:
		return rv.neutral(ctx, "This change changes nothing against "+git.DefaultBranch+", so there is nothing to review.")
	case len(rv.diff.Files) == 0 && rv.diff.FilesLeftOut == 0:
		return rv.neutral(ctx, "None of the files this change touches is one my reviewers' paths pick, so I reviewed none of it.")
	case lines > j.MaxDiffLines:
		return rv.neutral(ctx, "This change has "+strconv.Itoa(lines)+" changed lines in the files my reviewers' paths pick, more than the "+
			strconv.Itoa(j.MaxDiffLines)+" they let me review (`maxDiffLines`), so I reviewed none of it.")
	}
	return nil, nil
}

// neutral submits a neutral review that says why, and ends the task with it.
func (rv *review) neutral(ctx context.Context, why string) (*harness.Kit, error) {
	if _, err := rv.api.SubmitReview(ctx, rv.org, rv.task.RepoSlug, rv.task.SHA, code.ReviewInput{State: code.ReviewNeutral, Body: why}); err != nil {
		return nil, fmt.Errorf("submitting a neutral review: %w", err)
	}
	endKit := ending(agents.TaskSucceeded, why)
	return &endKit, nil
}

// kept is d with the files whose paths reads takes alone, a renamed file's by either path, and how many it left out:
// its counts are those of the files it keeps, and of the files d itself left out, which reads wasn't asked of.
func kept(d code.Diff, reads func(path string) bool) (code.Diff, int) {
	out := d
	out.Files, out.Additions, out.Deletions = nil, d.Additions, d.Deletions
	for _, f := range d.Files {
		if reads(f.Path) || (f.OldPath != "" && reads(f.OldPath)) {
			out.Files = append(out.Files, f)
			continue
		}
		out.Additions, out.Deletions = out.Additions-f.Additions, out.Deletions-f.Deletions
	}
	return out, len(d.Files) - len(out.Files)
}
