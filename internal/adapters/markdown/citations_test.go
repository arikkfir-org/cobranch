package markdown_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/markdown"
	"cobranch.dev/internal/services/code"
)

// citable is a fake code.References: Dana, the names of repository website's branches by their numbers, and the
// organization's issues, with every call for branches and for issues it answered.
type citable struct {
	branches    map[int32]string
	issues      []code.CitedIssue
	asked       [][]int32
	askedIssues [][]code.CitedIssue
	failed      error
}

func (c *citable) CitedIssues(_ context.Context, orgID uuid.UUID, cited []code.CitedIssue) ([]code.CitedIssue, error) {
	c.askedIssues = append(c.askedIssues, cited)
	if c.failed != nil {
		return nil, c.failed
	}
	return slices.DeleteFunc(slices.Clone(cited), func(i code.CitedIssue) bool { return orgID != mentionOrg || !slices.Contains(c.issues, i) }), nil
}

func (c *citable) Mentionable(context.Context, uuid.UUID, []string) ([]code.Mention, error) {
	return []code.Mention{dana}, nil
}

func (c *citable) CitedBranches(_ context.Context, orgID uuid.UUID, repo string, numbers []int32) ([]code.CitedBranch, error) {
	c.asked = append(c.asked, numbers)
	if c.failed != nil {
		return nil, c.failed
	}
	var out []code.CitedBranch
	for _, n := range numbers {
		if name, ok := c.branches[n]; ok && orgID == mentionOrg && repo == "website" {
			out = append(out, code.CitedBranch{Number: n, Name: name})
		}
	}
	return out, nil
}

func TestCitations(t *testing.T) {
	t.Parallel()
	link := func(repo, number, title, text string) string {
		return `<a href="https://console.example.com/acme/` + repo + `/` + number + `"` + title + `>` + text + `</a>`
	}
	fix, push := link("website", "412", ` title="fix-login"`, "#412"), link("website", "7", ` title="feature/push &amp; pull"`, "#7")
	tests := []struct {
		name string
		src  string
		// outside is a text of the organization alone, such as an issue's.
		outside   bool
		want      string
		wantAsked []int32
	}{
		{name: "a branch", src: "See #412", want: "See " + fix, wantAsked: []int32{412}},
		{name: "ending a sentence, in brackets and in a list", src: "- It follows #412.\n- (#7, #412)", want: "<li>It follows " + fix + ".</li>\n<li>(" + push + ", " + fix + ")</li>",
			wantAsked: []int32{412, 7}},
		{name: "beside a mention", src: "#412 is @dana's, #7 too", want: "<p>" + fix + " is " + danaLink + "&#39;s, " + push + " too</p>", wantAsked: []int32{412, 7}},
		{name: "a number no branch has", src: "Colour #336699", want: "<p>Colour #336699</p>", wantAsked: []int32{336699}},
		{name: "a number in a longer word", src: "#1f2937 C#412 page/#412 #412-a #412px ##412 #0412 &amp;x#412", want: "<p>#1f2937 C#412 page/#412 #412-a #412px ##412 #0412 &amp;x#412</p>"},
		{name: "a number past any branch's", src: "#4120000000000", want: "<p>#4120000000000</p>"},
		{name: "in code and in a link", src: "`#412` [#412](https://example.org)", want: `<p><code>#412</code> <a href="https://example.org" rel="nofollow">#412</a></p>`},
		{name: "another repository's branch, which nobody looks up", src: "See acme/hand_book.js#9.", want: "See " + link("hand_book.js", "9", "", "acme/hand_book.js#9") + "."},
		{name: "what no repository may be named", src: "acme/website.git#412 acme/settings#412", want: "<p>acme/website.git#412 acme/settings#412</p>"},
		{name: "another organization's", src: "globex/website#412", want: "<p>globex/website#412</p>"},
		{name: "a repository without its organization, and a longer path", src: "website#412 x/acme/website#412", want: "<p>website#412 x/acme/website#412</p>"},
		{name: "outside a repository, a number alone", src: "#412", outside: true, want: "<p>#412</p>"},
		{name: "outside a repository, with it", src: "acme/website#412", outside: true, want: link("website", "412", "", "acme/website#412")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			c := &citable{branches: map[int32]string{412: "fix-login", 7: "feature/push & pull"}}
			r := markdown.New(mustURL(t, "https://console.example.com/"), nil).WithReferences(c)
			doc := code.Document{Org: "acme", Repo: "website", Ref: "main", Commit: "c1", MentionOrgID: mentionOrg}
			if tt.outside {
				doc = code.Document{Org: "acme", Path: "issues/ACME-1", MentionOrgID: mentionOrg}
			}
			got, err := r.Render(t.Context(), []byte(tt.src), doc)
			if err != nil || !strings.Contains(got, tt.want) {
				t.Errorf("Render() = %s, %v\nwant it to hold %s", got, err, tt.want)
			}
			var wantCalls [][]int32
			if tt.wantAsked != nil {
				wantCalls = [][]int32{tt.wantAsked}
			}
			if !slices.EqualFunc(c.asked, wantCalls, slices.Equal) {
				t.Errorf("asked %v, want %v", c.asked, wantCalls)
			}
		})
	}
}

// TestCitationsNowhere checks that a repository's file cites no branch and asks nothing, and that a failed lookup
// fails the render.
func TestCitationsNowhere(t *testing.T) {
	t.Parallel()
	c := &citable{branches: map[int32]string{412: "fix-login"}, failed: errors.New("down")}
	r := markdown.New(nil, nil).WithReferences(c)
	doc := code.Document{Org: "acme", Repo: "website", Ref: "main", Commit: "c1", Path: "README.md"}
	if got, err := r.Render(t.Context(), []byte("See #412"), doc); err != nil || strings.TrimSpace(got) != "<p>See #412</p>" || len(c.asked) != 0 {
		t.Errorf("Render(a file) = %s, %v, asked %v; want the text as written", got, err, c.asked)
	}
	doc.MentionOrgID = mentionOrg
	if got, err := r.Render(t.Context(), []byte("See #412"), doc); !errors.Is(err, c.failed) {
		t.Errorf("Render() = %s, %v; want the lookup's error", got, err)
	}
}
