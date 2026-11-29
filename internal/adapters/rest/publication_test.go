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

// The fixture's check of website, and its findings: a private key in a file and Acme's secret token in a commit's
// message.
var (
	scannedID    = uuid.MustParse("00000000-0000-7000-8000-00000000cc01")
	keyFinding   = uuid.MustParse("00000000-0000-7000-8000-00000000cc02")
	tokenFinding = uuid.MustParse("00000000-0000-7000-8000-00000000cc03")
	tokenSecret  = uuid.MustParse("00000000-0000-7000-8000-00000000cc04")
)

const (
	checksPath  = "/v1/orgs/acme/repos/website/publication-checks"
	scannedPath = checksPath + "/00000000-0000-7000-8000-00000000cc01"
	keyPath     = scannedPath + "/findings/00000000-0000-7000-8000-00000000cc02"
)

// withCheck adds website's check, done an hour ago with its two findings nobody decided, to the fixture, and makes
// Max a Reader of website.
func withCheck(f *orgFixture) {
	f.publicationStore.Now = now
	f.publicationStore.Add(publication.Check{ID: scannedID, OrgID: f.acme.ID, RepoID: f.website.ID, State: publication.StateDone,
		Sources: []publication.Source{publication.SourceGit}, Refs: map[string]string{"refs/heads/main": shaOf("c")}, FileCount: 3, CommitCount: 3,
		SearchedSecretCount: 1, CreatedBy: f.olivia.User.ID, CreatedAt: now.Add(-time.Hour), StartedAt: now.Add(-time.Hour), FinishedAt: now.Add(-time.Hour)},
		publication.Finding{ID: keyFinding, Kind: publication.KindPattern, Rule: "private-key", Object: publication.ObjectFile, ObjectSHA: shaOf("e"),
			CommitSHA: shaOf("a"), Path: "deploy/id_rsa", Line: 1, OccurrenceCount: 2},
		publication.Finding{ID: tokenFinding, Kind: publication.KindSecret, SecretID: tokenSecret, SecretName: "token", Object: publication.ObjectCommit,
			ObjectSHA: shaOf("b"), CommitSHA: shaOf("b"), Line: 3, OccurrenceCount: 1})
	f.store.Grant(f.max.User.ID, auth.RoleReader, auth.ScopeRepository, f.website.ID)
}

// TestPublicationAPIStart starts checks of a repository.
func TestPublicationAPIStart(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "start one", viewer: olivia, method: "POST", path: fixed(checksPath), wantStatus: 202,
			checkAnswer: func(t *testing.T, f *orgFixture, rec *httptest.ResponseRecorder) {
				got := decode[PublicationCheck](t, rec.Body.Bytes())
				if got.State != PublicationCheckStatePending || got.RepositoryID != f.website.ID || got.CreatedByID == nil || *got.CreatedByID != f.olivia.User.ID ||
					len(got.Sources) != 1 || got.Sources[0] != PublicationCheckSourcesGit || got.Clean || got.Refs != nil {
					t.Errorf("started %s", rec.Body)
				}
				if location := rec.Header().Get("Location"); location != checksPath+"/"+got.Id.String() {
					t.Errorf("Location = %q", location)
				}
				if rec.Header().Get("Etag") == "" {
					t.Error("no ETag")
				}
			}},
		{name: "start one while another is unfinished", viewer: olivia, method: "POST", path: fixed(checksPath), wantStatus: 202,
			before: func(f *orgFixture) {
				f.publicationStore.Add(publication.Check{ID: scannedID, OrgID: f.acme.ID, RepoID: f.website.ID, State: publication.StateScanning})
			},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[PublicationCheck](t, body); got.Id != scannedID || got.State != PublicationCheckStateScanning {
					t.Errorf("started %s, want the unfinished check", body)
				}
			}},
		{name: "start one as a Reader", viewer: maxim, before: withCheck, method: "POST", path: fixed(checksPath), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "start one from outside", viewer: nia, method: "POST", path: fixed(checksPath), wantStatus: 404, wantCode: "organization.not_found"},
	})
}

// TestPublicationAPIRead lists a repository's checks and reads one with its findings.
func TestPublicationAPIRead(t *testing.T) {
	newer := uuid.MustParse("00000000-0000-7000-8000-00000000cc09")
	withTwo := func(f *orgFixture) {
		withCheck(f)
		f.publicationStore.Add(publication.Check{ID: newer, OrgID: f.acme.ID, RepoID: f.website.ID, State: publication.StateFailed, Reason: "it broke",
			CreatedAt: now})
	}
	second := "?cursor=" + strconv.FormatInt(now.UnixMicro(), 10) + "." + newer.String() + "&limit=1"
	runOrgCases(t, []orgCase{
		{name: "the first page", viewer: olivia, before: withTwo, method: "GET", path: fixed(checksPath + "?limit=1"), wantStatus: 200,
			wantHeader: http.Header{"Link": []string{`<` + second + `>; rel="next"`}},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[struct{ Checks []PublicationCheck }](t, body).Checks
				if len(got) != 1 || got[0].Id != newer || got[0].State != PublicationCheckStateFailed || got[0].Reason == nil || *got[0].Reason != "it broke" {
					t.Errorf("the page is %s", body)
				}
			}},
		{name: "the page its Link names", viewer: olivia, before: withTwo, method: "GET", path: fixed(checksPath + second), wantStatus: 200,
			wantHeader: http.Header{"Link": nil},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[struct{ Checks []PublicationCheck }](t, body).Checks
				if len(got) != 1 || got[0].Id != scannedID || got[0].FindingCount != 2 || got[0].OpenFindingCount != 2 || got[0].Clean {
					t.Errorf("the page is %s", body)
				}
			}},
		{name: "a repository without checks", viewer: olivia, method: "GET", path: fixed(checksPath), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := strings.TrimSpace(string(body)); got != `{"checks":[]}` {
					t.Errorf("listed %s", got)
				}
			}},
		{name: "list them as a Reader", viewer: maxim, before: withCheck, method: "GET", path: fixed(checksPath), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "read one", viewer: olivia, before: withCheck, method: "GET", path: fixed(scannedPath), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[PublicationReport](t, body)
				if got.Check.Id != scannedID || got.Check.State != PublicationCheckStateDone || got.Check.FinishedAt == nil || got.Check.Refs == nil ||
					len(got.Findings) != 2 || got.Findings[0].Rule == nil || *got.Findings[0].Rule != "private-key" || got.Findings[0].Decision != nil ||
					got.Findings[1].SecretName == nil || *got.Findings[1].SecretName != "token" || got.Findings[1].Path != nil {
					t.Errorf("read %s", body)
				}
				if strings.Contains(string(body), "value") {
					t.Errorf("the report holds a value: %s", body)
				}
			}},
		{name: "read one already held", viewer: olivia, before: withCheck, method: "GET", path: fixed(scannedPath), wantStatus: 200,
			checkAnswer: func(t *testing.T, f *orgFixture, rec *httptest.ResponseRecorder) {
				again := f.callWith(&f.olivia, "GET", scannedPath, "", http.Header{"If-None-Match": []string{rec.Header().Get("Etag")}})
				if again.Code != http.StatusNotModified {
					t.Errorf("read again with its ETag = %d, want 304", again.Code)
				}
			}},
		{name: "read one that isn't there", viewer: olivia, before: withCheck, method: "GET", path: fixed(checksPath + "/" + uuid.NewString()), wantStatus: 404,
			wantCode: "publication_check.not_found"},
		{name: "wait too long", viewer: olivia, before: withCheck, method: "GET", path: fixed(scannedPath + "?waitSeconds=60"), wantStatus: 400},
	})
}

// TestPublicationAPIDecide decides a check's findings.
func TestPublicationAPIDecide(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "fix one", viewer: olivia, before: withCheck, method: "PATCH", path: fixed(keyPath), body: `{"decision":"fixed"}`, header: mergePatchAt(`"1"`),
			wantStatus: 200, wantHeader: http.Header{"Etag": []string{`"2"`}},
			check: func(t *testing.T, f *orgFixture, body []byte) {
				got := decode[PublicationFinding](t, body)
				if got.Decision == nil || *got.Decision != Fixed || got.DecidedByID == nil || *got.DecidedByID != f.olivia.User.ID ||
					got.DecidedAt == nil {
					t.Errorf("decided %s", body)
				}
			}},
		{name: "take a decision back", viewer: olivia, before: withCheck, method: "PATCH", path: fixed(keyPath), body: `{"decision":null}`, header: mergePatchAt(`*`),
			wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[PublicationFinding](t, body); got.Decision != nil || got.DecidedByID != nil {
					t.Errorf("decided %s", body)
				}
			}},
		{name: "decide one without saying from what", viewer: olivia, before: withCheck, method: "PATCH", path: fixed(keyPath), body: `{"decision":"fixed"}`,
			header: mergePatch, wantStatus: 428, wantCode: "precondition.required"},
		{name: "decide one decided meanwhile", viewer: olivia, before: withCheck, method: "PATCH", path: fixed(keyPath), body: `{"decision":"fixed"}`,
			header: mergePatchAt(`"7"`), wantStatus: 412, wantCode: "precondition.failed"},
		{name: "a decision that isn't one", viewer: olivia, before: withCheck, method: "PATCH", path: fixed(keyPath), body: `{"decision":"ignored"}`,
			header: mergePatchAt(`*`), wantStatus: 400, wantCode: "finding.decision_invalid"},
		{name: "no decision", viewer: olivia, before: withCheck, method: "PATCH", path: fixed(keyPath), body: `{}`, header: mergePatchAt(`*`), wantStatus: 400,
			wantCode: "finding.decision_invalid"},
		{name: "decide one as a Reader", viewer: maxim, before: withCheck, method: "PATCH", path: fixed(keyPath), body: `{"decision":"dismissed"}`,
			header: mergePatchAt(`*`), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "decide one that isn't there", viewer: olivia, before: withCheck, method: "PATCH", path: fixed(scannedPath + "/findings/" + uuid.NewString()),
			body: `{"decision":"fixed"}`, header: mergePatchAt(`*`), wantStatus: 404, wantCode: "publication_finding.not_found"},
	})
}
