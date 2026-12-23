package server

// PreviewHeader asks for a request to preview a scope as a visitor: an organization's slug, "{org}", or its slug and
// one of its repositories', "{org}/{repo}", which the request reads as public, as a visitor will once it is
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/publication-check.mdx, "Preview as a
// visitor"). The REST and GraphQL APIs read it, and their answers vary by it.
const PreviewHeader = "Cobranch-Preview"
