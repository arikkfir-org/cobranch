package issues_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code/codetest"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs"
)

// TestPreview checks that a draft previews as a saved description shows, for whoever may save one, and that nothing
// is kept.
func TestPreview(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name        string
		viewer      func(f *fixture) issues.Viewer
		description string
		want        issues.Preview
		err         error
	}{
		{name: "Markdown", viewer: func(f *fixture) issues.Viewer { return f.max }, description: "**Now**",
			want: issues.Preview{Format: issues.FormatMarkdown, HTML: `<div data-doc="acme/@::issues/new">**Now**</div>`}},
		{name: "Markdown that shows a component as code", viewer: func(f *fixture) issues.Viewer { return f.max }, description: "Write `<Aside>`",
			want: issues.Preview{Format: issues.FormatMarkdown, HTML: "<div data-doc=\"acme/@::issues/new\">Write `<Aside>`</div>"}},
		{name: "MDX", viewer: func(f *fixture) issues.Viewer { return f.max }, description: `<Aside type="tip">Now</Aside>`,
			want: issues.Preview{Format: issues.FormatMDX}},
		{name: "empty", viewer: func(f *fixture) issues.Viewer { return f.max }, want: issues.Preview{Format: issues.FormatMarkdown}},
		{name: "too long", viewer: func(f *fixture) issues.Viewer { return f.max }, description: strings.Repeat("x", issues.MaxDescription+1),
			err: &orgs.ValidationError{}},
		{name: "a guest, who saves none", viewer: func(f *fixture) issues.Viewer { return f.gwen }, description: "x", err: auth.ErrForbidden},
		{name: "no member", viewer: func(f *fixture) issues.Viewer { return f.nia }, description: "x", err: orgs.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			got, err := f.service.Preview(ctx, tc.viewer(f), f.acme.ID, f.acme.Slug, tc.description)
			if failed(t, "Preview()", err, tc.err) {
				return
			}
			if got != tc.want {
				t.Errorf("Preview() = %+v, want %+v", got, tc.want)
			}
			if page, err := f.service.List(ctx, f.olivia, f.acme.ID, issues.ListRequest{}); err != nil || len(page.Issues) != 0 {
				t.Errorf("List() = %d issues, %v; want none: a preview keeps nothing", len(page.Issues), err)
			}
		})
	}
}

// TestDescriptionRendererFailure checks that a description the renderer fails on fails what shows it, a saved issue or
// a draft's preview, and that the error names which.
func TestDescriptionRendererFailure(t *testing.T) {
	broken := errors.New("broken")
	for _, tc := range []struct {
		name  string
		saved bool
		want  string
	}{
		{name: "a saved issue", saved: true, want: "rendering the description of ACME-1: rendering Markdown for page issues/ACME-1: broken"},
		{name: "a draft's preview", want: "previewing a description: rendering Markdown for page issues/new: broken"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			service := issues.NewService(f.store, &codetest.Renderer{Fail: broken}, auth.NewAuthorizer(f.orgs))
			var err error
			if tc.saved {
				issue := f.create(t, f.max, issues.Input{Title: "Fix it", Description: "**Now**"})
				_, err = service.Get(context.Background(), f.max, f.acme.ID, issue.Number)
			} else {
				_, err = service.Preview(context.Background(), f.max, f.acme.ID, f.acme.Slug, "**Now**")
			}
			if !errors.Is(err, broken) || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("err = %v, want %v and %q", err, broken, tc.want)
			}
		})
	}
}
