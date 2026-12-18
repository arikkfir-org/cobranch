package codetest

import (
	"context"
	"fmt"

	"cobranch.dev/internal/services/code"
)

// Renderer is a code.DiffRenderer that wraps a document's Markdown in a div that names where it is, so a test tells what
// rendered and at which ref, commit and path. Fail, when set, fails every render.
type Renderer struct {
	Fail error
}

// Render wraps src in a div whose data-doc is doc's org/repo@ref:commit:path.
func (r *Renderer) Render(_ context.Context, src []byte, doc code.Document) (string, error) {
	if r.Fail != nil {
		return "", r.Fail
	}
	return fmt.Sprintf(`<div data-doc="%s/%s@%s:%s:%s">%s</div>`, doc.Org, doc.Repo, doc.Ref, doc.Commit, doc.Path, src), nil
}

// RenderDiff wraps the two sources in a div whose data-old and data-new are the documents' places, as Render names
// them; the change shows when the sources differ.
func (r *Renderer) RenderDiff(_ context.Context, oldSrc, newSrc []byte, oldDoc, newDoc code.Document) (code.RenderedDiff, error) {
	if r.Fail != nil {
		return code.RenderedDiff{}, r.Fail
	}
	place := func(doc code.Document) string {
		return fmt.Sprintf("%s/%s@%s:%s:%s", doc.Org, doc.Repo, doc.Ref, doc.Commit, doc.Path)
	}
	return code.RenderedDiff{HTML: fmt.Sprintf(`<div data-old="%s" data-new="%s">%s|%s</div>`, place(oldDoc), place(newDoc), oldSrc, newSrc),
		Changed: string(oldSrc) != string(newSrc)}, nil
}
