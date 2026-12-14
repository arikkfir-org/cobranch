package mcpserver

import "slices"

// Tools are the server's tools. Every operation of the REST API is one's, or is listed by name in this package's
// coverage test as one no outside client calls or one still to come, so the tools and the API never drift apart
// unnoticed.
func Tools() []Tool {
	return slices.Concat(codeTools, branchTools, issueTools)
}

// codeTools find organizations and repositories and read their code and history.
var codeTools = []Tool{
	{Name: "whoami", Operation: "getMe", Description: "Who the credential you connected with acts as, with the permissions they hold at the installation."},
	{Name: "list_organizations", Operation: "listMyOrganizations",
		Description: "The organizations the caller belongs to, each with the permissions the caller holds there. Their slugs are the org argument of the other tools."},
	{Name: "list_repositories", Operation: "listRepositories", Description: "An organization's repositories the caller reads, by slug, each with its summary."},
	{Name: "get_repository", Operation: "getRepository",
		Description: "A repository by its slug, with what the caller may do there. Every repository's default branch is main."},
	{Name: "create_repository", Operation: "createRepository",
		Description: "Creates an empty repository in an organization, with the caller its Maintainer; takes repos.create. Push its first commit with Git."},
	{Name: "list_files", Operation: "getTree",
		Description: "The directory at a path of a commit, its directories first and then its files, with its README; the root when path is left out. ref is a branch, a tag or a commit's full name; main when left out."},
	{Name: "find_files", Operation: "getPaths",
		Description: "The path of every file in a commit, up to 50,000, to find a file by its name. ref is a branch, a tag or a commit's full name; main when left out."},
	{Name: "read_file", Operation: "getBlob",
		Description: "The file at a path of a commit: its text up to 1 MiB, or that it is binary. ref is a branch, a tag or a commit's full name; main when left out."},
	{Name: "blame_file", Operation: "getBlame", Description: "Which commit last changed each line of a text file at a path of a commit, as git blame tells it."},
	{Name: "list_commits", Operation: "listCommits",
		Description: "A page of a branch's history, nearest first; of a path's history or of the commits whose messages hold a text when asked. A page with one after it answers nextCursor: pass it as cursor for the next."},
	{Name: "get_commit", Operation: "getCommit", Description: "One of a repository's commits by its full name, with the push that first brought it."},
	{Name: "get_commit_diff", Operation: "getCommitDiff", Description: "A commit's change against its first parent, file by file."},
	{Name: "list_tags", Operation: "listTags", Description: "A repository's tags, by name, each with the object it names."},
}

// branchTools follow a branch from push to merge, Cobranch's pull request, with the annotations on its commits, its
// checks: they read, describe, merge, delete and restore branches, and set and delete annotations.
var branchTools = []Tool{
	{Name: "list_branches", Operation: "listBranches",
		Description: "A repository's live branches, main first and then the latest pushed, each with its head, its status as a request to merge into main (Processing, Blocked, Empty, Merged or Ready) and what a merge still needs."},
	{Name: "get_branch", Operation: "getBranch",
		Description: "One live branch, Cobranch's pull request: its head, status, checks, what a merge still needs, description and issue. Pass its etag as ifNoneMatch with waitSeconds to wait for its status to change."},
	{Name: "get_branch_diff", Operation: "getBranchDiff",
		Description: "A branch's change as a request to merge into main, file by file, from its merge base with main to its head: what a reviewer reads on its Files changed tab."},
	{Name: "count_branch_changes", Operation: "getBranchDiffCounts",
		Description: "How many files and lines a branch's change adds and removes, counted in full, without its files: to size a diff before reading it."},
	{Name: "get_markdown_diff", Operation: "getMarkdownDiff",
		Description: "The change of a Markdown file between two commits, rendered as one HTML document with what was added, removed and changed marked on it."},
	{Name: "set_branch_description", Operation: "describeBranch",
		Description: "Replaces what a branch says of itself, its Markdown description, as a pull request's description: what it changes, why, and what merging it does. ifMatch is the description's version from get_branch, or * for whichever is there."},
	{Name: "merge_branch", Operation: "mergeBranch",
		Description: "Merges a branch into main, by a merge commit or a fast-forward, once its status is Ready; takes repo.merge. Pass the head you reviewed as head, so a branch that moved since is refused."},
	{Name: "delete_branch", Operation: "archiveBranch",
		Description: "Deletes a live branch's ref, as git push --delete does, which archives it: its record, conversation and reviews stay, and restore_branch brings it back. ifMatch is the head you saw, or the etag get_branch answered."},
	{Name: "list_archived_branches", Operation: "listArchivedBranches",
		Description: "A page of a repository's archived branches, those whose ref was deleted, the latest first, each by the ID that names it for good; filter by name, person, issue or whether it merged."},
	{Name: "get_archived_branch", Operation: "getArchivedBranch",
		Description: "One archived branch by its ID: the commit it was at, who archived it, when and why, and its last merge."},
	{Name: "get_archived_branch_diff", Operation: "getArchivedBranchDiff",
		Description: "An archived branch's change as it was when archived, file by file, against main's tip then."},
	{Name: "count_archived_branch_changes", Operation: "getArchivedBranchDiffCounts",
		Description: "How many files and lines an archived branch's change adds and removes, counted in full, without its files."},
	{Name: "restore_branch", Operation: "restoreBranch",
		Description: "Brings an archived branch back to life at the head it was archived at, under its old name or a new one, with its conversation, reviews and links."},
	{Name: "delete_archived_branch", Operation: "deleteArchivedBranch",
		Description: "Deletes an archived branch for good, with its conversation and issue link; nothing brings it back. Takes repo.manage."},
	// Annotations: a commit's checks and statuses, which runs and other principals set.
	{Name: "list_annotations", Operation: "listAnnotations",
		Description: "The annotations principals set on a commit, by name, such as a job's ci/build: each with its status, summary and link. A branch's checks are its head's."},
	{Name: "set_annotation", Operation: "setAnnotation",
		Description: "Sets your own annotation on a commit, such as a check's verdict, or changes it. Pass ifNoneMatch * to set a new one, or ifMatch with its etag or version to change yours."},
	{Name: "delete_annotation", Operation: "deleteAnnotation",
		Description: "Deletes an annotation from a commit, which frees its name there: your own with annotations.write, another principal's with annotations.delete_any. ifMatch is its etag or version."},
}

// issueTools file and track an organization's issues, link branches to them, and manage its labels.
var issueTools = []Tool{
	{Name: "list_issues", Operation: "listIssues",
		Description: "A page of an organization's issues, newest first: the open ones unless state names others, narrowed by assignee, repository, labels or text, with how many match open and closed. A page with one after it answers nextCursor: pass it as cursor for the next."},
	{Name: "get_issue", Operation: "getIssue",
		Description: "One of an organization's issues by its number, such as 42 for ACME-42, with its description, state, priority, assignee, repository, labels and version."},
	{Name: "create_issue", Operation: "createIssue",
		Description: "Files an issue in an organization, numbered after its last, with the caller its creator. A branch named after it, such as acme-42-login, works on it once pushed."},
	{Name: "update_issue", Operation: "updateIssue",
		Description: "Changes the fields given of an issue: its title, description, state (done or canceled closes it), priority, assignee, labels, which replace those it carries, or repository, which moves it; null unassigns it or makes it about no repository. ifMatch is the etag of the issue as last read, or its version."},
	{Name: "delete_issue", Operation: "deleteIssue",
		Description: "Deletes an issue with its activity, for one filed by mistake: work that won't be done is closed as canceled with update_issue instead. ifMatch is the etag of the issue as last read, or its version."},
	{Name: "list_issue_branches", Operation: "listIssueBranches",
		Description: "The branches linked to an issue, by their names or by hand, each with its head and its status as a request to merge."},
	{Name: "list_issue_activity", Operation: "listIssueActivity",
		Description: "What happened to an issue, oldest first: its creation, its changes, the branches linked to it and unlinked, and the tasks started on it."},
	{Name: "link_branch_issue", Operation: "linkBranch",
		Description: "Links a branch to one of the organization's issues by hand, in place of any issue it works on; an issue in Backlog or Todo moves to In progress. A branch named after an issue, such as acme-42-login, needs no link."},
	{Name: "unlink_branch_issue", Operation: "unlinkBranch",
		Description: "Unlinks a branch from the issue it works on, so its name never links it again."},
	{Name: "list_labels", Operation: "listLabels",
		Description: "An organization's labels by name, each with its ID, which issues take as labelIDs and list_issues as label, and how many issues carry it."},
	{Name: "get_label", Operation: "getLabel", Description: "One of an organization's labels by its ID."},
	{Name: "create_label", Operation: "createLabel", Description: "Creates a label in an organization, named unlike its others whatever their case."},
	{Name: "update_label", Operation: "updateLabel",
		Description: "Changes the fields given of a label, which its issues then show. ifMatch is the etag of the label as last read, or its version."},
	{Name: "delete_label", Operation: "deleteLabel",
		Description: "Deletes a label, which takes it off every issue. ifMatch is the etag of the label as last read, or its version."},
}
