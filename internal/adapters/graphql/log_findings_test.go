package graphql

import (
	"context"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/publication"
	"cobranch.dev/internal/services/repos"
)

// The fixture's findings in website's run logs: a GitHub token printed in run 3's build log a minute ago, and Acme's
// stored token in run 4's deploy log now.
var (
	printedFinding = uuid.MustParse("00000000-0000-7000-8000-00000000cd01")
	storedFinding  = uuid.MustParse("00000000-0000-7000-8000-00000000cd02")
	loggedRun      = uuid.MustParse("00000000-0000-7000-8000-00000000cd03")
)

// withLogFindings adds website's two log findings, nobody's decided, to the fixture, and makes Max a Reader of website.
func (f *orgFixture) withLogFindings() {
	f.publicationStore.Now = now
	f.publicationStore.AddLogFinding(publication.LogFinding{ID: printedFinding, OrgID: f.acme.ID, RepoID: f.website.ID, RunID: loggedRun, RunNumber: 3,
		Container: "build", Kind: publication.KindPattern, Rule: "github-token", Line: 12, CreatedAt: now.Add(-time.Minute)})
	f.publicationStore.AddLogFinding(publication.LogFinding{ID: storedFinding, OrgID: f.acme.ID, RepoID: f.website.ID, RunID: uuid.New(), RunNumber: 4,
		Container: "deploy", Kind: publication.KindSecret, SecretID: tokenSecret, SecretName: "token", Line: 2})
	f.store.Grant(f.max.User.ID, auth.RoleReader, auth.ScopeRepository, f.website.ID)
}

// websiteLogFindings is a query of website's logFindings with args, and selection after them.
func websiteLogFindings(args, selection string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		f.withLogFindings()
		return `{ organization(slug: "acme") { repository(slug: "website") { logFindings` + args + selection + ` } } }`
	}
}

// TestLogFindingsRead lists website's log findings.
func TestLogFindingsRead(t *testing.T) {
	cursor := strconv.FormatInt(now.UnixMicro(), 10) + "." + storedFinding.String()
	runOrgCases(t, []orgCase{
		{name: "the first page", viewer: olivia, document: websiteLogFindings(`(first: 1)`, ` { nextCursor findings { id runNumber container kind secretID secretName line decision } }`),
			want: []string{`{"nextCursor":"` + cursor + `","findings":[{"id":"` + storedFinding.String() + `","runNumber":4,"container":"deploy","kind":"SECRET",` +
				`"secretID":"` + tokenSecret.String() + `","secretName":"token","line":2,"decision":null}]}`}},
		{name: "the page its cursor names", viewer: olivia, document: websiteLogFindings(`(first: 1, after: "`+cursor+`")`, ` { nextCursor findings { id runID rule } }`),
			want: []string{`{"nextCursor":null,"findings":[{"id":"` + printedFinding.String() + `","runID":"` + loggedRun.String() + `","rule":"github-token"}]}`}},
		{name: "one run's", viewer: olivia, document: websiteLogFindings(`(runNumber: 3)`, ` { findings { id } }`),
			want: []string{`{"findings":[{"id":"` + printedFinding.String() + `"}]}`}},
		{name: "a run that has none", viewer: olivia, document: websiteLogFindings(`(runNumber: 9)`, ` { nextCursor findings { id } }`),
			want: []string{`{"nextCursor":null,"findings":[]}`}},
		{name: "a run number that isn't", viewer: olivia, document: websiteLogFindings(`(runNumber: 0)`, ` { nextCursor }`), wantCode: badUserInput,
			wantReason: "run.invalid"},
		{name: "a page that isn't", viewer: olivia, document: websiteLogFindings(`(first: 0)`, ` { nextCursor }`), wantCode: badUserInput,
			wantReason: "limit.invalid"},
		{name: "too large a page", viewer: olivia, document: websiteLogFindings(`(first: 101)`, ` { nextCursor }`), wantCode: badUserInput},
		{name: "a cursor that isn't", viewer: olivia, document: websiteLogFindings(`(after: "yesterday")`, ` { nextCursor }`), wantCode: badUserInput,
			wantReason: "cursor.invalid"},
		{name: "list them as a Reader", viewer: maxim, document: websiteLogFindings(``, ` { nextCursor }`), wantCode: forbidden},
	})
}

// decidingLog is a decideLogFinding mutation of the fixture's printed token, with args after its IDs and selection
// after them.
func decidingLog(args, selection string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		f.withLogFindings()
		return `mutation { decideLogFinding(organizationID: "` + f.acme.ID.String() + `", repositoryID: "` + f.website.ID.String() + `", id: "` +
			printedFinding.String() + `"` + args + `)` + selection + ` }`
	}
}

// TestLogFindingsDecide decides a finding in website's run log, and takes the decision back.
func TestLogFindingsDecide(t *testing.T) {
	reasoned := strings.Repeat("x", publication.MaxReasonLength+1)
	runOrgCases(t, []orgCase{
		{name: "dismiss one", viewer: olivia,
			document: decidingLog(`, input: {decision: DISMISSED, reason: "  a test fixture's token  "}, expectedVersion: 1`, ` { decision reason decidedByID decidedAt version }`),
			want:     []string{`"decision":"DISMISSED","reason":"a test fixture's token","decidedByID":"`, `"version":2`}},
		{name: "take a decision back", viewer: olivia, document: decidingLog(`, input: {decision: null}`, ` { decision reason decidedByID decidedAt }`),
			want: []string{`{"decision":null,"reason":null,"decidedByID":null,"decidedAt":null}`}},
		{name: "fix one without a reason", viewer: olivia, document: decidingLog(`, input: {decision: FIXED}`, ` { id }`), wantCode: badUserInput,
			wantReason: "finding.reason_required"},
		{name: "open one with a reason", viewer: olivia, document: decidingLog(`, input: {decision: null, reason: "why"}`, ` { id }`), wantCode: badUserInput,
			wantReason: "finding.reason_invalid"},
		{name: "fix one with too long a reason", viewer: olivia, document: decidingLog(`, input: {decision: FIXED, reason: "`+reasoned+`"}`, ` { id }`),
			wantCode: badUserInput, wantReason: "finding.reason_invalid"},
		{name: "decide one without a decision", viewer: olivia, document: decidingLog(`, input: {reason: "why"}`, ` { id }`), wantCode: badUserInput,
			wantReason: "finding.decision_invalid"},
		{name: "decide one decided meanwhile", viewer: olivia, document: decidingLog(`, input: {decision: FIXED, reason: "rotated"}, expectedVersion: 7`, ` { id }`),
			wantCode: conflict, wantReason: "precondition.failed"},
		{name: "decide one with a version that isn't", viewer: olivia, document: decidingLog(`, input: {decision: FIXED, reason: "rotated"}, expectedVersion: 0`, ` { id }`),
			wantCode: badUserInput, wantReason: "version.invalid"},
		{name: "decide one as a Reader", viewer: maxim, document: decidingLog(`, input: {decision: FIXED, reason: "rotated"}`, ` { id }`), wantCode: forbidden},
		{name: "decide one that isn't there", viewer: olivia, document: func(f *orgFixture) string {
			f.withLogFindings()
			return `mutation { decideLogFinding(organizationID: "` + f.acme.ID.String() + `", repositoryID: "` + f.website.ID.String() + `", id: "` + uuid.NewString() +
				`", input: {decision: FIXED, reason: "rotated"}) { id } }`
		}, wantCode: notFound, wantReason: "log_finding.not_found"},
		{name: "decide one of another repository", viewer: olivia, document: func(f *orgFixture) string {
			f.withLogFindings()
			docs := repos.Repository{ID: uuid.New(), OrgID: f.acme.ID, Slug: "docs", Name: "Docs", ObjectFormat: "sha1", CreatedBy: f.olivia.User.ID, CreatedAt: now}
			if err := f.repoStore.Create(context.Background(), f.olivia.User.ID, docs, 0); err != nil {
				panic(err)
			}
			return `mutation { decideLogFinding(organizationID: "` + f.acme.ID.String() + `", repositoryID: "` + docs.ID.String() + `", id: "` +
				printedFinding.String() + `", input: {decision: FIXED, reason: "rotated"}) { id } }`
		}, wantCode: notFound, wantReason: "log_finding.not_found"},
	})
}
