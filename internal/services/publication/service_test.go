package publication_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/live/livetest"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/orgs/orgstest"
	"cobranch.dev/internal/services/publication"
	"cobranch.dev/internal/services/publication/publicationtest"
)

// fixture is Acme, with Olivia its Owner, Max a Member who maintains website, Gwen a Guest who reads website, and
// Nia, who belongs nowhere. Website has a finished check, scanned, with two findings nobody decided; Acme's other
// repository, docs, a check of its own.
type fixture struct {
	store               *publicationtest.Store
	service             *publication.Service
	acme, website, docs uuid.UUID
	olivia, max         publication.Viewer
	gwen, nia           publication.Viewer
	scanned, docsCheck  publication.Check
	key, token          publication.Finding
}

func user(name string) publication.Viewer {
	return publication.Viewer{Principal: auth.Principal{ID: uuid.New(), Kind: auth.KindUser, DisplayName: name}}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	o := orgstest.NewStore()
	s := publicationtest.NewStore(o)
	f := &fixture{store: s, service: publication.NewService(s, auth.NewAuthorizer(o)), acme: uuid.New(), website: uuid.New(), docs: uuid.New()}
	f.olivia, f.max, f.gwen, f.nia = user("Olivia"), user("Max"), user("Gwen"), user("Nia")
	for _, v := range []publication.Viewer{f.olivia, f.max, f.gwen, f.nia} {
		o.AddUser(v.ID, v.DisplayName)
	}
	o.Orgs[f.acme] = orgs.Organization{ID: f.acme, Slug: "acme"}
	o.Repos[f.website], o.Repos[f.docs] = f.acme, f.acme
	o.AddMember(f.acme, f.olivia.ID, auth.RoleOwner)
	o.AddMember(f.acme, f.max.ID, auth.RoleMember)
	o.AddMember(f.acme, f.gwen.ID, auth.RoleGuest)
	o.Grant(f.max.ID, auth.RoleMaintainer, auth.ScopeRepository, f.website)
	o.Grant(f.gwen.ID, auth.RoleReader, auth.ScopeRepository, f.website)
	f.key = publication.Finding{ID: uuid.New(), Kind: publication.KindPattern, Rule: "private-key", Object: publication.ObjectFile, Path: "id_rsa", Line: 1,
		OccurrenceCount: 1}
	f.token = publication.Finding{ID: uuid.New(), Kind: publication.KindSecret, SecretID: uuid.New(), SecretName: "token", Object: publication.ObjectCommit,
		Line: 3, OccurrenceCount: 1}
	f.scanned = s.Add(publication.Check{ID: uuid.New(), OrgID: f.acme, RepoID: f.website, State: publication.StateDone,
		CreatedAt: s.Now.Add(-time.Hour)}, f.key, f.token)
	f.key, f.token = s.Found[f.scanned.ID][0], s.Found[f.scanned.ID][1]
	f.docsCheck = s.Add(publication.Check{ID: uuid.New(), OrgID: f.acme, RepoID: f.docs, State: publication.StateDone})
	return f
}

func TestStart(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name        string
		viewer      func(f *fixture) publication.Viewer
		repo        func(f *fixture) uuid.UUID
		unfinished  bool
		wantErr     error
		wantStarted bool
	}{
		{name: "the Owner starts one", viewer: func(f *fixture) publication.Viewer { return f.olivia }, wantStarted: true},
		{name: "a Maintainer starts one", viewer: func(f *fixture) publication.Viewer { return f.max }, wantStarted: true},
		{name: "an unfinished check answers instead", viewer: func(f *fixture) publication.Viewer { return f.max }, unfinished: true},
		{name: "a reader may not", viewer: func(f *fixture) publication.Viewer { return f.gwen }, wantErr: auth.ErrForbidden},
		{name: "an outsider finds no repository", viewer: func(f *fixture) publication.Viewer { return f.nia }, wantErr: publication.ErrNotFound},
		{name: "a repository of no organization", viewer: func(f *fixture) publication.Viewer { return f.olivia },
			repo: func(*fixture) uuid.UUID { return uuid.New() }, wantErr: publication.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			repo := f.website
			if tc.repo != nil {
				repo = tc.repo(f)
			}
			var pending publication.Check
			if tc.unfinished {
				pending = f.store.Add(publication.Check{ID: uuid.New(), OrgID: f.acme, RepoID: f.website, State: publication.StateScanning})
			}
			v := tc.viewer(f)
			c, started, err := f.service.Start(context.Background(), v, f.acme, repo)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Start = %v, want %v", err, tc.wantErr)
			}
			if err == nil {
				assertStarted(t, v, c, started, tc.wantStarted, pending)
			}
		})
	}
}

// assertStarted fails t unless Start answered a new pending check of everything the repository publishes by v when
// wantStarted, or the unfinished check pending otherwise.
func assertStarted(t *testing.T, v publication.Viewer, c publication.Check, started, wantStarted bool, pending publication.Check) {
	t.Helper()
	if started != wantStarted {
		t.Errorf("started = %t, want %t", started, wantStarted)
	}
	switch {
	case !wantStarted && c.ID != pending.ID:
		t.Errorf("Start answered %s, want the unfinished %s", c.ID, pending.ID)
	case wantStarted && (c.State != publication.StatePending || c.CreatedBy != v.ID || !slices.Equal(c.Sources, publication.RepositorySources)):
		t.Errorf("Start = %+v, want a pending check of everything the repository publishes by %s", c, v.DisplayName)
	}
}

func TestBegin(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	mirror := uuid.New()
	c, started, err := f.service.Begin(context.Background(), mirror, f.acme, f.website)
	if err != nil || !started || c.CreatedBy != mirror {
		t.Fatalf("Begin = %+v, %t, %v; want a check the mirror started", c, started, err)
	}
	f.store.Fail = errors.New("the database is gone")
	if _, _, err := f.service.Begin(context.Background(), mirror, f.acme, f.docs); !errors.Is(err, f.store.Fail) {
		t.Errorf("Begin with no database = %v, want %v", err, f.store.Fail)
	}
}

func TestList(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	var newest []uuid.UUID
	for i := range 3 {
		c := f.store.Add(publication.Check{ID: uuid.New(), OrgID: f.acme, RepoID: f.website, State: publication.StateFailed,
			CreatedAt: f.store.Now.Add(time.Duration(i) * time.Minute)})
		newest = append([]uuid.UUID{c.ID}, newest...)
	}
	all := append(newest, f.scanned.ID)
	for _, tc := range []struct {
		name     string
		viewer   publication.Viewer
		limit    int
		pages    int
		wantErr  error
		wantCode string
	}{
		{name: "every check on one page", viewer: f.max, pages: 1},
		{name: "two a page", viewer: f.olivia, limit: 2, pages: 2},
		{name: "a limit over the most", viewer: f.olivia, limit: publication.MaxPage + 1, wantCode: "limit.invalid"},
		{name: "a negative limit", viewer: f.olivia, limit: -1, wantCode: "limit.invalid"},
		{name: "a reader may not", viewer: f.gwen, wantErr: auth.ErrForbidden},
		{name: "an outsider finds no repository", viewer: f.nia, wantErr: publication.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, pages, err := listAll(f, tc.viewer, tc.limit)
			if !failedAs(t, "List", err, tc.wantErr, tc.wantCode) {
				return
			}
			if pages != tc.pages || !slices.Equal(got, all) {
				t.Errorf("listed %v in %d pages, want %v in %d", got, pages, all, tc.pages)
			}
		})
	}
}

// listAll lists website's checks as v, limit a page, following each page's cursor to the last, and answers their IDs
// and how many pages held them, or the first error.
func listAll(f *fixture, v publication.Viewer, limit int) ([]uuid.UUID, int, error) {
	var got []uuid.UUID
	var before publication.Cursor
	for pages := 1; ; pages++ {
		page, err := f.service.List(context.Background(), v, f.acme, f.website, before, limit)
		if err != nil {
			return nil, pages, fmt.Errorf("listing page %d: %w", pages, err)
		}
		for _, c := range page.Checks {
			got = append(got, c.ID)
		}
		if page.Next == (publication.Cursor{}) {
			return got, pages, nil
		}
		before = page.Next
	}
}

// failedAs fails t unless err is wantErr, or a validation error of wantCode when that is set, and reports whether the
// operation succeeded, so that its answer is worth checking.
func failedAs(t *testing.T, operation string, err, wantErr error, wantCode string) bool {
	t.Helper()
	var verr *orgs.ValidationError
	switch {
	case wantCode != "":
		if !errors.As(err, &verr) || verr.Code != wantCode {
			t.Errorf("%s = %v, want %s", operation, err, wantCode)
		}
		return false
	case !errors.Is(err, wantErr):
		t.Errorf("%s = %v, want %v", operation, err, wantErr)
		return false
	}
	return err == nil
}

func TestGet(t *testing.T) {
	t.Parallel()
	f := newFixture(t)
	for _, tc := range []struct {
		name    string
		viewer  publication.Viewer
		repo    uuid.UUID
		id      uuid.UUID
		wantErr error
	}{
		{name: "a Maintainer reads the report", viewer: f.max, repo: f.website, id: f.scanned.ID},
		{name: "another repository's check", viewer: f.olivia, repo: f.website, id: f.docsCheck.ID, wantErr: publication.ErrNotFound},
		{name: "a check that isn't there", viewer: f.olivia, repo: f.website, id: uuid.New(), wantErr: publication.ErrNotFound},
		{name: "a reader may not", viewer: f.gwen, repo: f.website, id: f.scanned.ID, wantErr: auth.ErrForbidden},
		{name: "an outsider finds no repository", viewer: f.nia, repo: f.website, id: f.scanned.ID, wantErr: publication.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := f.service.Get(context.Background(), tc.viewer, f.acme, tc.repo, tc.id)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Get = %v, want %v", err, tc.wantErr)
			}
			if err != nil {
				return
			}
			if len(r.Findings) != 2 || r.FindingCount != 2 || r.OpenFindingCount != 2 || r.Clean() {
				t.Errorf("Get = %+v, want the two open findings, not clean", r)
			}
		})
	}
}

// decideCase is a series of decisions on website's check's findings, by Max unless viewer names another, of its key
// and its token in turn unless finding names another, at any version unless version names one, and how it ends.
type decideCase struct {
	name      string
	viewer    func(f *fixture) publication.Viewer
	check     func(f *fixture) uuid.UUID
	finding   func(f *fixture) uuid.UUID
	version   int64
	decisions []publication.Decision
	wantErr   error
	wantCode  string
	wantClean bool
}

// run makes the case's decisions on a fixture of its own, and checks how they end.
func (tc decideCase) run(t *testing.T) {
	t.Helper()
	f := newFixture(t)
	v, checkID, version := f.max, f.scanned.ID, tc.version
	if tc.viewer != nil {
		v = tc.viewer(f)
	}
	if tc.check != nil {
		checkID = tc.check(f)
	}
	if version == 0 {
		version = publication.AnyVersion
	}
	ids := []uuid.UUID{f.key.ID, f.token.ID}
	if tc.finding != nil {
		ids = []uuid.UUID{tc.finding(f)}
	}
	for i, d := range tc.decisions {
		decided, err := f.service.Decide(context.Background(), v, f.acme, f.website, checkID, ids[i%len(ids)], version, d)
		if !failedAs(t, "Decide", err, tc.wantErr, tc.wantCode) {
			return
		}
		if decided.Decision != d || (d == publication.DecisionOpen) != (decided.DecidedBy == uuid.Nil) {
			t.Errorf("Decide(%q) = %+v, want it decided by %s", d, decided, v.DisplayName)
		}
	}
	r, err := f.service.Get(context.Background(), f.olivia, f.acme, f.website, f.scanned.ID)
	if err != nil {
		t.Fatal(err)
	}
	if r.Clean() != tc.wantClean {
		t.Errorf("clean = %t after %v, want %t", r.Clean(), tc.decisions, tc.wantClean)
	}
}

func TestDecide(t *testing.T) {
	t.Parallel()
	for _, tc := range []decideCase{
		{name: "both fixed or dismissed makes it clean", decisions: []publication.Decision{publication.DecisionFixed, publication.DecisionDismissed},
			wantClean: true},
		{name: "a decision taken back opens it again", decisions: []publication.Decision{publication.DecisionFixed, publication.DecisionDismissed,
			publication.DecisionOpen}},
		{name: "a stale version", version: 7, decisions: []publication.Decision{publication.DecisionFixed}, wantErr: publication.ErrChanged},
		{name: "an unknown decision", decisions: []publication.Decision{"ignored"}, wantCode: "finding.decision_invalid"},
		{name: "a finding of another check", check: func(f *fixture) uuid.UUID { return f.docsCheck.ID },
			decisions: []publication.Decision{publication.DecisionFixed}, wantErr: publication.ErrNotFound},
		{name: "a finding that isn't there", finding: func(*fixture) uuid.UUID { return uuid.New() },
			decisions: []publication.Decision{publication.DecisionFixed}, wantErr: publication.ErrNotFound},
		{name: "a reader may not", viewer: func(f *fixture) publication.Viewer { return f.gwen },
			decisions: []publication.Decision{publication.DecisionFixed}, wantErr: auth.ErrForbidden},
		{name: "an outsider finds no repository", viewer: func(f *fixture) publication.Viewer { return f.nia },
			decisions: []publication.Decision{publication.DecisionFixed}, wantErr: publication.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			tc.run(t)
		})
	}
}

func TestClean(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name  string
		check publication.Check
		want  bool
	}{
		{name: "done with every finding decided", check: publication.Check{State: publication.StateDone, FindingCount: 2}, want: true},
		{name: "done with nothing found", check: publication.Check{State: publication.StateDone}, want: true},
		{name: "a finding nobody decided", check: publication.Check{State: publication.StateDone, FindingCount: 2, OpenFindingCount: 1}},
		{name: "more findings than it recorded", check: publication.Check{State: publication.StateDone, Truncated: true}},
		{name: "still scanning", check: publication.Check{State: publication.StateScanning}},
		{name: "failed", check: publication.Check{State: publication.StateFailed}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := tc.check.Clean(); got != tc.want {
				t.Errorf("Clean = %t, want %t", got, tc.want)
			}
		})
	}
}

func TestFollow(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newFixture(t)
	notifier := &livetest.Notifier{}
	f.service.WithNotifier(notifier)
	if _, err := f.service.Follow(ctx, f.nia, f.acme, f.website, f.scanned.ID); !errors.Is(err, publication.ErrNotFound) {
		t.Errorf("an outsider follows it: %v, want %v", err, publication.ErrNotFound)
	}
	reports, err := f.service.Follow(ctx, f.max, f.acme, f.website, f.scanned.ID)
	if err != nil {
		t.Fatal(err)
	}
	next := func() publication.Report {
		t.Helper()
		select {
		case r, ok := <-reports:
			if !ok {
				t.Fatal("the follower stopped")
			}
			return r
		case <-time.After(5 * time.Second):
			t.Fatal("the follower sent nothing")
			return publication.Report{}
		}
	}
	if first := next(); first.OpenFindingCount != 2 {
		t.Errorf("first = %+v, want two open findings", first)
	}
	if _, err := f.service.Decide(ctx, f.olivia, f.acme, f.website, f.scanned.ID, f.key.ID, publication.AnyVersion, publication.DecisionFixed); err != nil {
		t.Fatal(err)
	}
	notifier.Wake(f.acme)
	if after := next(); after.OpenFindingCount != 1 || after.Findings[0].Decision != publication.DecisionFixed {
		t.Errorf("after a decision elsewhere = %+v, want one open finding", after)
	}
}

// TestFollowList checks that a follower of the checks reads them at once and again once one is started, newest first,
// and that one who may not read them follows none.
func TestFollowList(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := newFixture(t)
	notifier := &livetest.Notifier{}
	f.service.WithNotifier(notifier)
	if _, err := f.service.FollowList(ctx, f.nia, f.acme, f.website, publication.Cursor{}, 1); !errors.Is(err, publication.ErrNotFound) {
		t.Errorf("an outsider follows them: %v, want %v", err, publication.ErrNotFound)
	}
	pages, err := f.service.FollowList(ctx, f.olivia, f.acme, f.website, publication.Cursor{}, 1)
	if err != nil {
		t.Fatal(err)
	}
	next := func() publication.Page {
		t.Helper()
		select {
		case page, ok := <-pages:
			if !ok {
				t.Fatal("the follower stopped")
			}
			return page
		case <-time.After(5 * time.Second):
			t.Fatal("the follower sent nothing")
			return publication.Page{}
		}
	}
	if first := next(); len(first.Checks) != 1 || first.Checks[0].ID != f.scanned.ID {
		t.Errorf("first = %+v, want the scanned check", first)
	}
	started, _, err := f.service.Start(ctx, f.olivia, f.acme, f.website)
	if err != nil {
		t.Fatal(err)
	}
	notifier.Wake(f.acme)
	if after := next(); len(after.Checks) != 1 || after.Checks[0].ID != started.ID || after.Next == (publication.Cursor{}) {
		t.Errorf("after a check started = %+v, want it first, and a page after", after)
	}
}

// TestOrganizationChecks checks that a check of an organization's own content takes org.manage, reads what the
// organization says of itself, and lists apart from its repositories' checks.
func TestOrganizationChecks(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name     string
		viewer   func(f *fixture) publication.Viewer
		otherOrg bool
		wantErr  error
	}{
		{name: "the Owner starts one", viewer: func(f *fixture) publication.Viewer { return f.olivia }},
		{name: "a Member, who reads the organization, may not", viewer: func(f *fixture) publication.Viewer { return f.max }, wantErr: auth.ErrForbidden},
		{name: "an outsider finds no organization", viewer: func(f *fixture) publication.Viewer { return f.nia }, wantErr: publication.ErrNotFound},
		{name: "an organization that isn't there", viewer: func(f *fixture) publication.Viewer { return f.olivia }, otherOrg: true,
			wantErr: publication.ErrNotFound},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			org := f.acme
			if tc.otherOrg {
				org = uuid.New()
			}
			ctx := context.Background()
			c, started, err := f.service.Start(ctx, tc.viewer(f), org, uuid.Nil)
			if !errors.Is(err, tc.wantErr) {
				t.Fatalf("Start = %v, want %v", err, tc.wantErr)
			}
			if err == nil {
				if !started {
					t.Errorf("Start = %+v, want a new check", c)
				}
				wantOrganizationCheck(ctx, t, f, c)
			}
		})
	}
}

// wantOrganizationCheck fails t unless c is a check of Acme's own content, listed as Acme's and not as website's.
func wantOrganizationCheck(ctx context.Context, t *testing.T, f *fixture, c publication.Check) {
	t.Helper()
	if c.RepoID != uuid.Nil || !slices.Equal(c.Sources, publication.OrganizationSources) {
		t.Errorf("Start = %+v; want a check of the organization's own content", c)
	}
	own, err := f.service.List(ctx, f.olivia, f.acme, uuid.Nil, publication.Cursor{}, 0)
	if err != nil || len(own.Checks) != 1 || own.Checks[0].ID != c.ID {
		t.Errorf("List of the organization's = %+v, %v; want %s alone", own, err, c.ID)
	}
	website, err := f.service.List(ctx, f.olivia, f.acme, f.website, publication.Cursor{}, 0)
	if err != nil || slices.ContainsFunc(website.Checks, func(w publication.Check) bool { return w.ID == c.ID }) {
		t.Errorf("List of website's = %+v, %v; want none of the organization's", website, err)
	}
	if _, err := f.service.Get(ctx, f.olivia, f.acme, f.website, c.ID); !errors.Is(err, publication.ErrNotFound) {
		t.Errorf("Get as website's = %v, want %v", err, publication.ErrNotFound)
	}
}

// TestCleared checks that only a newest check that is clean and current lets an organization or a repository be made
// public, and that the refusal says why.
func TestCleared(t *testing.T) {
	t.Parallel()
	scanned := time.Date(2026, 11, 28, 8, 0, 0, 0, time.UTC)
	done := publication.Check{State: publication.StateDone, ScannedAt: scanned, ReaderVersion: publication.ReaderVersion}
	open := publication.Finding{ID: uuid.New(), Kind: publication.KindPattern, Rule: "private-key", Object: publication.ObjectFile, Path: "id_rsa"}
	dismissed := open
	dismissed.ID, dismissed.Decision = uuid.New(), publication.DecisionDismissed
	with := func(c publication.Check, change func(*publication.Check)) publication.Check {
		change(&c)
		return c
	}
	for _, tc := range []struct {
		name   string
		org    bool
		checks []checked // oldest first
		want   string    // what the refusal says; empty when it clears
	}{
		{name: "clean and current", checks: []checked{{check: done}}},
		{name: "every finding decided", checks: []checked{{check: done, findings: []publication.Finding{dismissed}}}},
		{name: "the newest clean one clears an older one's findings", checks: []checked{{check: done, findings: []publication.Finding{open}}, {check: done}}},
		{name: "nothing was checked", want: "nothing was checked yet"},
		{name: "a check that runs", checks: []checked{{check: done}, {check: publication.Check{State: publication.StateScanning}}}, want: "still running"},
		{name: "a check that failed", checks: []checked{{check: done}, {check: publication.Check{State: publication.StateFailed}}}, want: "failed"},
		{name: "more findings than it records", checks: []checked{{check: with(done, func(c *publication.Check) { c.Truncated = true })}},
			want: "more than the 1000 findings"},
		{name: "a finding nobody decided", checks: []checked{{check: done, findings: []publication.Finding{open, dismissed}}},
			want: "1 of the newest check's findings are neither fixed nor dismissed"},
		{name: "a check from before scans were timed", checks: []checked{{check: publication.Check{State: publication.StateDone}}}, want: "only part"},
		{name: "a check a worker from before scanned", checks: []checked{{check: with(done, func(c *publication.Check) { c.ReaderVersion = 0 })}},
			want: "only part"},
		{name: "a check of the history alone", checks: []checked{{check: with(done, func(c *publication.Check) { c.Sources = []publication.Source{publication.SourceGit} })}},
			want: "only part"},
		{name: "a stale check", checks: []checked{{check: with(done, func(c *publication.Check) { c.Stale = true })}}, want: "changed after it read it"},
		{name: "the organization's own", org: true, checks: []checked{{check: done}}},
		{name: "a repository's check doesn't clear its organization", org: true, want: "nothing was checked yet"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t)
			checkedRepo := addChecked(f, tc.org, done, tc.checks)
			err := f.service.Cleared(context.Background(), f.acme, checkedRepo)
			switch {
			case tc.want == "" && err != nil:
				t.Errorf("Cleared = %v, want it cleared", err)
			case tc.want != "" && (!errors.Is(err, publication.ErrNotCleared) || !strings.Contains(err.Error(), tc.want)):
				t.Errorf("Cleared = %v, want %v saying %q", err, publication.ErrNotCleared, tc.want)
			}
		})
	}
}

// checked is a check TestCleared adds, with its findings.
type checked struct {
	check    publication.Check
	findings []publication.Finding
}

// addChecked adds checks, oldest first, to f's store for a new repository of acme, or for acme's own content when org
// is set, beside a clean check of that repository, and returns the scope's repository ID: uuid.Nil for acme's own.
func addChecked(f *fixture, org bool, done publication.Check, checks []checked) uuid.UUID {
	repo := uuid.New()
	f.store.Orgs.Repos[repo] = f.acme
	checkedRepo := repo
	if org {
		checkedRepo = uuid.Nil
		repoCheck := done
		repoCheck.ID, repoCheck.OrgID, repoCheck.RepoID, repoCheck.Sources = uuid.New(), f.acme, repo, publication.RepositorySources
		f.store.Add(repoCheck)
	}
	for i, c := range checks {
		c.check.ID, c.check.OrgID, c.check.RepoID = uuid.New(), f.acme, checkedRepo
		if c.check.Sources == nil {
			c.check.Sources = map[bool][]publication.Source{false: publication.RepositorySources, true: publication.OrganizationSources}[org]
		}
		c.check.CreatedAt = f.store.Now.Add(time.Duration(i) * time.Minute)
		f.store.Add(c.check, slices.Clone(c.findings)...)
	}
	return checkedRepo
}
