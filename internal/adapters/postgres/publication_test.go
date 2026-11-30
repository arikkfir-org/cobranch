package postgres

import (
	"context"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/services/publication"
	"cobranch.dev/internal/services/secrets"
)

// publicationFixture is Acme's secretFixture with a PublicationStore, and token, a secret of the organization's that
// findings name.
type publicationFixture struct {
	*secretFixture
	checks *PublicationStore
	token  secrets.Secret
}

func newPublicationFixture(t *testing.T) *publicationFixture {
	t.Helper()
	f := &publicationFixture{secretFixture: newSecretFixture(t)}
	f.checks = NewPublicationStore(f.pool)
	f.token = f.create(t, uuid.Nil, "token", "sealed-token")
	return f
}

// start starts a check of website's for Olivia, and fails t unless it is a new one.
func (f *publicationFixture) start(t *testing.T) publication.Check {
	t.Helper()
	c, created, err := f.checks.Create(context.Background(), f.olivia, publication.Check{ID: uuid.Must(uuid.NewV7()), OrgID: f.acme.ID, RepoID: f.website.ID,
		Sources: []publication.Source{publication.SourceGit}})
	if err != nil || !created {
		t.Fatalf("Create() = %+v, %t, %v; want a new check", c, created, err)
	}
	return c
}

// claim claims the check that is due, and fails t unless it is want.
func (f *publicationFixture) claim(t *testing.T, want uuid.UUID) publication.Claimed {
	t.Helper()
	c, found, err := f.checks.Claim(context.Background(), time.Minute)
	if err != nil || !found || c.ID != want || c.State != publication.StateScanning || c.LeaseUntil.IsZero() || c.StartedAt.IsZero() {
		t.Fatalf("Claim() = %+v, %t, %v; want %s claimed", c, found, err, want)
	}
	return c
}

// finish records the scan of claimed as done with findings, by a worker of the current ReaderVersion, and fails t
// unless the claim held.
func (f *publicationFixture) finish(t *testing.T, claimed publication.Claimed, findings ...publication.Finding) {
	t.Helper()
	held, err := f.checks.Finish(context.Background(), claimed, publication.Result{State: publication.StateDone, Refs: map[string]string{"refs/heads/main": "c3"},
		FileCount: 4, SkippedFileCount: 1, CommitCount: 3, TagCount: 1, SearchedSecretCount: 1, UnsearchedSecretCount: 2, ReaderVersion: publication.ReaderVersion,
		Findings: findings})
	if err != nil || !held {
		t.Fatalf("Finish() = %t, %v; want the claim held", held, err)
	}
}

// findings are a pattern found in a file and token's value in a commit's message.
func (f *publicationFixture) findings(checkID uuid.UUID) []publication.Finding {
	return []publication.Finding{
		{ID: uuid.Must(uuid.NewV7()), CheckID: checkID, Kind: publication.KindPattern, Rule: "private-key", Object: publication.ObjectFile, ObjectSHA: "b1", CommitSHA: "c1",
			Path: "id_rsa", Line: 1, OccurrenceCount: 2},
		{ID: uuid.Must(uuid.NewV7()), CheckID: checkID, Kind: publication.KindSecret, SecretID: f.token.ID, SecretName: "token", Object: publication.ObjectCommit,
			ObjectSHA: "c2", CommitSHA: "c2", Line: 3, OccurrenceCount: 1},
	}
}

func TestPublicationStoreCreate(t *testing.T) {
	t.Parallel()
	f := newPublicationFixture(t)
	ctx := context.Background()
	c := f.start(t)
	if c.State != publication.StatePending || c.CreatedBy != f.olivia || len(c.Sources) != 1 || c.Sources[0] != publication.SourceGit || c.Version != 1 {
		t.Errorf("Create() = %+v, want Olivia's pending check of the Git history", c)
	}
	again, created, err := f.checks.Create(ctx, f.max, publication.Check{ID: uuid.Must(uuid.NewV7()), OrgID: f.acme.ID, RepoID: f.website.ID})
	if err != nil || created || again.ID != c.ID {
		t.Errorf("Create() while one is unfinished = %+v, %t, %v; want %s", again, created, err, c.ID)
	}
	if _, _, err := f.checks.Create(ctx, f.olivia, publication.Check{ID: uuid.Must(uuid.NewV7()), OrgID: uuid.New(), RepoID: f.website.ID}); !errors.Is(err, publication.ErrNotFound) {
		t.Errorf("Create() in another organization = %v, want %v", err, publication.ErrNotFound)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = 'publication_check.started' AND subject_id = $1 AND actor_id = $2", c.ID, f.olivia); n != 1 {
		t.Errorf("%d events of the check's start, want 1", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name = 'publication_checks' AND principal_id = $1", f.olivia); n != 1 {
		t.Errorf("%d audit rows of the check, want 1", n)
	}
}

// TestPublicationStoreScan claims a check, fails an attempt, claims it again and finishes it with its findings.
func TestPublicationStoreScan(t *testing.T) {
	t.Parallel()
	f := newPublicationFixture(t)
	ctx := context.Background()
	if _, found, err := f.checks.Claim(ctx, time.Minute); found || err != nil {
		t.Fatalf("Claim() with no check = %t, %v", found, err)
	}
	c := f.start(t)
	first := f.claim(t, c.ID)
	if _, found, err := f.checks.Claim(ctx, time.Minute); found || err != nil {
		t.Errorf("Claim() of a check another worker holds = %t, %v", found, err)
	}
	held, err := f.checks.Finish(ctx, first, publication.Result{State: publication.StatePending, Reason: "try again", DueAt: time.Now().Add(-time.Second),
		ReaderVersion: publication.ReaderVersion})
	if err != nil || !held {
		t.Fatalf("Finish() of a failed attempt = %t, %v", held, err)
	}
	// A failed attempt records no version, so a worker from before it was recorded, which writes none, can't finish the
	// check with the version a newer one's attempt left.
	if got, err := f.checks.Get(ctx, c.ID); err != nil || got.State != publication.StatePending || got.Reason != "try again" || !got.FinishedAt.IsZero() ||
		got.ReaderVersion != 0 {
		t.Errorf("after a failed attempt, the check is %+v, %v", got, err)
	}
	second := f.claim(t, c.ID)
	if second.Attempts != 1 {
		t.Errorf("Claim() again counts %d failed attempts, want 1", second.Attempts)
	}
	want := f.findings(c.ID)
	f.finish(t, second, want...)
	if held, err := f.checks.Finish(ctx, first, publication.Result{State: publication.StateFailed}); err != nil || held {
		t.Errorf("Finish() under a lease that ended = %t, %v; want it not held", held, err)
	}
	got, err := f.checks.Get(ctx, c.ID)
	if err != nil || got.State != publication.StateDone || got.Reason != "" || got.FinishedAt.IsZero() || got.FileCount != 4 || got.SkippedFileCount != 1 ||
		got.CommitCount != 3 || got.TagCount != 1 || got.SearchedSecretCount != 1 || got.UnsearchedSecretCount != 2 || got.FindingCount != 2 ||
		got.OpenFindingCount != 2 || !maps.Equal(got.Refs, map[string]string{"refs/heads/main": "c3"}) || got.Clean() || got.ReaderVersion != publication.ReaderVersion {
		t.Fatalf("after its scan, the check is %+v, %v", got, err)
	}
	found, err := f.checks.Findings(ctx, c.ID)
	if err != nil || len(found) != len(want) {
		t.Fatalf("Findings() = %+v, %v; want %d", found, err, len(want))
	}
	for i := range want {
		want[i].Version = 1
		if found[i] != want[i] {
			t.Errorf("finding %d = %+v, want %+v", i, found[i], want[i])
		}
	}
	if _, found, err := f.checks.Claim(ctx, time.Minute); found || err != nil {
		t.Errorf("Claim() of a check that is done = %t, %v", found, err)
	}
	f.start(t)
}

// TestPublicationStoreClaimAfterAStop claims a check whose worker stopped while it scanned, its lease over: the claim
// counts that scan as a failed attempt.
func TestPublicationStoreClaimAfterAStop(t *testing.T) {
	t.Parallel()
	f := newPublicationFixture(t)
	ctx := context.Background()
	c := f.start(t)
	if stopped, found, err := f.checks.Claim(ctx, -time.Second); err != nil || !found || stopped.Attempts != 0 {
		t.Fatalf("Claim() = %+v, %t, %v; want it claimed with no failed attempts", stopped, found, err)
	}
	if again := f.claim(t, c.ID); again.Attempts != 1 {
		t.Errorf("Claim() after the worker stopped counts %d failed attempts, want 1", again.Attempts)
	}
}

func TestPublicationStoreDecide(t *testing.T) {
	t.Parallel()
	f := newPublicationFixture(t)
	ctx := context.Background()
	c := f.start(t)
	findings := f.findings(c.ID)
	f.finish(t, f.claim(t, c.ID), findings...)
	key, token := findings[0], findings[1]
	if _, err := f.checks.Decide(ctx, f.max, key.ID, 7, publication.DecisionFixed); !errors.Is(err, publication.ErrChanged) {
		t.Errorf("Decide() of another version = %v, want %v", err, publication.ErrChanged)
	}
	fixed, err := f.checks.Decide(ctx, f.max, key.ID, 1, publication.DecisionFixed)
	if err != nil || fixed.Decision != publication.DecisionFixed || fixed.DecidedBy != f.max || fixed.DecidedAt.IsZero() || fixed.Version != 2 {
		t.Fatalf("Decide() = %+v, %v; want it fixed by Max", fixed, err)
	}
	if _, err := f.checks.Decide(ctx, f.olivia, token.ID, publication.AnyVersion, publication.DecisionDismissed); err != nil {
		t.Fatal(err)
	}
	if got, err := f.checks.Get(ctx, c.ID); err != nil || got.OpenFindingCount != 0 || !got.Clean() {
		t.Errorf("with both decided, the check is %+v, %v; want it clean", got, err)
	}
	reopened, err := f.checks.Decide(ctx, f.olivia, key.ID, publication.AnyVersion, publication.DecisionOpen)
	if err != nil || reopened.Decision != publication.DecisionOpen || reopened.DecidedBy != uuid.Nil || !reopened.DecidedAt.IsZero() {
		t.Errorf("Decide() back to open = %+v, %v", reopened, err)
	}
	if _, err := f.checks.Decide(ctx, f.olivia, uuid.New(), publication.AnyVersion, publication.DecisionFixed); !errors.Is(err, publication.ErrNotFound) {
		t.Errorf("Decide() of a finding that isn't there = %v, want %v", err, publication.ErrNotFound)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM events WHERE kind = 'publication_finding.decided'"); n != 3 {
		t.Errorf("%d events of decisions, want 3", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM audit_log WHERE table_name = 'publication_findings' AND principal_id IS NOT NULL"); n != 3 {
		t.Errorf("%d audit rows of decisions, want 3", n)
	}
	// A finding outlives its secret, under the name the check found it by.
	if err := f.store.Delete(ctx, f.olivia, f.token.ID, secrets.AnyVersion); err != nil {
		t.Fatal(err)
	}
	if got, err := f.checks.Finding(ctx, token.ID); err != nil || got.SecretID != uuid.Nil || got.SecretName != "token" {
		t.Errorf("after its secret's deletion, the finding is %+v, %v", got, err)
	}
}

func TestPublicationStoreList(t *testing.T) {
	t.Parallel()
	f := newPublicationFixture(t)
	ctx := context.Background()
	var newest []uuid.UUID
	for range 3 {
		c := f.start(t)
		f.finish(t, f.claim(t, c.ID))
		newest = append([]uuid.UUID{c.ID}, newest...)
	}
	for _, tc := range []struct {
		name   string
		before func(list []publication.Check) publication.Cursor
		limit  int
		want   []uuid.UUID
	}{
		{name: "the newest first", limit: 10, want: newest},
		{name: "at most the limit", limit: 2, want: newest[:2]},
		{name: "from before a check", limit: 10, want: newest[2:], before: func(list []publication.Check) publication.Cursor {
			return publication.Cursor{CreatedAt: list[1].CreatedAt, ID: list[1].ID}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var before publication.Cursor
			if tc.before != nil {
				before = tc.before(f.list(t, publication.Cursor{}, 10))
			}
			list := f.list(t, before, tc.limit)
			ids := make([]uuid.UUID, 0, len(list))
			for _, c := range list {
				ids = append(ids, c.ID)
			}
			if !slices.Equal(ids, tc.want) {
				t.Errorf("List() = %v, want %v", ids, tc.want)
			}
		})
	}
	if list, err := f.checks.List(ctx, f.acme.ID, f.secret.ID, publication.Cursor{}, 10); err != nil || len(list) != 0 {
		t.Errorf("List() of another repository = %+v, %v; want none", list, err)
	}
}

// list lists website's checks from before, at most limit, and fails t if it can't.
func (f *publicationFixture) list(t *testing.T, before publication.Cursor, limit int) []publication.Check {
	t.Helper()
	list, err := f.checks.List(context.Background(), f.acme.ID, f.website.ID, before, limit)
	if err != nil {
		t.Fatal(err)
	}
	return list
}

func TestSecretStoreSealedIn(t *testing.T) {
	t.Parallel()
	f := newSecretFixture(t)
	ctx := context.Background()
	npm := f.create(t, uuid.Nil, "npm", "sealed-npm")
	deploy := f.create(t, f.website.ID, "deploy", "sealed-deploy")
	all := map[uuid.UUID]secrets.Received{
		npm.ID:    {Label: secrets.Label{ID: npm.ID, Name: "npm"}, Value: []byte("sealed-npm")},
		deploy.ID: {Label: secrets.Label{ID: deploy.ID, Name: "deploy", Repo: "website"}, Value: []byte("sealed-deploy")},
	}
	size := int64(len("sealed-npm") + len("sealed-deploy"))
	for _, tc := range []struct {
		name     string
		orgID    uuid.UUID
		maxCount int
		maxSize  int64
		want     map[uuid.UUID]secrets.Received
		// wantTooMany is the count and size it answers, reading none, when they are over the bounds.
		wantTooMany *secrets.TooManyError
	}{
		{name: "every secret, its repositories' included", orgID: f.acme.ID, maxCount: 100, maxSize: 1 << 20, want: all},
		{name: "at the bounds exactly", orgID: f.acme.ID, maxCount: 2, maxSize: size, want: all},
		{name: "more secrets than the bound", orgID: f.acme.ID, maxCount: 1, maxSize: size, wantTooMany: &secrets.TooManyError{Count: 2, Size: size}},
		{name: "more bytes than the bound", orgID: f.acme.ID, maxCount: 2, maxSize: size - 1, wantTooMany: &secrets.TooManyError{Count: 2, Size: size}},
		{name: "another organization's", orgID: uuid.New(), maxCount: 0, maxSize: 0, want: map[uuid.UUID]secrets.Received{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, err := f.store.SealedIn(ctx, tc.orgID, tc.maxCount, tc.maxSize)
			if tc.wantTooMany != nil {
				var tooMany *secrets.TooManyError
				if !errors.As(err, &tooMany) || *tooMany != *tc.wantTooMany || got != nil {
					t.Errorf("SealedIn() = %+v, %v; want none, %+v", got, err, tc.wantTooMany)
				}
				return
			}
			byID := map[uuid.UUID]secrets.Received{}
			for _, r := range got {
				byID[r.ID] = r
			}
			if err != nil || len(got) != len(tc.want) || !maps.EqualFunc(byID, tc.want, func(a, b secrets.Received) bool { return a.Label == b.Label && string(a.Value) == string(b.Value) }) {
				t.Errorf("SealedIn() = %+v, %v; want %+v", got, err, tc.want)
			}
		})
	}
}

// TestPublicationStoreRowFindings finishes a check of every source with what it read of the rows and findings in them,
// which name their row by ID and number, and its field, and no SHA.
func TestPublicationStoreRowFindings(t *testing.T) {
	t.Parallel()
	f := newPublicationFixture(t)
	ctx := context.Background()
	c, _, err := f.checks.Create(ctx, f.olivia, publication.Check{ID: uuid.Must(uuid.NewV7()), OrgID: f.acme.ID, RepoID: f.website.ID,
		Sources: publication.RepositorySources})
	if err != nil {
		t.Fatal(err)
	}
	claimed := f.claim(t, c.ID)
	runID, issueID := uuid.New(), uuid.New()
	want := []publication.Finding{
		{ID: uuid.Must(uuid.NewV7()), CheckID: c.ID, Kind: publication.KindSecret, SecretID: f.token.ID, SecretName: "token", Object: publication.ObjectLog,
			ObjectID: runID, ObjectNumber: 12, Path: "build", Line: 40, OccurrenceCount: 3},
		{ID: uuid.Must(uuid.NewV7()), CheckID: c.ID, Kind: publication.KindPattern, Rule: "private-key", Object: publication.ObjectIssue, ObjectID: issueID,
			ObjectNumber: 7, Field: "description", Line: 2, OccurrenceCount: 1},
		{ID: uuid.Must(uuid.NewV7()), CheckID: c.ID, Kind: publication.KindPattern, Rule: "private-key", Object: publication.ObjectRepository, ObjectID: f.website.ID,
			Field: "description", Line: 1, OccurrenceCount: 1},
	}
	counts := publication.RowCounts{AnnotationCount: 1, RunCount: 2, LogCount: 3, SkippedLogCount: 4, IssueCount: 5, LabelCount: 6, CommentCount: 7,
		ReviewCount: 8, DeliveryCount: 9, EnvironmentCount: 10}
	scannedAt := time.Now().Add(-time.Minute).Truncate(time.Microsecond)
	held, err := f.checks.Finish(ctx, claimed, publication.Result{State: publication.StateDone, Refs: map[string]string{}, RowCounts: counts, ScannedAt: scannedAt,
		ReaderVersion: publication.ReaderVersion, Findings: want})
	if err != nil || !held {
		t.Fatalf("Finish() = %t, %v; want the claim held", held, err)
	}
	got, err := f.checks.Get(ctx, c.ID)
	if err != nil || got.RowCounts != counts || !got.ScannedAt.Equal(scannedAt) || got.FindingCount != len(want) {
		t.Fatalf("after its scan, the check is %+v, %v; want counts %+v, scanned at %v", got, err, counts, scannedAt)
	}
	found, err := f.checks.Findings(ctx, c.ID)
	if err != nil || len(found) != len(want) {
		t.Fatalf("Findings() = %+v, %v; want %d", found, err, len(want))
	}
	for i := range want {
		want[i].Version = 1
		if found[i] != want[i] {
			t.Errorf("finding %d = %+v, want %+v", i, found[i], want[i])
		}
	}
}

// TestPublicationFindingsNameTheirObject checks that a finding names an object of the history by its SHA and a row by
// its ID, never both or neither.
func TestPublicationFindingsNameTheirObject(t *testing.T) {
	t.Parallel()
	f := newPublicationFixture(t)
	ctx := context.Background()
	c := f.start(t)
	for _, tc := range []struct {
		name     string
		object   string
		sha      any
		objectID any
		valid    bool
	}{
		{name: "a file by its SHA", object: "file", sha: "b1", valid: true},
		{name: "an issue by its ID", object: "issue", objectID: uuid.New(), valid: true},
		{name: "a file by an ID", object: "file", sha: "b1", objectID: uuid.New()},
		{name: "an issue by a SHA", object: "issue", sha: "b1"},
		{name: "a ref by the SHA it points at", object: "ref", sha: "c3", valid: true},
		{name: "a ref by an ID", object: "ref", objectID: uuid.New()},
		{name: "an archived branch by its ID", object: "branch", objectID: uuid.New(), valid: true},
		{name: "an artifact by its ID", object: "artifact", objectID: uuid.New(), valid: true},
		{name: "an artifact by a SHA", object: "artifact", sha: "b1"},
		{name: "a log by neither", object: "log"},
		{name: "a kind of object there is none of", object: "wiki", objectID: uuid.New()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.pool.Exec(ctx, `INSERT INTO publication_findings (id, check_id, org_id, kind, rule, object_kind, object_sha, object_id, path, line, occurrence_count)
				VALUES ($1, $2, $3, 'pattern', 'private-key', $4, $5, $6, '', 1, 1)`, uuid.Must(uuid.NewV7()), c.ID, f.acme.ID, tc.object, tc.sha, tc.objectID)
			if (err == nil) != tc.valid {
				t.Errorf("inserting it = %v, want it valid: %t", err, tc.valid)
			}
		})
	}
}

// TestPublicationArtifactsMigrationDown checks that rolling migration 00099 back forgets the findings in the objects
// it added, refs, archived branches and artifacts, and keeps the rest, and that migrating up again works.
func TestPublicationArtifactsMigrationDown(t *testing.T) {
	t.Parallel()
	f := newPublicationFixture(t)
	ctx := context.Background()
	c := f.start(t)
	f.finish(t, f.claim(t, c.ID),
		publication.Finding{ID: uuid.Must(uuid.NewV7()), CheckID: c.ID, Kind: publication.KindSecret, SecretID: f.token.ID, SecretName: "token",
			Object: publication.ObjectFile, ObjectSHA: "b1", CommitSHA: "c1", Path: "config.yaml", Line: 3, OccurrenceCount: 1},
		publication.Finding{ID: uuid.Must(uuid.NewV7()), CheckID: c.ID, Kind: publication.KindSecret, SecretID: f.token.ID, SecretName: "token",
			Object: publication.ObjectRef, ObjectSHA: "c3", Line: 1, OccurrenceCount: 2},
		publication.Finding{ID: uuid.Must(uuid.NewV7()), CheckID: c.ID, Kind: publication.KindSecret, SecretID: f.token.ID, SecretName: "token",
			Object: publication.ObjectBranch, ObjectID: uuid.New(), Field: "name", Line: 1, OccurrenceCount: 1},
		publication.Finding{ID: uuid.Must(uuid.NewV7()), CheckID: c.ID, Kind: publication.KindSecret, SecretID: f.token.ID, SecretName: "token",
			Object: publication.ObjectArtifact, ObjectID: uuid.New(), ObjectNumber: 2, Field: "body", Line: 4, OccurrenceCount: 1})
	schema := newSchema(t, f.pool, migrations.FS, migrations.Go...)
	if _, err := schema.provider.DownTo(ctx, 98); err != nil {
		t.Fatalf("rolling 00099 back = %v", err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM publication_findings WHERE check_id = $1 AND object_kind = 'file'", c.ID); n != 1 {
		t.Errorf("%d findings in files kept, want 1", n)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM publication_findings WHERE check_id = $1 AND object_kind <> 'file'", c.ID); n != 0 {
		t.Errorf("%d findings in refs, archived branches and artifacts kept, want none", n)
	}
	if err := schema.Migrate(ctx); err != nil {
		t.Fatalf("migrating up again = %v", err)
	}
	if got, err := f.checks.Findings(ctx, c.ID); err != nil || len(got) != 1 || got[0].Object != publication.ObjectFile {
		t.Errorf("after migrating up again, Findings() = %+v, %v; want the file's", got, err)
	}
	// A check from before read less than a check reads now: migrating up records its scope as changed after it, so that
	// servers of either version find it stale.
	if n := count(t, f.pool, `SELECT count(*) FROM publication_changes ch JOIN publication_checks c ON ch.org_id = c.org_id
		AND ch.repo_id IS NOT DISTINCT FROM c.repo_id WHERE c.id = $1 AND ch.changed_at > c.finished_at`, c.ID); n != 1 {
		t.Errorf("after migrating up again, %d changes to the check's repository after it, want 1", n)
	}
	if got, err := f.checks.Get(ctx, c.ID); err != nil || got.ReaderVersion != 0 || got.Complete() {
		t.Errorf("after migrating up again, Get() = %+v, %v; want it read by no current worker", got, err)
	}
}

// TestPublicationWorkerVersions holds the database to Cobranch's ReaderVersion: a check a current worker scans names the
// sources it read, whatever the server that started it named, and one that a worker from before finishes fails, so
// that neither a server of either version nor a mirror takes it for complete.
func TestPublicationWorkerVersions(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name       string
		finish     func(t *testing.T, f *publicationFixture, claimed publication.Claimed)
		wantState  publication.State
		wantSource []publication.Source
		wantRead   int
	}{
		{name: "a current worker names every source it read", wantState: publication.StateDone,
			wantSource: publication.RepositorySources, wantRead: publication.ReaderVersion,
			finish: func(t *testing.T, f *publicationFixture, claimed publication.Claimed) {
				t.Helper()
				held, err := f.checks.Finish(context.Background(), claimed, publication.Result{State: publication.StateDone, Refs: map[string]string{},
					Sources: publication.RepositorySources, ReaderVersion: publication.ReaderVersion})
				if err != nil || !held {
					t.Fatalf("Finish() = %t, %v; want the claim held", held, err)
				}
			}},
		{name: "a worker from before, which records no version, fails the check", wantState: publication.StateFailed,
			wantSource: []publication.Source{publication.SourceGit},
			finish: func(t *testing.T, f *publicationFixture, claimed publication.Claimed) {
				t.Helper()
				// As the worker of the build before this migration finishes a check: it knows no reader_version.
				if _, err := f.pool.Exec(context.Background(), `UPDATE publication_checks SET state = 'done', lease_until = NULL, finished_at = now()
					WHERE id = $1`, claimed.ID); err != nil {
					t.Fatal(err)
				}
			}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newPublicationFixture(t)
			c := f.start(t)
			tc.finish(t, f, f.claim(t, c.ID))
			got, err := f.checks.Get(context.Background(), c.ID)
			if err != nil || got.State != tc.wantState || !slices.Equal(got.Sources, tc.wantSource) || got.ReaderVersion != tc.wantRead ||
				(got.State == publication.StateFailed) == (got.Reason == "") {
				t.Errorf("Get() = %+v, %v; want %s, naming %v, read at version %d, with a reason only if failed", got, err, tc.wantState,
					tc.wantSource, tc.wantRead)
			}
		})
	}
	t.Run("the database knows the version Cobranch does", func(t *testing.T) {
		t.Parallel()
		f := newPublicationFixture(t)
		if got := count(t, f.pool, "SELECT publication_reader_version()"); got != publication.ReaderVersion {
			t.Errorf("publication_reader_version() = %d, want publication.ReaderVersion, %d: bump both together", got, publication.ReaderVersion)
		}
	})
}
