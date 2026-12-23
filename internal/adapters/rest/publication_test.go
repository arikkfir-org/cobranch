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

// The fixture's check of everything website publishes, and the rows its findings name: a run whose log holds Acme's
// token, an issue whose description holds a private key, and an artifact marked public whose third version's body
// holds the token.
var (
	rowsCheck    = uuid.MustParse("00000000-0000-7000-8000-00000000cc05")
	rowsRun      = uuid.MustParse("00000000-0000-7000-8000-00000000cc06")
	rowsIssue    = uuid.MustParse("00000000-0000-7000-8000-00000000cc07")
	rowsArtifact = uuid.MustParse("00000000-0000-7000-8000-00000000cc08")
)

// withRowsCheck adds website's check of every source, done an hour ago, with a finding in a log, one in an issue and
// one in an artifact.
func withRowsCheck(f *orgFixture) {
	f.publicationStore.Now = now
	f.publicationStore.Add(publication.Check{ID: rowsCheck, OrgID: f.acme.ID, RepoID: f.website.ID, State: publication.StateDone,
		Sources: publication.RepositorySources, Refs: map[string]string{}, ScannedAt: now.Add(-time.Hour), CreatedAt: now.Add(-time.Hour),
		RowCounts: publication.RowCounts{RunCount: 4, LogCount: 6, SkippedLogCount: 1, IssueCount: 2, CommentCount: 5, ArtifactCount: 1}},
		publication.Finding{ID: uuid.New(), Kind: publication.KindSecret, SecretID: tokenSecret, SecretName: "token", Object: publication.ObjectLog,
			ObjectID: rowsRun, ObjectNumber: 12, Path: "build", Line: 40, OccurrenceCount: 3},
		publication.Finding{ID: uuid.New(), Kind: publication.KindPattern, Rule: "private-key", Object: publication.ObjectIssue, ObjectID: rowsIssue,
			ObjectNumber: 7, Field: "description", Line: 2, OccurrenceCount: 1},
		publication.Finding{ID: uuid.New(), Kind: publication.KindSecret, SecretID: tokenSecret, SecretName: "token", Object: publication.ObjectArtifact,
			ObjectID: rowsArtifact, ObjectNumber: 3, Field: "body", Line: 1, OccurrenceCount: 2})
}

// TestPublicationAPIStart starts checks of a repository.
func TestPublicationAPIStart(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "start one", viewer: olivia, method: "POST", path: fixed(checksPath), wantStatus: 202,
			checkAnswer: func(t *testing.T, f *orgFixture, rec *httptest.ResponseRecorder) {
				got := decode[PublicationCheck](t, rec.Body.Bytes())
				if got.State != PublicationCheckStatePending || got.RepositoryID == nil || *got.RepositoryID != f.website.ID || got.CreatedByID == nil || *got.CreatedByID != f.olivia.User.ID ||
					len(got.Sources) != 8 || got.Sources[0] != PublicationCheckSourcesGit || got.Sources[7] != PublicationCheckSourcesArtifacts || got.Clean ||
					got.Refs != nil || got.ScannedAt != nil {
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

// TestPublicationAPIList checks the pages of a repository's checks, newest first, and waiting for a change to them.
func TestPublicationAPIList(t *testing.T) {
	t.Parallel()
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
		{name: "list them already held, waiting for a change", viewer: olivia, before: withCheck, method: "GET", path: fixed(checksPath + "?limit=1"),
			wantStatus: 200, checkAnswer: func(t *testing.T, f *orgFixture, rec *httptest.ResponseRecorder) {
				started := time.Now()
				again := f.callWith(&f.olivia, "GET", checksPath+"?limit=1&waitSeconds=1", "", http.Header{"If-None-Match": []string{rec.Header().Get("Etag")}})
				if again.Code != http.StatusNotModified || time.Since(started) < time.Second {
					t.Errorf("listed again with its ETag = %d after %s, want 304 once the wait passed", again.Code, time.Since(started))
				}
			}},
		{name: "wait too long for the list", viewer: olivia, before: withCheck, method: "GET", path: fixed(checksPath + "?waitSeconds=60"), wantStatus: 400},
	})
}

// TestPublicationAPIRead checks reading one check and its report, and waiting for a change to it.
func TestPublicationAPIRead(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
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
		{name: "read one of every source", viewer: olivia, before: withRowsCheck, method: "GET", path: fixed(checksPath + "/" + rowsCheck.String()),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) { checkRowsReport(t, body) }},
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

// checkRowsReport fails t unless body is withRowsCheck's report: what it read of the rows, and its findings in a log
// and in an issue, each naming its row by ID and number, and its field or where in it, without a SHA.
func checkRowsReport(t *testing.T, body []byte) {
	t.Helper()
	got := decode[PublicationReport](t, body)
	if got.Check.ScannedAt == nil || !got.Check.ScannedAt.Equal(now.Add(-time.Hour)) || got.Check.RunCount != 4 || got.Check.LogCount != 6 ||
		got.Check.SkippedLogCount != 1 || got.Check.IssueCount != 2 || got.Check.CommentCount != 5 || got.Check.ArtifactCount != 1 ||
		len(got.Findings) != 3 {
		t.Fatalf("read %s", body)
	}
	for i, want := range []struct {
		object PublicationFindingObject
		id     uuid.UUID
		number int64
		field  string
		path   string
	}{
		{PublicationFindingObjectLog, rowsRun, 12, "", "build"},
		{PublicationFindingObjectIssue, rowsIssue, 7, "description", ""},
		{PublicationFindingObjectArtifact, rowsArtifact, 3, "body", ""},
	} {
		f := got.Findings[i]
		if f.Object != want.object || f.ObjectSHA != nil || f.ObjectID == nil || *f.ObjectID != want.id || f.ObjectNumber == nil ||
			*f.ObjectNumber != want.number || orEmpty(f.Field) != want.field || orEmpty(f.Path) != want.path || f.CommitSHA != nil {
			t.Errorf("finding %d of %s, want %+v", i, body, want)
		}
	}
}

// TestPublicationAPIDecide decides a check's findings.
func TestPublicationAPIDecide(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "fix one", viewer: olivia, before: withCheck, method: "PATCH", path: fixed(keyPath), body: `{"decision":"fixed"}`, header: mergePatchAt(`"1"`),
			wantStatus: 200, wantHeader: http.Header{"Etag": []string{`"2"`}},
			check: func(t *testing.T, f *orgFixture, body []byte) {
				got := decode[PublicationFinding](t, body)
				if got.Decision == nil || *got.Decision != PublicationFindingDecisionFixed || got.DecidedByID == nil || *got.DecidedByID != f.olivia.User.ID ||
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

// The fixture's check of Acme's own content, scanned an hour ago and stale since, and its finding in Acme's name.
var (
	ownCheck   = uuid.MustParse("00000000-0000-7000-8000-00000000cc0a")
	ownFinding = uuid.MustParse("00000000-0000-7000-8000-00000000cc0b")
)

const (
	ownChecksPath = "/v1/orgs/acme/publication-checks"
	ownCheckPath  = ownChecksPath + "/00000000-0000-7000-8000-00000000cc0a"
)

// withOwnCheck adds website's check and Acme's own, stale, with a finding nobody decided.
func withOwnCheck(f *orgFixture) {
	withCheck(f)
	f.publicationStore.Add(publication.Check{ID: ownCheck, OrgID: f.acme.ID, State: publication.StateDone, ScannedAt: now.Add(-time.Hour), Stale: true,
		CreatedAt: now.Add(-time.Hour)},
		publication.Finding{ID: ownFinding, Kind: publication.KindSecret, SecretID: tokenSecret, SecretName: "token", Object: publication.ObjectOrganization,
			ObjectID: f.acme.ID, Field: "name", Line: 1, OccurrenceCount: 1})
}

// TestPublicationAPIOrganization starts, reads and decides an organization's checks of its own content, which take
// org.manage and stand apart from its repositories'.
func TestPublicationAPIOrganization(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "start one", viewer: olivia, before: withCheck, method: "POST", path: fixed(ownChecksPath), wantStatus: 202,
			checkAnswer: func(t *testing.T, _ *orgFixture, rec *httptest.ResponseRecorder) {
				got := decode[PublicationCheck](t, rec.Body.Bytes())
				if got.State != PublicationCheckStatePending || got.RepositoryID != nil || len(got.Sources) != 1 ||
					got.Sources[0] != PublicationCheckSourcesOrganization || got.Stale || got.Cleared {
					t.Errorf("started %s", rec.Body)
				}
				if location := rec.Header().Get("Location"); location != ownChecksPath+"/"+got.Id.String() {
					t.Errorf("Location = %q", location)
				}
			}},
		{name: "start one as a Member", viewer: maxim, before: withOwnCheck, method: "POST", path: fixed(ownChecksPath), wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "start one from outside", viewer: nia, method: "POST", path: fixed(ownChecksPath), wantStatus: 404, wantCode: "organization.not_found"},
		{name: "list them, none of website's", viewer: olivia, before: withOwnCheck, method: "GET", path: fixed(ownChecksPath), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[struct{ Checks []PublicationCheck }](t, body).Checks
				if len(got) != 1 || got[0].Id != ownCheck || got[0].RepositoryID != nil || !got[0].Stale || got[0].Clean || got[0].Cleared {
					t.Errorf("the page is %s", body)
				}
			}},
		{name: "read one", viewer: olivia, before: withOwnCheck, method: "GET", path: fixed(ownCheckPath), wantStatus: 200,
			check: func(t *testing.T, f *orgFixture, body []byte) {
				got := decode[PublicationReport](t, body)
				if len(got.Findings) != 1 || got.Findings[0].Object != PublicationFindingObjectOrganization || got.Findings[0].ObjectID == nil ||
					*got.Findings[0].ObjectID != f.acme.ID || orEmpty(got.Findings[0].Field) != "name" {
					t.Errorf("read %s", body)
				}
			}},
		{name: "read website's as the organization's", viewer: olivia, before: withOwnCheck, method: "GET", path: fixed(ownChecksPath + "/" + scannedID.String()),
			wantStatus: 404, wantCode: "publication_check.not_found"},
		{name: "decide one", viewer: olivia, before: withOwnCheck, method: "PATCH", path: fixed(ownCheckPath + "/findings/" + ownFinding.String()),
			body: `{"decision":"dismissed"}`, header: mergePatchAt(`"1"`), wantStatus: 200, wantHeader: http.Header{"Etag": []string{`"2"`}}},
		{name: "decide one as a Member", viewer: maxim, before: withOwnCheck, method: "PATCH", path: fixed(ownCheckPath + "/findings/" + ownFinding.String()),
			body: `{"decision":"dismissed"}`, header: mergePatchAt(`*`), wantStatus: 403, wantCode: "auth.forbidden"},
	})
}
