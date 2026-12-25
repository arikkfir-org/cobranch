package graphql

import (
	"errors"
	"maps"
	"strings"
	"testing"

	"cobranch.dev/internal/services/code"
)

func TestDiffQueries(t *testing.T) {
	repo := func(fields string) func(*orgFixture) string {
		return fixed(`{ organization(slug: "acme") { repository(slug: "website") { ` + fields + ` } } }`)
	}
	runOrgCases(t, []orgCase{
		{name: "a branch's, from its merge base with its base's tip", viewer: olivia,
			document: repo(`branchDiff(name: "feature") { base baseTip head additions deletions filesLeftOut files { status path oldMode mode } }`),
			want: []string{`"base":"` + shaOf("c") + `","baseTip":"` + shaOf("c") + `","head":"` + shaOf("d") + `","additions":2,"deletions":6,"filesLeftOut":0`,
				`{"status":"MODIFIED","path":"README.md","oldMode":"100644","mode":"100644"},{"status":"DELETED","path":"docs/deep/notes.txt","oldMode":"100644","mode":null}`,
				`{"status":"ADDED","path":"feature.txt","oldMode":null,"mode":"100644"}`}},
		{name: "its generated files marked", viewer: olivia, document: repo(`branchDiff(name: "feature") { files { path generated } }`),
			want: []string{`{"path":"README.md","generated":false}`, `{"path":"vendor/lib.module","generated":true}`}},
		{name: "its hunks and lines", viewer: olivia,
			document: repo(`branchDiff(name: "feature") { files { path hunks { oldStart oldLines newStart newLines section lines { kind oldLine newLine text noNewline } } } }`),
			want: []string{`{"path":"README.md","hunks":[{"oldStart":1,"oldLines":1,"newStart":1,"newLines":1,"section":"","lines":[` +
				`{"kind":"REMOVED","oldLine":1,"newLine":null,"text":"# Website","noNewline":false},{"kind":"ADDED","oldLine":null,"newLine":1,"text":"# First","noNewline":false}]}]}`}},
		{name: "a file whose change is whitespace alone is left out when whitespace is ignored",
			document: repo(`shown: branchDiff(name: "spaced") { files { path } } ignored: branchDiff(name: "spaced", whitespace: IGNORE) { files { path } }`),
			viewer: oliviaAfter(func(f *orgFixture) {
				files := maps.Clone(f.objects.Files[shaOf("c")])
				files["README.md"] = "#  Website\n"
				files["feature.txt"] = "New\n"
				f.objects.Commit(shaOf("f"), files, "spaced")
				f.codeStore.SetBranch(f.website.ID, "spaced", shaOf("f"))
				f.codeStore.UpdateBranch(f.website.ID, "spaced", func(b *code.Branch) { b.Base = "main" })
			}),
			want: []string{`"shown":{"files":[{"path":"README.md"},{"path":"feature.txt"}]}`, `"ignored":{"files":[{"path":"feature.txt"}]}`}},
		{name: "a whitespace the API doesn't know", viewer: olivia, document: repo(`branchDiff(name: "feature", whitespace: ALL) { head }`),
			wantCode: "GRAPHQL_VALIDATION_FAILED"},
		{name: "a branch that doesn't live is null", viewer: olivia, document: repo(`branchDiff(name: "gone") { head }`), want: []string{`"branchDiff":null`}},
		{name: "main merges into nothing", viewer: olivia, document: repo(`branchDiff(name: "main") { head }`), wantCode: badUserInput, wantReason: "branch.default"},
		{name: "a branch's counts, without its files", viewer: olivia, document: repo(`branchDiffCounts(name: "feature") { base baseTip head fileCount additions deletions }`),
			want: []string{`"branchDiffCounts":{"base":"` + shaOf("c") + `","baseTip":"` + shaOf("c") + `","head":"` + shaOf("d") + `","fileCount":7,"additions":2,"deletions":6}`}},
		{name: "counts of a branch that doesn't live are null", viewer: olivia, document: repo(`branchDiffCounts(name: "gone") { fileCount }`),
			want: []string{`"branchDiffCounts":null`}},
		{name: "main counts nothing to merge", viewer: olivia, document: repo(`branchDiffCounts(name: "main") { fileCount }`), wantCode: badUserInput,
			wantReason: "branch.default"},
		{name: "a commit's, against its first parent", viewer: olivia, document: repo(`commitDiff(sha: "` + shaOf("b") + `") { base baseTip head files { status path } }`),
			want: []string{`"commitDiff":{"base":"` + shaOf("a") + `","baseTip":null,"head":"` + shaOf("b") + `","files":[{"status":"MODIFIED","path":"README.md"}]}`}},
		{name: "a root commit's, against the empty tree", viewer: olivia, document: repo(`commitDiff(sha: "` + shaOf("a") + `") { base files { status path } }`),
			want: []string{`"commitDiff":{"base":null,"files":[{"status":"ADDED","path":"README.md"}]}`}},
		{name: "a commit the repository doesn't hold is null", viewer: olivia, document: repo(`commitDiff(sha: "` + shaOf("e") + `") { head }`),
			want: []string{`"commitDiff":null`}},
		{name: "an abbreviated name", viewer: olivia, document: repo(`commitDiff(sha: "bbb") { head }`), wantCode: badUserInput, wantReason: "sha.invalid"},
	})
}

func TestDiffQueriesWithoutGit(t *testing.T) {
	tests := []struct {
		name     string
		fail     error
		wantCode string
	}{
		{name: "without a Git server", fail: code.ErrUnavailable, wantCode: unavailable},
		{name: "when Git fails", fail: errors.New("boom"), wantCode: internal},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newOrgFixture()
			f.objects.Fail = tt.fail
			body := f.query(&f.olivia, `{ organization(slug: "acme") { repository(slug: "website") { branchDiff(name: "feature") { head } } } }`)
			if !strings.Contains(body, `"code":"`+tt.wantCode+`"`) {
				t.Errorf("answer = %s, want an error coded %s", body, tt.wantCode)
			}
		})
	}
}
