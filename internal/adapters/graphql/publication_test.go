package graphql

import (
	"strconv"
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

// withCheck adds website's check, done an hour ago with its two findings nobody decided, to the fixture, and makes Max
// a Reader of website.
func (f *orgFixture) withCheck() {
	f.publicationStore.Now = now
	f.publicationStore.Add(publication.Check{ID: scannedID, OrgID: f.acme.ID, RepoID: f.website.ID, State: publication.StateDone,
		Sources: []publication.Source{publication.SourceGit}, Refs: map[string]string{"refs/tags/v1": shaOf("d"), "refs/heads/main": shaOf("c")},
		FileCount: 3, CommitCount: 3, SearchedSecretCount: 1, CreatedBy: f.olivia.User.ID, CreatedAt: now.Add(-time.Hour), StartedAt: now.Add(-time.Hour),
		FinishedAt: now.Add(-time.Hour)},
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
func (f *orgFixture) withRowsCheck() {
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

// checking is a mutation of field on the publication checks of the fixture's repository website, with args after its
// IDs and selection after them.
func checking(field, args, selection string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		f.withCheck()
		return `mutation { ` + field + `(organizationID: "` + f.acme.ID.String() + `", repositoryID: "` + f.website.ID.String() + `"` + args + `)` + selection + ` }`
	}
}

// websiteChecks is a query of website's field, with selection after it.
func websiteChecks(field, selection string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		f.withCheck()
		return `{ organization(slug: "acme") { repository(slug: "website") { ` + field + selection + ` } } }`
	}
}

// TestPublicationStart starts checks of a repository.
func TestPublicationStart(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "start one", viewer: olivia, document: checking("startPublicationCheck", "", ` { state sources clean refs { name } findings { id } createdByID }`),
			want: []string{`"state":"PENDING","sources":["GIT","REPOSITORY","ANNOTATIONS","JOBS","ISSUES","REVIEWS","DELIVERIES","ARTIFACTS"],"clean":false,"refs":null,` +
				`"findings":[],"createdByID":"`}},
		{name: "start one while another is unfinished", viewer: olivia, document: func(f *orgFixture) string {
			document := checking("startPublicationCheck", "", ` { id state }`)(f)
			f.publicationStore.Add(publication.Check{ID: tokenSecret, OrgID: f.acme.ID, RepoID: f.website.ID, State: publication.StateScanning, CreatedAt: now})
			return document
		}, want: []string{`"id":"` + tokenSecret.String() + `","state":"SCANNING"`}},
		{name: "start one as a Reader", viewer: maxim, document: checking("startPublicationCheck", "", ` { id }`), wantCode: forbidden},
		{name: "start one from outside", viewer: nia, document: checking("startPublicationCheck", "", ` { id }`), wantCode: notFound,
			wantReason: "repository.not_found"},
		{name: "start one signed out", document: checking("startPublicationCheck", "", ` { id }`), wantCode: unauthenticated},
	})
}

// TestPublicationRead lists a repository's checks and reads one with its findings.
func TestPublicationRead(t *testing.T) {
	newer := uuid.MustParse("00000000-0000-7000-8000-00000000cc09")
	withTwo := func(field, selection string) func(f *orgFixture) string {
		return func(f *orgFixture) string {
			document := websiteChecks(field, selection)(f)
			f.publicationStore.Add(publication.Check{ID: newer, OrgID: f.acme.ID, RepoID: f.website.ID, State: publication.StateFailed, Reason: "it broke",
				CreatedAt: now})
			return document
		}
	}
	cursor := strconv.FormatInt(now.UnixMicro(), 10) + "." + newer.String()
	runOrgCases(t, []orgCase{
		{name: "the first page", viewer: olivia, document: withTwo(`publicationChecks(first: 1)`, ` { nextCursor checks { id state reason } }`),
			want: []string{`{"nextCursor":"` + cursor + `","checks":[{"id":"` + newer.String() + `","state":"FAILED","reason":"it broke"}]}`}},
		{name: "the page its cursor names, findings and all", viewer: olivia,
			document: withTwo(`publicationChecks(first: 1, after: "`+cursor+`")`, ` { nextCursor checks { id findingCount openFindingCount clean findings { rule } } }`),
			want: []string{`{"nextCursor":null,"checks":[{"id":"` + scannedID.String() + `","findingCount":2,"openFindingCount":2,"clean":false,` +
				`"findings":[{"rule":"private-key"},{"rule":null}]}]}`}},
		{name: "a page that isn't", viewer: olivia, document: websiteChecks(`publicationChecks(first: 0)`, ` { nextCursor }`), wantCode: badUserInput,
			wantReason: "limit.invalid"},
		{name: "too large a page", viewer: olivia, document: websiteChecks(`publicationChecks(first: 101)`, ` { nextCursor }`), wantCode: badUserInput},
		{name: "a cursor that isn't", viewer: olivia, document: websiteChecks(`publicationChecks(after: "yesterday")`, ` { nextCursor }`), wantCode: badUserInput,
			wantReason: "cursor.invalid"},
		{name: "list them as a Reader", viewer: maxim, document: websiteChecks(`publicationChecks`, ` { nextCursor }`), wantCode: forbidden},
		{name: "read one", viewer: olivia, document: websiteChecks(`publicationCheck(id: "`+scannedID.String()+`")`,
			` { state refs { name sha } fileCount searchedSecretCount findings { id kind rule secretID secretName object path commitSHA line occurrenceCount decision version } }`),
			want: []string{`"state":"DONE","refs":[{"name":"refs/heads/main","sha":"` + shaOf("c") + `"},{"name":"refs/tags/v1","sha":"` + shaOf("d") + `"}]`,
				`"fileCount":3,"searchedSecretCount":1`,
				`{"id":"` + keyFinding.String() + `","kind":"PATTERN","rule":"private-key","secretID":null,"secretName":null,"object":"FILE","path":"deploy/id_rsa",` +
					`"commitSHA":"` + shaOf("a") + `","line":1,"occurrenceCount":2,"decision":null,"version":1}`,
				`{"id":"` + tokenFinding.String() + `","kind":"SECRET","rule":null,"secretID":"` + tokenSecret.String() + `","secretName":"token","object":"COMMIT",` +
					`"path":null,"commitSHA":"` + shaOf("b") + `","line":3,"occurrenceCount":1,"decision":null,"version":1}`}},
		{name: "read one of every source", viewer: olivia, document: func(f *orgFixture) string {
			document := websiteChecks(`publicationCheck(id: "`+rowsCheck.String()+`")`, ` { scannedAt runCount logCount skippedLogCount issueCount commentCount artifactCount `+
				`findings { object objectSHA objectID objectNumber field path commitSHA occurrenceCount } }`)(f)
			f.withRowsCheck()
			return document
		}, want: []string{`"scannedAt":"` + now.Add(-time.Hour).Format(time.RFC3339) + `","runCount":4,"logCount":6,"skippedLogCount":1,"issueCount":2,"commentCount":5,` +
			`"artifactCount":1`,
			`{"object":"LOG","objectSHA":null,"objectID":"` + rowsRun.String() + `","objectNumber":12,"field":null,"path":"build","commitSHA":null,"occurrenceCount":3}`,
			`{"object":"ISSUE","objectSHA":null,"objectID":"` + rowsIssue.String() + `","objectNumber":7,"field":"description","path":null,"commitSHA":null,` +
				`"occurrenceCount":1}`,
			`{"object":"ARTIFACT","objectSHA":null,"objectID":"` + rowsArtifact.String() + `","objectNumber":3,"field":"body","path":null,"commitSHA":null,` +
				`"occurrenceCount":2}`}},
		{name: "read one that isn't there", viewer: olivia,
			document: websiteChecks(`none: publicationCheck(id: "`+uuid.NewString()+`")`, ` { id } noID: publicationCheck(id: "latest") { id }`),
			want:     []string{`"none":null,"noID":null`}},
		{name: "read one as a Reader", viewer: maxim, document: websiteChecks(`publicationCheck(id: "`+scannedID.String()+`")`, ` { id }`), wantCode: forbidden},
	})
}

// TestPublicationDecide decides a check's findings.
func TestPublicationDecide(t *testing.T) {
	onKey := func(args, selection string) func(f *orgFixture) string {
		return checking("decidePublicationFinding", `, checkID: "`+scannedID.String()+`", id: "`+keyFinding.String()+`"`+args, selection)
	}
	runOrgCases(t, []orgCase{
		{name: "fix one", viewer: olivia, document: onKey(`, input: {decision: FIXED}, expectedVersion: 1`, ` { decision decidedByID decidedAt version }`),
			want: []string{`"decision":"FIXED","decidedByID":"`, `"version":2`}},
		{name: "take a decision back", viewer: olivia, document: onKey(`, input: {decision: null}`, ` { decision decidedByID decidedAt }`),
			want: []string{`{"decision":null,"decidedByID":null,"decidedAt":null}`}},
		{name: "decide one without a decision", viewer: olivia, document: onKey(`, input: {}`, ` { id }`), wantCode: badUserInput,
			wantReason: "finding.decision_invalid"},
		{name: "decide one decided meanwhile", viewer: olivia, document: onKey(`, input: {decision: DISMISSED}, expectedVersion: 7`, ` { id }`),
			wantCode: conflict, wantReason: "precondition.failed"},
		{name: "decide one with a version that isn't", viewer: olivia, document: onKey(`, input: {decision: DISMISSED}, expectedVersion: 0`, ` { id }`),
			wantCode: badUserInput, wantReason: "version.invalid"},
		{name: "decide one as a Reader", viewer: maxim, document: onKey(`, input: {decision: DISMISSED}`, ` { id }`), wantCode: forbidden},
		{name: "decide one that isn't there", viewer: olivia,
			document: checking("decidePublicationFinding", `, checkID: "`+scannedID.String()+`", id: "`+uuid.NewString()+`", input: {decision: FIXED}`, ` { id }`),
			wantCode: notFound, wantReason: "publication_finding.not_found"},
		{name: "decide one of a check that is no ID", viewer: olivia,
			document: checking("decidePublicationFinding", `, checkID: "latest", id: "`+keyFinding.String()+`", input: {decision: FIXED}`, ` { id }`),
			wantCode: notFound, wantReason: "publication_check.not_found"},
	})
}

// The fixture's check of Acme's own content, scanned an hour ago and stale since, and its finding in Acme's name.
var (
	ownCheck   = uuid.MustParse("00000000-0000-7000-8000-00000000cc0a")
	ownFinding = uuid.MustParse("00000000-0000-7000-8000-00000000cc0b")
)

// withOwnCheck adds website's check and Acme's own, stale, with a finding nobody decided.
func (f *orgFixture) withOwnCheck() {
	f.withCheck()
	f.publicationStore.Add(publication.Check{ID: ownCheck, OrgID: f.acme.ID, State: publication.StateDone, ScannedAt: now.Add(-time.Hour), Stale: true,
		CreatedAt: now.Add(-time.Hour)},
		publication.Finding{ID: ownFinding, Kind: publication.KindSecret, SecretID: tokenSecret, SecretName: "token", Object: publication.ObjectOrganization,
			ObjectID: f.acme.ID, Field: "name", Line: 1, OccurrenceCount: 1})
}

// owning is a mutation of field on the organization's own checks, with args after its ID and selection after them.
func owning(field, args, selection string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		f.withOwnCheck()
		return `mutation { ` + field + `(organizationID: "` + f.acme.ID.String() + `"` + args + `)` + selection + ` }`
	}
}

// acmeChecks is a query of Acme's field, with selection after it.
func acmeChecks(field, selection string) func(f *orgFixture) string {
	return func(f *orgFixture) string {
		f.withOwnCheck()
		return `{ organization(slug: "acme") { ` + field + selection + ` } }`
	}
}

// TestPublicationOrganization starts, reads and decides an organization's checks of its own content, which take
// org.manage and stand apart from its repositories'.
func TestPublicationOrganization(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "start one", viewer: olivia, document: func(f *orgFixture) string {
			f.withCheck()
			return `mutation { startPublicationCheck(organizationID: "` + f.acme.ID.String() + `") { state repositoryID sources stale cleared } }`
		}, want: []string{`{"state":"PENDING","repositoryID":null,"sources":["ORGANIZATION"],"stale":false,"cleared":false}`}},
		{name: "start one as a Member", viewer: maxim, document: owning("startPublicationCheck", "", ` { id }`), wantCode: forbidden},
		{name: "start one from outside", viewer: nia, document: owning("startPublicationCheck", "", ` { id }`), wantCode: notFound,
			wantReason: "organization.not_found"},
		{name: "list them, none of website's", viewer: olivia, document: acmeChecks(`publicationChecks`, ` { checks { id repositoryID stale clean cleared } }`),
			want: []string{`{"checks":[{"id":"` + ownCheck.String() + `","repositoryID":null,"stale":true,"clean":false,"cleared":false}]}`}},
		{name: "read one", viewer: olivia, document: acmeChecks(`publicationCheck(id: "`+ownCheck.String()+`")`, ` { findings { object objectID field } }`),
			want: []string{`{"object":"ORGANIZATION","objectID":"`, `","field":"name"}`}},
		{name: "read website's as the organization's", viewer: olivia, document: acmeChecks(`publicationCheck(id: "`+scannedID.String()+`")`, ` { id }`),
			want: []string{`"publicationCheck":null`}},
		{name: "list them as a Member", viewer: maxim, document: acmeChecks(`publicationChecks`, ` { nextCursor }`), wantCode: forbidden},
		{name: "decide one", viewer: olivia, document: owning("decidePublicationFinding", `, checkID: "`+ownCheck.String()+`", id: "`+ownFinding.String()+
			`", input: {decision: DISMISSED}`, ` { decision }`), want: []string{`{"decision":"DISMISSED"}`}},
		{name: "decide one of website's as the organization's", viewer: olivia, document: owning("decidePublicationFinding",
			`, checkID: "`+scannedID.String()+`", id: "`+keyFinding.String()+`", input: {decision: FIXED}`, ` { id }`), wantCode: notFound,
			wantReason: "publication_finding.not_found"},
	})
}

// TestPublicationCleared reads whether a repository's check is clean and current.
func TestPublicationCleared(t *testing.T) {
	current := uuid.MustParse("00000000-0000-7000-8000-00000000cc0c")
	runOrgCases(t, []orgCase{
		{name: "a clean, current check", viewer: olivia, document: func(f *orgFixture) string {
			document := websiteChecks(`publicationCheck(id: "`+current.String()+`")`, ` { clean stale cleared }`)(f)
			f.publicationStore.Add(publication.Check{ID: current, OrgID: f.acme.ID, RepoID: f.website.ID, State: publication.StateDone, ScannedAt: now,
				ReaderVersion: publication.ReaderVersion, CreatedAt: now})
			return document
		}, want: []string{`{"clean":true,"stale":false,"cleared":true}`}},
		{name: "a check of the history alone, with findings nobody decided", viewer: olivia,
			document: websiteChecks(`publicationCheck(id: "`+scannedID.String()+`")`, ` { stale cleared }`),
			want:     []string{`{"stale":false,"cleared":false}`}},
	})
}
