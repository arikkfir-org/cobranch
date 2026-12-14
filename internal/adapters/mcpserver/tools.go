package mcpserver

import "slices"

// Tools are the server's tools. Every operation of the REST API is one's, or is listed by name in this package's
// coverage test as one no outside client calls or one still to come, so the tools and the API never drift apart
// unnoticed.
func Tools() []Tool {
	return slices.Concat(codeTools, jobTools)
}

// codeTools are the tools of the caller, their organizations, and their repositories' code.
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

// jobTools are the tools of a repository's jobs and their runs, and of its environments and their deliveries.
var jobTools = []Tool{
	{Name: "list_jobs", Operation: "listRepositoryJobs",
		Description: "The repository's jobs that have queued a run, by name, each the principal its secrets are granted to. What a job does is declared in /cobranch.yaml, which read_file reads."},
	{Name: "list_runs", Operation: "listRuns",
		Description: "A page of the repository's runs of its jobs, newest first, those of a commit, a job, a branch or states when asked; the first page counts them all. A page with one after it answers nextCursor: pass it as cursor for the next."},
	{Name: "get_run", Operation: "getRun", Description: "One of the repository's runs by its number: its job, commit, trigger, state and why it ended."},
	{Name: "list_run_steps", Operation: "getRunSteps",
		Description: "A run's steps, its pod's containers in the order they run, each with its state, exit code and what the cluster said of it; their names are the containers read_run_log reads."},
	{Name: "read_run_log", Operation: "getRunLog", Defaults: logLines,
		Description: "One of a run's containers' logs: its last 200 lines, or 200 from line fromLine, counted from 1; lineCount asks for another number. main is a script's container; list_run_steps names the others."},
	{Name: "read_run_logs", Operation: "getRunLogs", Defaults: logLines,
		Description: "Every one of a run's containers' logs, the checkout's first: the last 200 lines of each, or 200 of each from line fromLine, counted from 1; lineCount asks for another number."},
	{Name: "run_job", Operation: "runJob",
		Description: "Starts a job that the branch's head declares with a manual trigger, at that head, and answers its run; takes jobs.run."},
	{Name: "start_run", Operation: "startRun",
		Description: "Starts a run that waits for a member because its commit was pushed from outside the organization; takes jobs.run."},
	{Name: "rerun_run", Operation: "rerunRun",
		Description: "Runs an ended run again, as the next attempt of its job at its commit, and answers the new run; takes jobs.run."},
	{Name: "cancel_run", Operation: "cancelRun", Description: "Cancels a run that hasn't ended; takes jobs.run."},
	{Name: "post_event", Operation: "postEvent",
		Description: "Posts an event to the repository, which runs the jobs of main's /cobranch.yaml that follow its name, at the head of the branch it names, main when it names none; takes jobs.run."},
	{Name: "list_environments", Operation: "listEnvironments",
		Description: "The repository's environments, by target and then branch, or a branch's alone, each with its state, health and newest delivery."},
	{Name: "get_environment", Operation: "getEnvironment",
		Description: "One of the repository's environments by its ID: its state, sync and health, why it failed, and its newest delivery."},
	{Name: "list_environment_objects", Operation: "listEnvironmentObjects",
		Description: "The Kubernetes objects an environment holds, in the order its last apply applied them, each with its health as last read."},
	{Name: "list_delivery_targets", Operation: "listDeliveryTargets",
		Description: "The delivery targets main's /cobranch.yaml declares, in its order: the branches each delivers, and to which cluster and namespace."},
	{Name: "list_deliveries", Operation: "listDeliveries",
		Description: "A page of an environment's deliveries, newest first, of the kinds asked for. A page with one after it answers nextCursor: pass it as cursor for the next."},
	{Name: "list_archived_branch_deliveries", Operation: "listArchivedBranchDeliveries",
		Description: "A page of an archived branch's deliveries, newest first, to every environment it had, teardowns included. A page with one after it answers nextCursor: pass it as cursor for the next."},
	{Name: "get_delivery", Operation: "getDelivery", Description: "One of the repository's deliveries by its number: its environment, commit, state and why it ended."},
	{Name: "list_delivery_roots", Operation: "listDeliveryRoots",
		Description: "The roots a delivery runs, each in a pod of its own, in the order it planned them, with each one's state and why it ended; their names are the roots read_delivery_log reads."},
	{Name: "list_delivery_terraform_roots", Operation: "listDeliveryTerraformRoots",
		Description: "What a delivery's pod reported of its Terraform roots, in the order it runs them: each one's state, how many resources it adds, changes and destroys, and which."},
	{Name: "read_delivery_log", Operation: "getDeliveryLog", Defaults: logLines,
		Description: "The log of one container of one of a delivery's roots: its last 200 lines, or 200 from line fromLine, counted from 1; lineCount asks for another number. container is terraform for a Terraform root's command, render for a Kubernetes root's render."},
	{Name: "read_delivery_logs", Operation: "getDeliveryLogs", Defaults: logLines,
		Description: "Every log of a delivery's roots, by root in the order it planned them, each root's preparation first: the last 200 lines of each, or 200 of each from line fromLine, counted from 1; lineCount asks for another number."},
	{Name: "redeliver_environment", Operation: "redeliver",
		Description: "Queues a delivery of the head of an environment's branch, superseding its deliveries that haven't started applying, and answers it; takes delivery.run."},
	{Name: "pause_environment", Operation: "pauseEnvironment",
		Description: "Pauses an environment, which then takes no delivery until resumed, cancelling those that haven't started applying; takes delivery.run."},
	{Name: "resume_environment", Operation: "resumeEnvironment",
		Description: "Resumes a paused environment and queues a delivery of its branch's head; takes delivery.run."},
	{Name: "start_delivery", Operation: "startDelivery",
		Description: "Starts a delivery that waits for a member because its commit was pushed from outside the organization; takes delivery.run."},
}

// logLines are the lines a log tool reads when a call names none: a log's last 200, where a run's or a delivery's
// failure usually shows, and few enough for a model to read. From a fromLine they are 200 too, so a long log reads on
// in pages rather than all at once.
var logLines = map[string]Default{"lineCount": {Value: 200,
	Description: "How many lines to read of the log, or of each log, at most: from fromLine, or else its last ones. 200 when left out, with or without fromLine: ask for more, or read on from a later fromLine."}}
