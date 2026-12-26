package publication_test

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"slices"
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

// records is a repository's rows, which a walk visits in order whatever the sources it is asked for, then fails with
// err, and its runs.
type records struct {
	rows []publication.Row
	runs map[uuid.UUID]publication.Run
	err  error
}

func (r records) Walk(_ context.Context, _, _ uuid.UUID, _ []publication.Source, visit func(publication.Row) error) error {
	for _, row := range r.rows {
		if err := visit(row); err != nil {
			return err
		}
	}
	return r.err
}

func (r records) Runs(context.Context, uuid.UUID, uuid.UUID) (map[uuid.UUID]publication.Run, error) {
	return r.runs, nil
}

// logs are the logs kept of a repository's runs, each as large as its content unless it says otherwise, which a walk
// visits in order, without the content of those larger than it reads, then fails with err.
type logs struct {
	kept []publication.Log
	err  error
}

func (l logs) Walk(_ context.Context, _ uuid.UUID, maxSize int64, visit func(publication.Log) error) error {
	for _, log := range l.kept {
		if log.Size == 0 {
			log.Size = int64(len(log.Content))
		}
		if log.Size > maxSize {
			log.Content = nil
		}
		if err := visit(log); err != nil {
			return err
		}
	}
	return l.err
}

// fakes are what a test's checker reads from.
type fakes struct {
	snap  snapshots
	vals  values
	walk  history
	rows  records
	logs  logs
	files files
}

// files are the bytes of the artifacts that are files, by their objects' keys.
type files map[string]string

func (f files) Open(_ context.Context, key string) (io.ReadCloser, error) {
	content, ok := f[key]
	if !ok {
		return nil, errors.New("no object at " + key)
	}
	return io.NopCloser(strings.NewReader(content)), nil
}

func (f fakes) readers() publication.Readers {
	return publication.Readers{Snapshots: f.snap, History: f.walk, Records: f.rows, Logs: f.logs, Files: f.files, Values: f.vals}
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

// process has a checker over the store scan the repository's one pending check of sources (all a repository's
// without any) once, from what f answers, and answers how it ended.
func process(t *testing.T, attempts int, f fakes, sources ...publication.Source) processed {
	t.Helper()
	orgID, repoID := uuid.New(), uuid.New()
	o := orgstest.NewStore()
	o.Repos[repoID] = orgID
	store := publicationtest.NewStore(o)
	store.Now = time.Now()
	c := store.Add(publication.Check{ID: uuid.New(), OrgID: orgID, RepoID: repoID, State: publication.StatePending, Sources: sources})
	store.Attempts[c.ID] = attempts
	checker := publication.NewChecker(store, f.readers(), publication.DefaultCheckerSettings)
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
		refs         []git.Ref // beside main and v1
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
		{name: "a stored secret in the names of a branch and a tag is one finding for each object they name, at a commit a branch names",
			refs: []git.Ref{{Name: "refs/tags/" + string(token.Value), SHA: "c3"}, {Name: "refs/heads/fix-" + string(token.Value), SHA: "c3"},
				{Name: "refs/heads/" + string(token.Value), SHA: "c2"}, {Name: "refs/tags/v2-" + string(token.Value), SHA: "t2"}},
			wantFindings: []string{"secret token ref @c3 c3 x2", "secret token ref @c2 c2 x1", "secret token ref @t2  x1"}},
		{name: "binary and large files are skipped", wantCounts: [4]int{0, 2, 0, 0}, objects: []publication.Object{
			file("c1", "logo.png", "\x89PNG\x00"+key),
			{Kind: publication.ObjectFile, SHA: "b2", Commit: "c1", Path: "dump.sql", Size: publication.MaxFileSize + 1},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := process(t, 0, fakes{snap: snapshots{refs: append(slices.Clone(refs), tc.refs...)}, vals: values{stored: []secrets.Received{token, short}}, walk: history{objects: tc.objects}})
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
		path := f.Path
		if f.Object == publication.ObjectRef {
			path = "@" + f.ObjectSHA
		}
		findings = append(findings, fmt.Sprintf("%s %s %s %s %s x%d", f.Kind, what, f.Object, path, f.CommitSHA, f.OccurrenceCount))
	}
	if strings.Join(findings, "; ") != strings.Join(wantFindings, "; ") {
		t.Errorf("findings = %q, want %q", findings, wantFindings)
	}
	if c.Clean() != (len(wantFindings) == 0) {
		t.Errorf("clean = %t with %d findings", c.Clean(), len(wantFindings))
	}
}

// rowCase is a scan of a repository's rows: what it reads, of its history, its rows and the logs kept of its runs, and
// what it should count and find.
type rowCase struct {
	name         string
	sources      []publication.Source
	objects      []publication.Object
	rows         []publication.Row
	logs         []publication.Log
	wantCounts   publication.RowCounts
	wantFindings []string
}

// jobRuns are three runs of two jobs: the first and the third of job a, the second of job b.
type jobRuns struct{ jobA, jobB, run1, run2, run3 uuid.UUID }

// listed is the runs by their IDs, as Records lists them.
func (r jobRuns) listed() map[uuid.UUID]publication.Run {
	return map[uuid.UUID]publication.Run{r.run1: {Number: 1, JobID: r.jobA}, r.run2: {Number: 2, JobID: r.jobB}, r.run3: {Number: 3, JobID: r.jobA}}
}

// rowCases are TestProcessScansRows's scans, searching for token among runs.
func rowCases(token secrets.Received, runs jobRuns) []rowCase {
	encoded := base64.StdEncoding.EncodeToString(token.Value)
	key := "AKIA" + strings.Repeat("Q", 16)
	jobA, jobB, run1, run2, run3, gone := runs.jobA, runs.jobB, runs.run1, runs.run2, runs.run3, uuid.New()
	field := func(name, content string) []publication.Field {
		return []publication.Field{{Name: name, Content: []byte(content)}}
	}
	return []rowCase{
		{
			name: "a stored secret in a commit, an issue and a log, each plain and base64-encoded",
			objects: []publication.Object{
				{Kind: publication.ObjectCommit, SHA: "c1", Commit: "c1", Content: []byte("rotate " + string(token.Value))},
				{Kind: publication.ObjectCommit, SHA: "c2", Commit: "c2", Content: []byte("encoded " + encoded)},
			},
			rows: []publication.Row{
				{Kind: publication.ObjectIssue, ID: uuid.New(), Number: 7, Fields: append(field("title", "leaked "+string(token.Value)), field("description", "see "+encoded)...)},
				{Kind: publication.ObjectComment, ID: uuid.New(), Number: 7, Fields: field("body", "my key is "+key)},
			},
			logs: []publication.Log{
				{RunID: run1, Container: "build", Content: []byte("2026-11-29T10:00:00Z export TOKEN=" + string(token.Value))},
				{RunID: run2, Container: "test", Content: []byte("2026-11-29T10:00:00Z " + encoded)},
			},
			wantCounts: publication.RowCounts{IssueCount: 1, CommentCount: 1, LogCount: 2},
			wantFindings: []string{"secret token commit c1 x1", "secret token commit c2 x1", "secret token issue #7 title x1",
				"secret token issue #7 description x1", "pattern aws-access-key-id comment #7 body x1", "secret token log #1 build x1",
				"secret token log #2 test x1"},
		},
		{
			name: "what each run of a job holds is one finding, its oldest run's",
			rows: []publication.Row{
				{Kind: publication.ObjectRun, ID: run3, Number: 3, Group: jobA, Fields: field("definition", "env: "+string(token.Value))},
				{Kind: publication.ObjectRun, ID: run1, Number: 1, Group: jobA, Fields: field("definition", "env: "+string(token.Value))},
				{Kind: publication.ObjectRun, ID: run2, Number: 2, Group: jobB, Fields: field("definition", "env: "+string(token.Value))},
			},
			logs: []publication.Log{
				{RunID: run3, Container: "build", Content: token.Value},
				{RunID: run1, Container: "build", Content: token.Value},
				{RunID: run1, Container: "deploy", Content: token.Value},
			},
			wantCounts: publication.RowCounts{RunCount: 3, LogCount: 3},
			wantFindings: []string{"secret token run #1 definition x2", "secret token run #2 definition x1", "secret token log #1 build x2",
				"secret token log #1 deploy x1"},
		},
		{
			name: "a large log is skipped and counted, and a gone run's isn't read",
			logs: []publication.Log{
				{RunID: run1, Container: "build", Size: publication.MaxFileSize + 1, Content: token.Value},
				{RunID: gone, Container: "build", Content: token.Value},
			},
			wantCounts: publication.RowCounts{SkippedLogCount: 1},
		},
		{
			name:         "a check a server from before started, of the history alone, reads every source too",
			sources:      []publication.Source{publication.SourceGit},
			rows:         []publication.Row{{Kind: publication.ObjectIssue, ID: uuid.New(), Number: 1, Fields: field("title", string(token.Value))}},
			logs:         []publication.Log{{RunID: run1, Container: "build", Content: token.Value}},
			wantCounts:   publication.RowCounts{IssueCount: 1, LogCount: 1},
			wantFindings: []string{"secret token issue #1 title x1", "secret token log #1 build x1"},
		},
	}
}

// artifactCase is TestProcessScansRows's scan of an artifact marked public: its title and summary, and three of its
// versions, two of which hold token.
func artifactCase(token secrets.Received) rowCase {
	artifact := uuid.New()
	field := func(name, content string) []publication.Field {
		return []publication.Field{{Name: name, Content: []byte(content)}}
	}
	return rowCase{
		name: "what many of an artifact's versions hold is one finding, its oldest version's",
		rows: []publication.Row{
			{Kind: publication.ObjectArtifact, ID: artifact, Fields: append(field("title", "notes"), field("summary", "uses "+string(token.Value))...)},
			{Kind: publication.ObjectArtifact, ID: artifact, Number: 3, Group: artifact, Fields: field("body", "env: "+string(token.Value))},
			{Kind: publication.ObjectArtifact, ID: artifact, Number: 2, Group: artifact, Fields: field("body", "env: "+string(token.Value))},
			{Kind: publication.ObjectArtifact, ID: artifact, Number: 1, Group: artifact, Fields: append(field("body", "a draft"), field("note", "by "+string(token.Value))...)},
		},
		wantCounts:   publication.RowCounts{ArtifactCount: 1},
		wantFindings: []string{"secret token artifact #0 summary x1", "secret token artifact #2 body x2", "secret token artifact #1 note x1"},
	}
}

func TestProcessScansRows(t *testing.T) {
	t.Parallel()
	token := secrets.Received{Label: secrets.Label{ID: uuid.New(), Name: "token"}, Value: []byte("correct-horse-" + "battery")}
	runs := jobRuns{jobA: uuid.New(), jobB: uuid.New(), run1: uuid.New(), run2: uuid.New(), run3: uuid.New()}
	for _, tc := range append(rowCases(token, runs), artifactCase(token)) {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := process(t, 0, fakes{vals: values{stored: []secrets.Received{token}}, walk: history{objects: tc.objects},
				rows: records{rows: tc.rows, runs: runs.listed()}, logs: logs{kept: tc.logs}}, tc.sources...)
			if got.check.State != publication.StateDone || got.check.RowCounts != tc.wantCounts || got.check.ScannedAt.IsZero() ||
				got.check.ReaderVersion != publication.ReaderVersion || !got.check.Complete() {
				t.Errorf("check = %+v, want it done, naming every source, scanned by this version's readers, with counts %+v", got.check,
					tc.wantCounts)
			}
			findings := make([]string, 0, len(got.findings))
			for _, f := range got.findings {
				findings = append(findings, rowFinding(f))
			}
			if strings.Join(findings, "; ") != strings.Join(tc.wantFindings, "; ") {
				t.Errorf("findings = %q, want %q", findings, tc.wantFindings)
			}
		})
	}
}

// TestProcessScansFiles checks that an artifact's file is scanned as a written version's body is, and that one no scan
// reads is itself what the check finds.
func TestProcessScansFiles(t *testing.T) {
	t.Parallel()
	token := secrets.Received{Label: secrets.Label{ID: uuid.New(), Name: "token"}, Value: []byte("correct-horse-" + "battery")}
	stored := files{"clean": "it broke\n", "leak": "export TOKEN=" + string(token.Value), "picture": "\x89PNG\x00" + string(token.Value)}
	for _, tc := range []struct {
		name string
		file publication.StoredFile
		want string
	}{
		{name: "text that holds nothing", file: publication.StoredFile{Key: "clean", Size: 9}},
		{name: "text that holds a secret", file: publication.StoredFile{Key: "leak", Size: 40}, want: "secret token artifact #1 body x1"},
		{name: "a picture", file: publication.StoredFile{Key: "picture", Size: 30}, want: "unscanned  artifact #1 body x1"},
		{name: "one too large to read", file: publication.StoredFile{Key: "gone", Size: publication.MaxFileSize + 1}, want: "unscanned  artifact #1 body x1"},
	} {
		id := uuid.New()
		got := process(t, 0, fakes{vals: values{stored: []secrets.Received{token}}, files: stored,
			rows: records{rows: []publication.Row{{Kind: publication.ObjectArtifact, ID: id, Number: 1, Group: id, File: &tc.file}}}})
		var findings []string
		for _, f := range got.findings {
			findings = append(findings, rowFinding(f))
		}
		if got.check.State != publication.StateDone || strings.Join(findings, "; ") != tc.want || got.check.Clean() != (tc.want == "") {
			t.Errorf("%s: check = %+v with %q, want it done with %q", tc.name, got.check, findings, tc.want)
		}
	}
	failed := process(t, 0, fakes{rows: records{rows: []publication.Row{{Kind: publication.ObjectArtifact, ID: uuid.New(), Number: 1,
		File: &publication.StoredFile{Key: "gone", Size: 1}}}}})
	if failed.check.State == publication.StateDone {
		t.Errorf("a check that can't read a file = %+v, want it tried again", failed.check)
	}
}

// rowFinding is what a test says of a finding: its kind, rule or secret, object, place and occurrences, where a place
// is a commit's SHA, or a row's number and where in it, or its field.
func rowFinding(f publication.Finding) string {
	what := f.Rule
	if f.Kind == publication.KindSecret {
		what = f.SecretName
	}
	at := f.ObjectSHA
	if !f.Object.InHistory() {
		at = fmt.Sprintf("#%d %s", f.ObjectNumber, f.Path+f.Field)
	}
	return fmt.Sprintf("%s %s %s %s x%d", f.Kind, what, f.Object, at, f.OccurrenceCount)
}

func TestProcessTruncates(t *testing.T) {
	t.Parallel()
	key := "AKIA" + strings.Repeat("K", 16)
	objects := make([]publication.Object, 0, publication.MaxFindings+5)
	for i := range publication.MaxFindings + 5 {
		objects = append(objects, file("c1", fmt.Sprintf("keys/%d.txt", i), key))
	}
	got := process(t, 0, fakes{walk: history{objects: objects}})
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
		rows      records
		logs      logs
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
		{name: "its rows can't be read", rows: records{err: errGit}, wantState: publication.StatePending, wantWait: settings.Retry},
		{name: "its runs' logs can't be read", logs: logs{err: errGit}, wantState: publication.StatePending, wantWait: settings.Retry},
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
			got := process(t, tc.attempts, fakes{snap: tc.snap, vals: tc.vals, walk: tc.walk, rows: tc.rows, logs: tc.logs})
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
			checker := publication.NewChecker(store, fakes{}.readers(), publication.DefaultCheckerSettings)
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
	checker := publication.NewChecker(store, fakes{walk: history{err: errors.New("walked")}}.readers(), publication.DefaultCheckerSettings)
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
	checker := publication.NewChecker(lostLease{store}, fakes{}.readers(), publication.DefaultCheckerSettings)
	if found, err := checker.Process(context.Background()); !found || err != nil {
		t.Fatalf("Process = %t, %v; want it processed", found, err)
	}
	if got, _ := store.Get(context.Background(), c.ID); got.State != publication.StateScanning {
		t.Errorf("state = %s, want the new claim's scanning kept", got.State)
	}
}

// TestProcessScansAnOrganization checks that a check of an organization's own content reads its rows alone, never a
// repository's history or logs, and that its scan is timed by its claim, as the database times changes.
func TestProcessScansAnOrganization(t *testing.T) {
	t.Parallel()
	token := secrets.Received{Label: secrets.Label{ID: uuid.New(), Name: "token"}, Value: []byte("correct-horse-" + "battery")}
	orgID := uuid.New()
	store := publicationtest.NewStore(orgstest.NewStore())
	store.Now = time.Now().Add(-time.Minute)
	c := store.Add(publication.Check{ID: uuid.New(), OrgID: orgID, State: publication.StatePending})
	read := fakes{vals: values{stored: []secrets.Received{token}}, snap: snapshots{err: errors.New("read a history")},
		rows: records{rows: []publication.Row{{Kind: publication.ObjectOrganization, ID: orgID, Fields: []publication.Field{{Name: "name", Content: []byte("Acme " + string(token.Value))}}}}},
		logs: logs{kept: []publication.Log{{RunID: uuid.New(), Container: "build", Content: token.Value}}}}
	checker := publication.NewChecker(store, read.readers(), publication.DefaultCheckerSettings)
	if found, err := checker.Process(context.Background()); !found || err != nil {
		t.Fatalf("Process = %t, %v; want it processed", found, err)
	}
	got, _ := store.Get(context.Background(), c.ID)
	if got.State != publication.StateDone || !got.ScannedAt.Equal(store.Now) || got.FileCount+got.LogCount+got.SkippedLogCount != 0 {
		t.Errorf("check = %+v, want it done, scanned at its claim, %s, with no file or log read", got, store.Now)
	}
	findings := make([]string, 0, len(store.Found[c.ID]))
	for _, f := range store.Found[c.ID] {
		findings = append(findings, rowFinding(f))
	}
	if want := "secret token organization #0 name x1"; strings.Join(findings, "; ") != want {
		t.Errorf("findings = %q, want %q", findings, want)
	}
}
