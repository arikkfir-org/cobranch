package markdown_test

import (
	"errors"
	"slices"
	"strings"
	"testing"

	"cobranch.dev/internal/adapters/markdown"
	"cobranch.dev/internal/services/code"
)

func TestIssueCitations(t *testing.T) {
	t.Parallel()
	link := func(key string) string {
		return `<a href="https://console.example.com/acme/issues/` + key + `">` + key + `</a>`
	}
	acme := func(numbers ...int32) []code.CitedIssue {
		var out []code.CitedIssue
		for _, n := range numbers {
			out = append(out, code.CitedIssue{Key: "ACME", Number: n})
		}
		return out
	}
	tests := []struct {
		name, src, want string
		// outside is a text of the organization alone, such as an issue's.
		outside   bool
		wantAsked []code.CitedIssue
	}{
		{name: "an issue", src: "See ACME-42", want: "<p>See " + link("ACME-42") + "</p>", wantAsked: acme(42)},
		{name: "in an issue's text", src: "Blocks ACME-42", outside: true, want: "<p>Blocks " + link("ACME-42") + "</p>", wantAsked: acme(42)},
		{name: "twice, ending a sentence, in brackets and in a table", src: "ACME-42. (ACME-7, ACME-42)\n\n| a |\n|---|\n| ACME-7 |",
			want: "<p>" + link("ACME-42") + ". (" + link("ACME-7") + ", " + link("ACME-42") + ")</p>\n<table>\n<thead>\n<tr>\n<th>a</th>\n</tr>\n</thead>\n<tbody>\n<tr>\n<td>" + link("ACME-7"), wantAsked: acme(42, 7)},
		{name: "beside a branch and a mention", src: "ACME-42, #412 by @dana", want: "<p>" + link("ACME-42") + `, <a href="https://console.example.com/acme/website/412" title="fix-login">#412</a> by ` + danaLink, wantAsked: acme(42)},
		{name: "a number no issue has", src: "ACME-99", want: "<p>ACME-99</p>", wantAsked: acme(99)},
		{name: "another key", src: "UTF-8 GLOBEX-42", want: "<p>UTF-8 GLOBEX-42</p>", wantAsked: []code.CitedIssue{{Key: "UTF", Number: 8}, {Key: "GLOBEX", Number: 42}}},
		{name: "in a longer word", src: "ACME-42-login acme-42 X-ACME-42 v1/ACME-42 #ACME-42 ACME-042 ACME-42px ACMEACMEACME-42", want: "<p>ACME-42-login acme-42 X-ACME-42 v1/ACME-42 #ACME-42 ACME-042 ACME-42px ACMEACMEACME-42</p>"},
		{name: "a number past any issue's", src: "ACME-4200000000000", want: "<p>ACME-4200000000000</p>"},
		{name: "in code and in a link", src: "`ACME-42` [ACME-42](https://example.org)", want: `<p><code>ACME-42</code> <a href="https://example.org" rel="nofollow">ACME-42</a></p>`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := &citable{branches: map[int32]string{412: "fix-login"}, issues: acme(42, 7)}
			r := markdown.New(mustURL(t, "https://console.example.com/"), nil).WithReferences(c)
			doc := code.Document{Org: "acme", Repo: "website", Ref: "main", Commit: "c1", MentionOrgID: mentionOrg}
			if tt.outside {
				doc = code.Document{Org: "acme", Path: "issues/ACME-1", MentionOrgID: mentionOrg}
			}
			got, err := r.Render(t.Context(), []byte(tt.src), doc)
			if err != nil || !strings.Contains(got, tt.want) {
				t.Errorf("Render() = %s, %v\nwant it to hold %s", got, err, tt.want)
			}
			if asked := slices.Concat(c.askedIssues...); len(c.askedIssues) > 1 || !slices.Equal(asked, tt.wantAsked) {
				t.Errorf("asked %v, want %v at once", c.askedIssues, tt.wantAsked)
			}
		})
	}
}

// TestIssueCitationsNowhere checks that a repository's file cites no issue and asks nothing, and that a failed lookup
// fails the render.
func TestIssueCitationsNowhere(t *testing.T) {
	t.Parallel()
	c := &citable{issues: []code.CitedIssue{{Key: "ACME", Number: 42}}, failed: errors.New("down")}
	r := markdown.New(nil, nil).WithReferences(c)
	doc := code.Document{Org: "acme", Repo: "website", Ref: "main", Commit: "c1", Path: "README.md"}
	if got, err := r.Render(t.Context(), []byte("See ACME-42"), doc); err != nil || strings.TrimSpace(got) != "<p>See ACME-42</p>" || len(c.askedIssues) != 0 {
		t.Errorf("Render(a file) = %s, %v, asked %v; want the text as written", got, err, c.askedIssues)
	}
	doc.MentionOrgID = mentionOrg
	if got, err := r.Render(t.Context(), []byte("See ACME-42"), doc); !errors.Is(err, c.failed) {
		t.Errorf("Render() = %s, %v; want the lookup's error", got, err)
	}
}
