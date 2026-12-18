package codetest

import (
	"context"
	"fmt"
	"path"
	"regexp"
	"strings"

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

// markdownImage matches a Markdown image, ![alt](src), capturing its source.
var markdownImage = regexp.MustCompile(`!\[[^\]]*\]\(([^)\s]+)\)`)

// LocalImages lists the sources of src's Markdown images, ![alt](src), in order, from the repository's root: beside
// docPath, or from the root for one that starts with a slash. It leaves out one with a scheme (code.ImageFinder).
// Fail, when set, fails it.
func (r *Renderer) LocalImages(src []byte, docPath string) ([]string, error) {
	if r.Fail != nil {
		return nil, r.Fail
	}
	var out []string
	for _, m := range markdownImage.FindAllSubmatch(src, -1) {
		p := string(m[1])
		switch {
		case strings.Contains(p, "://"):
		case strings.HasPrefix(p, "/"):
			out = append(out, strings.TrimPrefix(p, "/"))
		default:
			out = append(out, path.Join(path.Dir(docPath), p))
		}
	}
	return out, nil
}
