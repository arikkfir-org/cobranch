package publication_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/orgs/orgstest"
	"cobranch.dev/internal/services/publication"
	"cobranch.dev/internal/services/publication/publicationtest"
	"cobranch.dev/internal/services/secrets"
)

// snapshots answers every repository's refs as refs, or fails with err.
type snapshots struct {
	refs []git.Ref
	err  error
}

func (s snapshots) Snapshot(context.Context, uuid.UUID) (git.Snapshot, error) {
	return git.Snapshot{Refs: s.refs}, s.err
}

// values answers every organization's stored secrets as stored, but too many when they are more, or hold more, than
// asked for, or fails with err.
type values struct {
	stored []secrets.Received
	err    error
}

func (v values) Values(_ context.Context, _ uuid.UUID, maxCount int, maxSize int64) ([]secrets.Received, error) {
	var size int64
	for _, secret := range v.stored {
		size += int64(len(secret.Value))
	}
	if v.err == nil && (len(v.stored) > maxCount || size > maxSize) {
		return nil, &secrets.TooManyError{Count: len(v.stored), Size: size}
	}
	return v.stored, v.err
}

// history is a repository's history of objects, which a walk visits in order, then fails with err.
type history struct {
	objects []publication.Object
	err     error
}

func (h history) Walk(_ context.Context, _ uuid.UUID, _ git.Snapshot, _ int64, visit func(publication.Object) error) error {
	for _, o := range h.objects {
		if err := visit(o); err != nil {
			return err
		}
	}
	return h.err
}

// file is a version of the file at path, brought in by commit, holding content.
func file(commit, path, content string) publication.Object {
	return publication.Object{Kind: publication.ObjectFile, SHA: uuid.NewString(), Commit: commit, Path: path, Size: int64(len(content)),
		Content: []byte(content)}
}

// processed is how one Process of a check ended: the check, its findings and when it is due again.
type processed struct {
	check    publication.Check
	findings []publication.Finding
	due      time.Time
}

// process has a checker over the store scan the repository's one pending check once, from the given history, and
// answers how it ended.
func process(t *testing.T, attempts int, snap snapshots, vals values, h history) processed {
	t.Helper()
	orgID, repoID := uuid.New(), uuid.New()
	o := orgstest.NewStore()
	o.Repos[repoID] = orgID
	store := publicationtest.NewStore(o)
	store.Now = time.Now()
	c := store.Add(publication.Check{ID: uuid.New(), OrgID: orgID, RepoID: repoID, State: publication.StatePending})
	store.Attempts[c.ID] = attempts
	checker := publication.NewChecker(store, snap, vals, h, publication.DefaultCheckerSettings)
	found, err := checker.Process(context.Background())
	if err != nil || !found {
		t.Fatalf("Process = %t, %v; want the check processed", found, err)
	}
	got, err := store.Get(context.Background(), c.ID)
	if err != nil {
		t.Fatal(err)
	}
	return processed{check: got, findings: store.Found[c.ID], due: store.Due[c.ID]}
}

func TestProcessScans(t *testing.T) {
	t.Parallel()
	key := "-----BEGIN EC " + "PRIVATE KEY-----"
	token := secrets.Received{Label: secrets.Label{ID: uuid.New(), Name: "token"}, Value: []byte("correct-horse-" + "battery")}
	short := secrets.Received{Label: secrets.Label{ID: uuid.New(), Name: "pin"}, Value: []byte("1234")}
	refs := []git.Ref{{Name: "refs/heads/main", SHA: "c3"}, {Name: "refs/tags/v1", SHA: "t1"}}
	for _, tc := range []struct {
		name         string
		objects      []publication.Object
		wantFindings []string
		wantCounts   [4]int // files, skipped files, commits, tags
	}{
		{name: "a clean history", wantCounts: [4]int{1, 0, 1, 1}, objects: []publication.Object{
			file("c1", "README.md", "hello"),
			{Kind: publication.ObjectCommit, SHA: "c1", Commit: "c1", Content: []byte("first")},
			{Kind: publication.ObjectTag, SHA: "t1", Path: "refs/tags/v1", Content: []byte("release")},
		}},
		{name: "a key in two versions of a file is one finding", wantCounts: [4]int{2, 0, 0, 0}, wantFindings: []string{"pattern private-key file id_ec c1 x2"},
			objects: []publication.Object{file("c1", "id_ec", key+"\nA"), file("c2", "id_ec", key+"\nB")}},
		{name: "a stored secret in a file, a commit and a tag", wantCounts: [4]int{1, 0, 1, 1},
			wantFindings: []string{"secret token file .env c1 x1", "secret token commit  c2 x1", "secret token tag refs/tags/v1  x1"},
			objects: []publication.Object{
				file("c1", ".env", "TOKEN="+string(token.Value)),
				{Kind: publication.ObjectCommit, SHA: "c2", Commit: "c2", Content: []byte("rotate " + string(token.Value))},
				{Kind: publication.ObjectTag, SHA: "t1", Path: "refs/tags/v1", Content: []byte("tagged with " + string(token.Value))},
			}},
		{name: "binary and large files are skipped", wantCounts: [4]int{0, 2, 0, 0}, objects: []publication.Object{
			file("c1", "logo.png", "\x89PNG\x00"+key),
			{Kind: publication.ObjectFile, SHA: "b2", Commit: "c1", Path: "dump.sql", Size: publication.MaxFileSize + 1},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := process(t, 0, snapshots{refs: refs}, values{stored: []secrets.Received{token, short}}, history{objects: tc.objects})
			assertScanned(t, got, tc.wantCounts, tc.wantFindings)
		})
	}
}

// assertScanned fails t unless the scan got ended done with the snapshot's refs, searching for one stored secret and
// leaving out a short one, with wantCounts of files, skipped files, commits and tags, and wantFindings, each its kind,
// rule or secret, object, path, commit and occurrences; clean when it found nothing.
func assertScanned(t *testing.T, got processed, wantCounts [4]int, wantFindings []string) {
	t.Helper()
	c := got.check
	if c.State != publication.StateDone || c.Reason != "" || c.SearchedSecretCount != 1 || c.UnsearchedSecretCount != 1 || c.Truncated {
		t.Errorf("check = %+v, want it done, searching for one secret and not the short one", c)
	}
	if counts := [4]int{c.FileCount, c.SkippedFileCount, c.CommitCount, c.TagCount}; counts != wantCounts {
		t.Errorf("counts = %v, want %v", counts, wantCounts)
	}
	if c.Refs["refs/heads/main"] != "c3" || c.Refs["refs/tags/v1"] != "t1" {
		t.Errorf("refs = %v, want the snapshot's", c.Refs)
	}
	findings := make([]string, 0, len(got.findings))
	for _, f := range got.findings {
		what := f.Rule
		if f.Kind == publication.KindSecret {
			what = f.SecretName
		}
		findings = append(findings, fmt.Sprintf("%s %s %s %s %s x%d", f.Kind, what, f.Object, f.Path, f.CommitSHA, f.OccurrenceCount))
	}
	if strings.Join(findings, "; ") != strings.Join(wantFindings, "; ") {
		t.Errorf("findings = %q, want %q", findings, wantFindings)
	}
	if c.Clean() != (len(wantFindings) == 0) {
		t.Errorf("clean = %t with %d findings", c.Clean(), len(wantFindings))
	}
}

func TestProcessTruncates(t *testing.T) {
	t.Parallel()
	key := "AKIA" + strings.Repeat("K", 16)
	objects := make([]publication.Object, 0, publication.MaxFindings+5)
	for i := range publication.MaxFindings + 5 {
		objects = append(objects, file("c1", fmt.Sprintf("keys/%d.txt", i), key))
	}
	got := process(t, 0, snapshots{}, values{}, history{objects: objects})
	if !got.check.Truncated || len(got.findings) != publication.MaxFindings || got.check.Clean() {
		t.Errorf("check = %+v with %d findings, want %d findings, truncated, not clean", got.check, len(got.findings), publication.MaxFindings)
	}
}

func TestProcessFails(t *testing.T) {
	t.Parallel()
	errGit := errors.New("the bucket is gone")
	settings := publication.DefaultCheckerSettings
	for _, tc := range []struct {
		name      string
		attempts  int
		snap      snapshots
		vals      values
		walk      history
		wantState publication.State
		wantWait  time.Duration
		// wantReason is what the check's reason says, among the rest.
		wantReason string
	}{
		{name: "the history fails: tried again", walk: history{err: errGit}, wantState: publication.StatePending, wantWait: settings.Retry},
		{name: "the second attempt waits twice as long", attempts: 1, walk: history{err: errGit}, wantState: publication.StatePending,
			wantWait: 2 * settings.Retry},
		{name: "the last attempt fails the check", attempts: settings.Attempts - 1, walk: history{err: errGit}, wantState: publication.StateFailed},
		{name: "the repository can't be read", snap: snapshots{err: errGit}, wantState: publication.StatePending, wantWait: settings.Retry},
		{name: "the secrets can't be opened", vals: values{err: errGit}, wantState: publication.StatePending, wantWait: settings.Retry},
		{name: "the installation has no secrets key: no use trying again", vals: values{err: fmt.Errorf("opening: %w", secrets.ErrNoSecretsKey)},
			wantState: publication.StateFailed},
		{name: "a commit too large to read: no use trying again",
			walk:      history{err: fmt.Errorf("walking: %w", &publication.TooLargeError{Object: "commit 1a2b3c", Size: publication.MaxMessageSize + 1})},
			wantState: publication.StateFailed},
		{name: "secrets that hold too much to search for: no use trying again", vals: values{stored: largeSecrets(publication.MaxSecretsSize + 1)},
			wantState: publication.StateFailed, wantReason: "65 secrets hold 4.0 MiB"},
		{name: "too many secrets to search for: no use trying again", vals: values{stored: make([]secrets.Received, publication.MaxSecretCount+1)},
			wantState: publication.StateFailed, wantReason: "10001 secrets hold 0.0 MiB"},
		{name: "every attempt stopped before its scan ended: failed, not scanned again", attempts: settings.Attempts, wantState: publication.StateFailed},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			before := time.Now()
			got := process(t, tc.attempts, tc.snap, tc.vals, tc.walk)
			after := time.Now()
			if got.check.State != tc.wantState || !strings.Contains(got.check.Reason, tc.wantReason) || got.check.Reason == "" || len(got.findings) != 0 {
				t.Errorf("check = %+v, want it %s with a reason that says %q, and no findings", got.check, tc.wantState, tc.wantReason)
			}
			switch {
			case tc.wantState == publication.StatePending && (got.due.Before(before.Add(tc.wantWait)) || got.due.After(after.Add(tc.wantWait))):
				t.Errorf("due %s, want %s after the attempt", got.due, tc.wantWait)
			case tc.wantState == publication.StateFailed && (!got.due.IsZero() || got.check.FinishedAt.IsZero()):
				t.Errorf("a failed check is due %s, finished %s; want it due never, finished", got.due, got.check.FinishedAt)
			}
		})
	}
}

// largeSecrets are stored secrets whose values hold size bytes together, each different and at most 64 KiB.
func largeSecrets(size int) []secrets.Received {
	var out []secrets.Received
	for i := 0; size > 0; i++ {
		n := min(size, secrets.MaxValueLength)
		value := bytes.Repeat([]byte{byte('a' + i%26), byte('A' + i/26%26)}, n/2+1)[:n]
		out = append(out, secrets.Received{Label: secrets.Label{ID: uuid.New(), Name: fmt.Sprintf("secret-%d", i)}, Value: value})
		size -= n
	}
	return out
}

func TestProcessClaims(t *testing.T) {
	t.Parallel()
	errDB := errors.New("the database is gone")
	for _, tc := range []struct {
		name      string
		prepare   func(s *publicationtest.Store, c publication.Check)
		wantFound bool
		wantErr   error
	}{
		{name: "nothing is due", prepare: func(s *publicationtest.Store, c publication.Check) { s.Due[c.ID] = s.Now.Add(time.Hour) }},
		{name: "another worker holds it", prepare: func(s *publicationtest.Store, c publication.Check) { s.Leases[c.ID] = s.Now.Add(time.Minute) }},
		{name: "the database fails", prepare: func(s *publicationtest.Store, _ publication.Check) { s.Fail = errDB }, wantErr: errDB},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			o := orgstest.NewStore()
			store := publicationtest.NewStore(o)
			c := store.Add(publication.Check{ID: uuid.New(), OrgID: uuid.New(), RepoID: uuid.New(), State: publication.StatePending})
			tc.prepare(store, c)
			checker := publication.NewChecker(store, snapshots{}, values{}, history{}, publication.DefaultCheckerSettings)
			found, err := checker.Process(context.Background())
			if found != tc.wantFound || !errors.Is(err, tc.wantErr) {
				t.Errorf("Process = %t, %v; want %t, %v", found, err, tc.wantFound, tc.wantErr)
			}
		})
	}
}

// lostLease is a store whose claims end while their checks are scanned, as when a worker stalls past its lease and
// another claims the check.
type lostLease struct {
	*publicationtest.Store
}

func (s lostLease) Claim(ctx context.Context, lease time.Duration) (publication.Claimed, bool, error) {
	c, found, err := s.Store.Claim(ctx, lease)
	if err != nil {
		return publication.Claimed{}, false, fmt.Errorf("claiming a check: %w", err)
	}
	c.LeaseUntil = c.LeaseUntil.Add(-time.Second)
	return c, found, nil
}

// TestProcessCountsAStoppedScan claims a check whose worker stopped while it scanned, as one that ran out of memory
// on what it read would, after as many attempts as a check gets: the check fails rather than stop the worker again.
func TestProcessCountsAStoppedScan(t *testing.T) {
	t.Parallel()
	o := orgstest.NewStore()
	store := publicationtest.NewStore(o)
	store.Now = time.Now()
	c := store.Add(publication.Check{ID: uuid.New(), OrgID: uuid.New(), RepoID: uuid.New(), State: publication.StateScanning})
	store.Due[c.ID], store.Leases[c.ID], store.Attempts[c.ID] = store.Now.Add(-time.Hour), store.Now.Add(-time.Minute), publication.DefaultCheckerSettings.Attempts-1
	checker := publication.NewChecker(store, snapshots{}, values{}, history{err: errors.New("walked")}, publication.DefaultCheckerSettings)
	if found, err := checker.Process(context.Background()); !found || err != nil {
		t.Fatalf("Process = %t, %v; want it processed", found, err)
	}
	got, _ := store.Get(context.Background(), c.ID)
	if got.State != publication.StateFailed || !strings.Contains(got.Reason, "stopped before the scan ended") {
		t.Errorf("check = %+v, want it failed for its stopped scans, not scanned again", got)
	}
}

func TestProcessLosesItsLease(t *testing.T) {
	t.Parallel()
	o := orgstest.NewStore()
	store := publicationtest.NewStore(o)
	c := store.Add(publication.Check{ID: uuid.New(), OrgID: uuid.New(), RepoID: uuid.New(), State: publication.StatePending})
	checker := publication.NewChecker(lostLease{store}, snapshots{}, values{}, history{}, publication.DefaultCheckerSettings)
	if found, err := checker.Process(context.Background()); !found || err != nil {
		t.Fatalf("Process = %t, %v; want it processed", found, err)
	}
	if got, _ := store.Get(context.Background(), c.ID); got.State != publication.StateScanning {
		t.Errorf("state = %s, want the new claim's scanning kept", got.State)
	}
}
