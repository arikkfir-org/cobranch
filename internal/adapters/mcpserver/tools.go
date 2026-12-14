package mcpserver

import "slices"

// Tools are the server's tools. Every operation of the REST API is one's, or is listed by name in this package's
// coverage test as one no outside client calls or one still to come, so the tools and the API never drift apart
// unnoticed.
func Tools() []Tool {
	return slices.Concat(codeTools, webhookTools)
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

// webhookTools manage the webhooks Cobranch posts an organization's or a repository's events to, such as a Claude
// routine's API trigger, and read how each post went.
var webhookTools = []Tool{
	{Name: "list_webhooks", Operation: "listWebhooks",
		Description: "An organization's own webhooks, which get its repositories' events too; never their headers' values or signing secrets. Takes webhooks.manage."},
	{Name: "list_repository_webhooks", Operation: "listRepositoryWebhooks",
		Description: "A repository's own webhooks; never their headers' values or signing secrets. Takes webhooks.manage on the repository."},
	{Name: "create_webhook", Operation: "createWebhook",
		Description: "Adds a webhook to an organization: Cobranch posts each event of the kinds it names, its repositories' included, to its URL, signed, and tries a refused post again for a day. Answers its signing secret, this once. With bodyFormat text the post is {\"text\": <the event's JSON>}, as a Claude routine's API trigger reads it; put the trigger's token in headers as Authorization, and its anthropic-version too. Takes webhooks.manage."},
	{Name: "create_repository_webhook", Operation: "createRepositoryWebhook",
		Description: "Adds a webhook to a repository, which gets that repository's events alone; otherwise as create_webhook. Takes webhooks.manage on the repository."},
	{Name: "get_webhook", Operation: "getWebhook", Description: "One of an organization's webhooks, its repositories' included, by ID."},
	{Name: "replace_webhook", Operation: "replaceWebhook",
		Description: "Replaces a webhook's URL, events, body format and headers; a header named without a value keeps the value it has, and one left out is dropped. Takes webhooks.manage on it."},
	{Name: "delete_webhook", Operation: "deleteWebhook", Description: "Deletes a webhook and its deliveries. Takes webhooks.manage on it."},
	{Name: "replace_webhook_signing_secret", Operation: "replaceWebhookSigningSecret",
		Description: "Gives a webhook a new signing secret and answers it, this once; the old one stops signing at once. Takes webhooks.manage on it."},
	{Name: "list_webhook_deliveries", Operation: "listWebhookDeliveries",
		Description: "A page of a webhook's deliveries, newest first, kept 30 days: each event as its receiver got it, and how posting it went. A page with one after it answers nextCursor: pass it as cursor for the next."},
}
