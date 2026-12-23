package rest

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/publication"
)

// The fixture's findings in website's run logs: a token printed in run 3's build log, and Acme's stored token in run
// 4's deploy log, found a minute later.
var (
	printedFinding = uuid.MustParse("00000000-0000-7000-8000-00000000cd01")
	storedFinding  = uuid.MustParse("00000000-0000-7000-8000-00000000cd02")
	loggedRun      = uuid.MustParse("00000000-0000-7000-8000-00000000cd03")
)

const (
	logFindingsPath   = "/v1/orgs/acme/repos/website/log-findings"
	printedFindingURL = logFindingsPath + "/00000000-0000-7000-8000-00000000cd01"
)

// withLogFindings adds website's two log findings, nobody's decided, and makes Max a Reader of website.
func withLogFindings(f *orgFixture) {
	f.publicationStore.Now = now
	f.publicationStore.AddLogFinding(publication.LogFinding{ID: printedFinding, OrgID: f.acme.ID, RepoID: f.website.ID, RunID: loggedRun, RunNumber: 3,
		Container: "build", Kind: publication.KindPattern, Rule: "github-token", Line: 12, CreatedAt: now.Add(-time.Minute)})
	f.publicationStore.AddLogFinding(publication.LogFinding{ID: storedFinding, OrgID: f.acme.ID, RepoID: f.website.ID, RunID: uuid.New(), RunNumber: 4,
		Container: "deploy", Kind: publication.KindSecret, SecretID: tokenSecret, SecretName: "token", Line: 2, CreatedAt: now})
	f.store.Grant(f.max.User.ID, auth.RoleReader, auth.ScopeRepository, f.website.ID)
}

// logFindingsOf decodes a page of log findings.
func logFindingsOf(t *testing.T, body []byte) []LogFinding {
	t.Helper()
	return decode[struct{ Findings []LogFinding }](t, body).Findings
}

// TestLogFindingsAPIList checks the pages of a repository's log findings, newest first, a run's alone, and waiting for
// a change to them.
func TestLogFindingsAPIList(t *testing.T) {
	t.Parallel()
	second := "?cursor=" + strconv.FormatInt(now.UnixMicro(), 10) + "." + storedFinding.String() + "&limit=1"
	runOrgCases(t, []orgCase{
		{name: "the first page", viewer: olivia, before: withLogFindings, method: "GET", path: fixed(logFindingsPath + "?limit=1"), wantStatus: 200,
			wantHeader: http.Header{"Link": []string{`<` + second + `>; rel="next"`}},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := logFindingsOf(t, body)
				if len(got) != 1 || got[0].Id != storedFinding || got[0].Kind != LogFindingKindSecret || orEmpty(got[0].SecretName) != "token" ||
					got[0].SecretID == nil || got[0].RunNumber != 4 || got[0].Container != "deploy" || got[0].Line != 2 || got[0].Decision != nil {
					t.Errorf("the page is %s", body)
				}
			}},
		{name: "the page its Link names", viewer: olivia, before: withLogFindings, method: "GET", path: fixed(logFindingsPath + second), wantStatus: 200,
			wantHeader: http.Header{"Link": nil},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := logFindingsOf(t, body)
				if len(got) != 1 || got[0].Id != printedFinding || orEmpty(got[0].Rule) != "github-token" || got[0].RunID != loggedRun {
					t.Errorf("the page is %s", body)
				}
			}},
		{name: "a run's alone, and its next page", viewer: olivia, before: func(f *orgFixture) {
			withLogFindings(f)
			f.publicationStore.AddLogFinding(publication.LogFinding{OrgID: f.acme.ID, RepoID: f.website.ID, RunID: uuid.New(), RunNumber: 4,
				Container: "build", Kind: publication.KindPattern, Rule: "private-key", Line: 1, CreatedAt: now.Add(-30 * time.Second)})
		}, method: "GET", path: fixed(logFindingsPath + "?run=4&limit=1"),
			wantStatus: 200, wantHeader: http.Header{"Link": []string{`<?run=4&` + second[1:] + `>; rel="next"`}},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := logFindingsOf(t, body); len(got) != 1 || got[0].RunNumber != 4 {
					t.Errorf("run 4's findings are %s", body)
				}
			}},
		{name: "a repository without any", viewer: olivia, method: "GET", path: fixed(logFindingsPath), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := strings.TrimSpace(string(body)); got != `{"findings":[]}` {
					t.Errorf("listed %s", got)
				}
			}},
		{name: "list them as a Reader", viewer: maxim, before: withLogFindings, method: "GET", path: fixed(logFindingsPath), wantStatus: 403,
			wantCode: "auth.forbidden"},
		{name: "list them from outside", viewer: nia, method: "GET", path: fixed(logFindingsPath), wantStatus: 404, wantCode: "organization.not_found"},
		{name: "list them already held, waiting for a change", viewer: olivia, before: withLogFindings, method: "GET", path: fixed(logFindingsPath),
			wantStatus: 200, checkAnswer: func(t *testing.T, f *orgFixture, rec *httptest.ResponseRecorder) {
				started := time.Now()
				again := f.callWith(&f.olivia, "GET", logFindingsPath+"?waitSeconds=1", "", http.Header{"If-None-Match": []string{rec.Header().Get("Etag")}})
				if again.Code != http.StatusNotModified || time.Since(started) < time.Second {
					t.Errorf("listed again with its ETag = %d after %s, want 304 once the wait passed", again.Code, time.Since(started))
				}
			}},
		{name: "start from a cursor that isn't one", viewer: olivia, method: "GET", path: fixed(logFindingsPath + "?cursor=nope"), wantStatus: 400,
			wantCode: "cursor.invalid"},
	})
}

// TestLogFindingsAPIDecide decides log findings.
func TestLogFindingsAPIDecide(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "dismiss one with a reason", viewer: olivia, before: withLogFindings, method: "PATCH", path: fixed(printedFindingURL),
			body: `{"decision":"dismissed","reason":"A revoked token in a test"}`, header: mergePatchAt(`"1"`), wantStatus: 200,
			wantHeader: http.Header{"Etag": []string{`"2"`}},
			check: func(t *testing.T, f *orgFixture, body []byte) {
				got := decode[LogFinding](t, body)
				if got.Decision == nil || *got.Decision != LogFindingDecisionDismissed || orEmpty(got.Reason) != "A revoked token in a test" ||
					got.DecidedByID == nil || *got.DecidedByID != f.olivia.User.ID || got.DecidedAt == nil {
					t.Errorf("decided %s", body)
				}
			}},
		{name: "take a decision back", viewer: olivia, before: withLogFindings, method: "PATCH", path: fixed(printedFindingURL),
			body: `{"decision":null,"reason":null}`, header: mergePatchAt(`*`), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[LogFinding](t, body); got.Decision != nil || got.Reason != nil || got.DecidedByID != nil {
					t.Errorf("decided %s", body)
				}
			}},
		{name: "decide one without a reason", viewer: olivia, before: withLogFindings, method: "PATCH", path: fixed(printedFindingURL),
			body: `{"decision":"fixed"}`, header: mergePatchAt(`*`), wantStatus: 400, wantCode: "finding.reason_required"},
		{name: "decide one without saying from what", viewer: olivia, before: withLogFindings, method: "PATCH", path: fixed(printedFindingURL),
			body: `{"decision":"fixed","reason":"rotated"}`, header: mergePatch, wantStatus: 428, wantCode: "precondition.required"},
		{name: "decide one decided meanwhile", viewer: olivia, before: withLogFindings, method: "PATCH", path: fixed(printedFindingURL),
			body: `{"decision":"fixed","reason":"rotated"}`, header: mergePatchAt(`"7"`), wantStatus: 412, wantCode: "precondition.failed"},
		{name: "no decision", viewer: olivia, before: withLogFindings, method: "PATCH", path: fixed(printedFindingURL), body: `{"reason":"rotated"}`,
			header: mergePatchAt(`*`), wantStatus: 400, wantCode: "finding.decision_invalid"},
		{name: "decide one as a Reader", viewer: maxim, before: withLogFindings, method: "PATCH", path: fixed(printedFindingURL),
			body: `{"decision":"fixed","reason":"rotated"}`, header: mergePatchAt(`*`), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "decide one that isn't there", viewer: olivia, before: withLogFindings, method: "PATCH", path: fixed(logFindingsPath + "/" + uuid.NewString()),
			body: `{"decision":"fixed","reason":"rotated"}`, header: mergePatchAt(`*`), wantStatus: 404, wantCode: "log_finding.not_found"},
	})
}
