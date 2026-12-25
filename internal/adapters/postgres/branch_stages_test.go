package postgres

import (
	"context"
	"maps"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"cobranch.dev/db/migrations"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/deliverer"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/issues"
)

// stageFixture is linkFixture with the delivery store, main at a and ACME-1's branch acme-1-login at b, which Max
// wrote and Nia pushed. Main delivers to production when environment is "live", and to a production that runs dry when
// it is "dry".
type stageFixture struct {
	*linkFixture
	d        *DeliveryStore
	delivers bool
}

func newStageFixture(t *testing.T, environment string) *stageFixture {
	t.Helper()
	f := &stageFixture{linkFixture: newLinkFixture(t), delivers: environment != ""}
	f.d = NewDeliveryStore(f.pool, testBackoff)
	f.pushAs(t, f.olivia, []git.RefUpdate{created("main", shaA)}, []git.Commit{commit(shaA, person("Olivia", "olivia@example.com"))})
	if environment == "dry" {
		f.exec(t, "UPDATE environments SET dry_run = true WHERE repo_id = $1", f.website.ID)
	}
	f.pushAs(t, f.nia, []git.RefUpdate{created("acme-1-login", shaB)}, []git.Commit{commit(shaB, person("Max", "max@example.com"), shaA)})
	return f
}

// pushAs records pusher's push into website of updates, bringing commits and the heads into main, and processes it.
func (f *stageFixture) pushAs(t *testing.T, pusher uuid.UUID, updates []git.RefUpdate, commits []git.Commit, merged ...git.Head) {
	t.Helper()
	f.recordAs(t, pusher, updates, commits, merged...)
	f.process(t)
}

// recordAs records pusher's push into website of updates, bringing commits and the heads into main, which moves its
// branches, and leaves it for the push worker. A push that moves main carries the delivery file at its tip when the
// fixture delivers main.
func (f *stageFixture) recordAs(t *testing.T, pusher uuid.UUID, updates []git.RefUpdate, commits []git.Commit, merged ...git.Head) {
	t.Helper()
	pack := ""
	if len(commits) > 0 {
		pack = "pack-" + uuid.NewString()
	}
	p := pushOf(f.website.ID, pusher, pack, updates, commits...)
	if len(merged) > 0 {
		p.Brought = []git.Brought{{Branch: git.DefaultBranch, Heads: merged}}
	}
	for _, u := range updates {
		if f.delivers && u.Name == "refs/heads/main" && u.New != git.ZeroSHA {
			p.Settings = []git.TipSettings{tip(t, "main", "blob-1", deliveryFile)}
		}
	}
	if err := f.g.Record(context.Background(), p); err != nil {
		t.Fatal(err)
	}
}

func (f *stageFixture) exec(t *testing.T, sql string, args ...any) {
	t.Helper()
	if _, err := f.pool.Exec(context.Background(), sql, args...); err != nil {
		t.Fatal(err)
	}
}

// merge has Olivia merge acme-1-login into main.
func (f *stageFixture) merge(t *testing.T) {
	t.Helper()
	f.pushAs(t, f.olivia, []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}}, nil, git.Head{Branch: "acme-1-login", SHA: shaB})
}

// review has reviewer approve acme-1-login's head.
func (f *stageFixture) review(t *testing.T, reviewer uuid.UUID) {
	t.Helper()
	if _, err := f.cs.SubmitReview(context.Background(), reviewer, f.website.ID, shaB, code.ReviewInput{State: code.ReviewApproved}); err != nil {
		t.Fatal(err)
	}
}

// setProduction puts production at sha, with health.
func (f *stageFixture) setProduction(t *testing.T, sha string, health code.Health) {
	t.Helper()
	f.exec(t, "UPDATE environments SET revision = $2, health = $3 WHERE repo_id = $1 AND branch = 'main'", f.website.ID, sha, string(health))
}

// deliverByMaintenance runs maintenance's step that records the merges main's environments hold.
func (f *stageFixture) deliverByMaintenance(t *testing.T) {
	t.Helper()
	if _, err := f.is.DeliverMerges(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// deliverMain has a controller take each delivery of main that waits, in turn, and each succeed, Healthy.
func (f *stageFixture) deliverMain(t *testing.T) {
	t.Helper()
	ctx := context.Background()
	for {
		d, ok, err := f.d.Claim(ctx, time.Now().Add(time.Hour))
		if err != nil {
			t.Fatal(err)
		}
		if !ok {
			return
		}
		if err := f.cs.KeepRender(ctx, d.ID, "", []byte("kind: ConfigMap\n")); err != nil {
			t.Fatal(err)
		}
		if marked, err := f.d.MarkRendering(ctx, d.ID); !marked || err != nil {
			t.Fatalf("MarkRendering() = %t, %v", marked, err)
		}
		a, ok, err := f.d.TakeApply(ctx, d.ID, time.Now().Add(time.Hour))
		if err != nil || !ok {
			t.Fatalf("TakeApply() = %t, %v", ok, err)
		}
		if err := f.d.Record(ctx, deliverer.Outcome{Apply: a, Inventory: inventory(code.Healthy, "site"), Health: code.Healthy,
			State: code.DeliverySucceeded, Report: code.AnnotationInput{Status: code.AnnotationSuccessful, Summary: "Healthy"}}); err != nil {
			t.Fatal(err)
		}
	}
}

// archive has Nia delete acme-1-login, which archives it.
func (f *stageFixture) archive(t *testing.T) {
	t.Helper()
	f.pushAs(t, f.nia, []git.RefUpdate{{Name: "refs/heads/acme-1-login", Old: shaB, New: git.ZeroSHA}}, nil)
}

// restore has Nia restore acme-1-login from the archive.
func (f *stageFixture) restore(t *testing.T) {
	t.Helper()
	var id uuid.UUID
	if err := f.pool.QueryRow(context.Background(), "SELECT id FROM branches WHERE repo_id = $1 AND name = 'acme-1-login'", f.website.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	p := pushOf(f.website.ID, f.nia, "", []git.RefUpdate{created("acme-1-login", shaB)})
	p.RestoredBranchID = id
	if err := f.g.Record(context.Background(), p); err != nil {
		t.Fatal(err)
	}
	f.process(t)
}

// setStatus sets ACME-1's status by hand, as the service does.
func (f *stageFixture) setStatus(t *testing.T, status issues.Status) {
	t.Helper()
	issue := f.issue(t, f.first.ID)
	change := issues.Change{Field: "status", From: string(issue.Status), To: string(status)}
	issue.Status, issue.StatusOrigin, issue.ClosedAt = status, issues.StatusOriginHand, nil
	if status.Closed() {
		issue.ClosedAt = &now
	}
	if _, err := f.is.Update(context.Background(), f.olivia, issue, issue.Version, []issues.Change{change}); err != nil {
		t.Fatal(err)
	}
}

// stageMove is how ACME-1 stands after a case: its status, who set it, its branch's stage, and the cause and actor of
// its last move by its branches, none when a person moved it last.
type stageMove struct {
	status issues.Status
	origin issues.StatusOrigin
	stage  issues.Stage
	cause  issues.BranchEvent
	actor  uuid.UUID
}

// stageMoveCases are the cases of TestBranchStagesMoveIssues: the environment of main, if any, the steps that move
// ACME-1's branch, and where the issue stands after them.
var stageMoveCases = []struct {
	name        string
	environment string
	steps       func(t *testing.T, f *stageFixture)
	want        func(f *stageFixture) stageMove
}{
	{name: "a link moves it to In progress", steps: func(*testing.T, *stageFixture) {},
		want: func(f *stageFixture) stageMove {
			return stageMove{issues.StatusInProgress, issues.StatusOriginBranches, issues.StageActive, issues.BranchLinked, f.nia}
		}},
	{name: "a review moves it to In review", steps: func(t *testing.T, f *stageFixture) { f.review(t, f.olivia) },
		want: func(f *stageFixture) stageMove {
			return stageMove{issues.StatusInReview, issues.StatusOriginBranches, issues.StageReviewed, issues.BranchReviewed, f.olivia}
		}},
	{name: "a review moves a status set by hand", steps: func(t *testing.T, f *stageFixture) { f.setStatus(t, issues.StatusTodo); f.review(t, f.olivia) },
		want: func(f *stageFixture) stageMove {
			return stageMove{issues.StatusInReview, issues.StatusOriginBranches, issues.StageReviewed, issues.BranchReviewed, f.olivia}
		}},
	{name: "a status set by hand holds until the branch moves", steps: func(t *testing.T, f *stageFixture) { f.setStatus(t, issues.StatusTodo) },
		want: func(*stageFixture) stageMove {
			return stageMove{issues.StatusTodo, issues.StatusOriginHand, issues.StageActive, "", uuid.Nil}
		}},
	{name: "the commit's author's review doesn't count", steps: func(t *testing.T, f *stageFixture) { f.review(t, f.max) },
		want: func(f *stageFixture) stageMove {
			return stageMove{issues.StatusInProgress, issues.StatusOriginBranches, issues.StageActive, issues.BranchLinked, f.nia}
		}},
	{name: "the pusher's review doesn't count", steps: func(t *testing.T, f *stageFixture) { f.review(t, f.nia) },
		want: func(f *stageFixture) stageMove {
			return stageMove{issues.StatusInProgress, issues.StatusOriginBranches, issues.StageActive, issues.BranchLinked, f.nia}
		}},
	{name: "a job's review doesn't count", steps: func(t *testing.T, f *stageFixture) {
		job := uuid.Must(uuid.NewV7())
		f.exec(t, "INSERT INTO principals (id, kind, display_name, org_id) VALUES ($1, 'job', 'ci/build', $2)", job, f.acme.ID)
		f.review(t, job)
	}, want: func(f *stageFixture) stageMove {
		return stageMove{issues.StatusInProgress, issues.StatusOriginBranches, issues.StageActive, issues.BranchLinked, f.nia}
	}},
	{name: "a merge with no environment of main delivers it", steps: func(t *testing.T, f *stageFixture) { f.review(t, f.olivia); f.merge(t) },
		want: func(f *stageFixture) stageMove {
			return stageMove{issues.StatusDelivered, issues.StatusOriginBranches, issues.StageDelivered, issues.BranchMerged, f.olivia}
		}},
	{name: "a merge with an environment of main waits for it", environment: "live", steps: func(t *testing.T, f *stageFixture) { f.merge(t) },
		want: func(f *stageFixture) stageMove {
			return stageMove{issues.StatusMerged, issues.StatusOriginBranches, issues.StageMerged, issues.BranchMerged, f.olivia}
		}},
	{name: "an environment that runs dry doesn't count", environment: "dry", steps: func(t *testing.T, f *stageFixture) { f.merge(t) },
		want: func(f *stageFixture) stageMove {
			return stageMove{issues.StatusDelivered, issues.StatusOriginBranches, issues.StageDelivered, issues.BranchMerged, f.olivia}
		}},
	{name: "a delivery of main that holds the merge delivers it", environment: "live", steps: func(t *testing.T, f *stageFixture) {
		f.merge(t)
		f.deliverMain(t)
	}, want: func(*stageFixture) stageMove {
		return stageMove{issues.StatusDelivered, issues.StatusOriginBranches, issues.StageDelivered, issues.BranchDelivered, auth.CobranchID}
	}},
	{name: "main's environment turning Healthy at the merge delivers it", environment: "live", steps: func(t *testing.T, f *stageFixture) {
		f.merge(t)
		f.setProduction(t, shaB, code.Progressing)
		var id uuid.UUID
		if err := f.pool.QueryRow(context.Background(), "SELECT id FROM environments WHERE repo_id = $1 AND branch = 'main'", f.website.ID).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if err := f.d.SetHealth(context.Background(), id, inventory(code.Healthy, "site"), code.Healthy,
			code.AnnotationInput{Status: code.AnnotationSuccessful, Summary: "Healthy"}); err != nil {
			t.Fatal(err)
		}
	}, want: func(*stageFixture) stageMove {
		return stageMove{issues.StatusDelivered, issues.StatusOriginBranches, issues.StageDelivered, issues.BranchDelivered, auth.CobranchID}
	}},
	{name: "an environment that isn't Healthy holds no merge", environment: "live", steps: func(t *testing.T, f *stageFixture) {
		f.merge(t)
		f.setProduction(t, shaB, code.Degraded)
		f.deliverByMaintenance(t)
	}, want: func(f *stageFixture) stageMove {
		return stageMove{issues.StatusMerged, issues.StatusOriginBranches, issues.StageMerged, issues.BranchMerged, f.olivia}
	}},
	{name: "an environment at a commit before the merge holds none", environment: "live", steps: func(t *testing.T, f *stageFixture) {
		f.merge(t)
		f.setProduction(t, shaA, code.Healthy)
		f.deliverByMaintenance(t)
	}, want: func(f *stageFixture) stageMove {
		return stageMove{issues.StatusMerged, issues.StatusOriginBranches, issues.StageMerged, issues.BranchMerged, f.olivia}
	}},
	{name: "maintenance delivers a merge that an environment past it holds", environment: "live", steps: func(t *testing.T, f *stageFixture) {
		f.merge(t)
		f.pushAs(t, f.olivia, []git.RefUpdate{{Name: "refs/heads/main", Old: shaB, New: shaD}}, []git.Commit{commit(shaD, person("Olivia", "olivia@example.com"), shaB)})
		f.setProduction(t, shaD, code.Healthy)
		f.deliverByMaintenance(t)
	}, want: func(*stageFixture) stageMove {
		return stageMove{issues.StatusDelivered, issues.StatusOriginBranches, issues.StageDelivered, issues.BranchDelivered, auth.CobranchID}
	}},
	{name: "new commits after a merge open it again", steps: func(t *testing.T, f *stageFixture) {
		f.review(t, f.olivia)
		f.merge(t)
		f.pushAs(t, f.nia, []git.RefUpdate{{Name: "refs/heads/acme-1-login", Old: shaB, New: shaC}}, []git.Commit{commit(shaC, person("Max", "max@example.com"), shaB)})
	}, want: func(f *stageFixture) stageMove {
		return stageMove{issues.StatusInProgress, issues.StatusOriginBranches, issues.StageActive, issues.BranchPushed, f.nia}
	}},
	{name: "archiving the branch without a merge cancels it", steps: func(t *testing.T, f *stageFixture) { f.archive(t) },
		want: func(f *stageFixture) stageMove {
			return stageMove{issues.StatusCanceled, issues.StatusOriginBranches, issues.StageAbandoned, issues.BranchArchived, f.nia}
		}},
	{name: "restoring the branch opens it again", steps: func(t *testing.T, f *stageFixture) { f.archive(t); f.restore(t) },
		want: func(f *stageFixture) stageMove {
			return stageMove{issues.StatusInProgress, issues.StatusOriginBranches, issues.StageActive, issues.BranchRestored, f.nia}
		}},
	{name: "Canceled by hand holds through a restore", steps: func(t *testing.T, f *stageFixture) {
		f.setStatus(t, issues.StatusCanceled)
		f.archive(t)
		f.restore(t)
	}, want: func(*stageFixture) stageMove {
		return stageMove{issues.StatusCanceled, issues.StatusOriginHand, issues.StageActive, "", uuid.Nil}
	}},
	{name: "archiving a merged branch keeps it delivered", steps: func(t *testing.T, f *stageFixture) { f.merge(t); f.archive(t) },
		want: func(f *stageFixture) stageMove {
			return stageMove{issues.StatusDelivered, issues.StatusOriginBranches, issues.StageDelivered, issues.BranchMerged, f.olivia}
		}},
}

// TestBranchStagesMoveIssues takes ACME-1's branch through each event that changes its stage, and checks where the
// issue stands after it: the design's case table, in a database.
func TestBranchStagesMoveIssues(t *testing.T) {
	t.Parallel()
	for _, tc := range stageMoveCases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newStageFixture(t, tc.environment)
			tc.steps(t, f)
			f.checkMove(t, tc.want(f))
		})
	}
}

// checkMove checks that ACME-1 stands as want says.
func (f *stageFixture) checkMove(t *testing.T, want stageMove) {
	t.Helper()
	issue := f.issue(t, f.first.ID)
	if issue.Status != want.status || issue.StatusOrigin != want.origin || (issue.ClosedAt != nil) != want.status.Closed() {
		t.Errorf("ACME-1 = %s set by %s, closed at %v; want %s set by %s", issue.Status, issue.StatusOrigin, issue.ClosedAt, want.status, want.origin)
	}
	branches, err := f.is.Branches(context.Background(), f.first.ID)
	if err != nil || len(branches) == 0 || branches[0].Stage != want.stage {
		t.Errorf("ACME-1's branches = %+v, %v; want the first %s", branches, err, want.stage)
	}
	var last *issues.Event
	for _, e := range f.events(t, f.first.ID) {
		if e.Kind == "issue.changed" {
			last = &e
		}
	}
	switch {
	case last == nil:
		t.Errorf("ACME-1 has no issue.changed")
	case want.cause == "" && last.Cause != nil:
		t.Errorf("ACME-1's last change = %+v by %+v, want one by hand", last.Cause, last.Actor)
	case want.cause == "":
	case last.Cause == nil || last.Cause.Event != want.cause || last.Cause.Branch == "" || last.Cause.RepositorySlug != "website" ||
		last.Cause.RepositoryID != f.website.ID || last.StatusOrigin != issues.StatusOriginBranches || last.Actor == nil || last.Actor.ID != want.actor:
		t.Errorf("ACME-1's last change = %+v by %+v, want %s of a branch of website by %s", last.Cause, last.Actor, want.cause, want.actor)
	}
}

// TestBranchStagesLeastAdvanced checks that an issue with two branches is as far as the one less advanced, that
// abandoned branches are left out, and that a change of a link moves the issue too.
func TestBranchStagesLeastAdvanced(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name  string
		verb  issues.Verb
		steps func(t *testing.T, f *stageFixture, other issues.Branch)
		want  func(f *stageFixture) stageMove
	}{
		{name: "a branch still active holds it In progress", verb: issues.VerbFixes, steps: func(*testing.T, *stageFixture, issues.Branch) {},
			want: func(f *stageFixture) stageMove {
				return stageMove{issues.StatusInProgress, issues.StatusOriginBranches, issues.StageDelivered, issues.BranchLinked, f.nia}
			}},
		{name: "archiving the other branch leaves it out", verb: issues.VerbFixes, steps: func(t *testing.T, f *stageFixture, _ issues.Branch) {
			f.pushAs(t, f.nia, []git.RefUpdate{{Name: "refs/heads/signup", Old: shaC, New: git.ZeroSHA}}, nil)
		}, want: func(f *stageFixture) stageMove {
			return stageMove{issues.StatusDelivered, issues.StatusOriginBranches, issues.StageDelivered, issues.BranchArchived, f.nia}
		}},
		{name: "unlinking the other branch delivers it", verb: issues.VerbFixes, steps: func(t *testing.T, f *stageFixture, other issues.Branch) {
			if err := f.is.Unlink(context.Background(), f.olivia, other, f.first.ID); err != nil {
				t.Fatal(err)
			}
		}, want: func(f *stageFixture) stageMove {
			return stageMove{issues.StatusDelivered, issues.StatusOriginBranches, issues.StageDelivered, issues.BranchUnlinked, f.olivia}
		}},
		{name: "a merged branch that is only part of it doesn't take it to Merged", verb: issues.VerbPartOf, steps: func(t *testing.T, f *stageFixture, _ issues.Branch) {
			f.pushAs(t, f.olivia, []git.RefUpdate{{Name: "refs/heads/main", Old: shaB, New: shaC}}, nil, git.Head{Branch: "signup", SHA: shaC})
			if _, err := f.is.Link(context.Background(), f.olivia, f.branch(t, "acme-1-login"), f.first.ID, issues.VerbPartOf); err != nil {
				t.Fatal(err)
			}
		}, want: func(f *stageFixture) stageMove {
			return stageMove{issues.StatusInProgress, issues.StatusOriginBranches, issues.StageDelivered, issues.BranchVerbChanged, f.olivia}
		}},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newStageFixture(t, "")
			f.pushAs(t, f.nia, []git.RefUpdate{created("signup", shaC)}, []git.Commit{commit(shaC, person("Max", "max@example.com"), shaB)})
			other := f.branch(t, "signup")
			if _, err := f.is.Link(context.Background(), f.olivia, other, f.first.ID, tc.verb); err != nil {
				t.Fatal(err)
			}
			f.merge(t)
			tc.steps(t, f, other)
			f.checkMove(t, tc.want(f))
		})
	}
}

// TestBranchStagesMigration checks that migration 00165 works out the stages of branches made before it, as the
// pushes, reviews and deliveries since work them out: it takes the stages away, runs the migration again, and
// compares. A second run checks that an environment that isn't Healthy holds no merge.
func TestBranchStagesMigration(t *testing.T) {
	t.Parallel()
	f := newStageFixture(t, "live")
	sha := func(c string) string { return strings.Repeat(c, 40) }
	author := person("Max", "max@example.com")
	f.review(t, f.olivia)
	f.merge(t)
	f.pushAs(t, f.nia, []git.RefUpdate{created("acme-2-sign-up", shaC)}, []git.Commit{commit(shaC, author, shaB)})
	f.pushAs(t, f.olivia, []git.RefUpdate{{Name: "refs/heads/main", Old: shaB, New: shaC}}, nil, git.Head{Branch: "acme-2-sign-up", SHA: shaC})
	f.setProduction(t, shaB, code.Healthy)
	f.deliverByMaintenance(t)
	// reopened merged, got new commits, and then a review of the head it merged, which doesn't count.
	f.pushAs(t, f.nia, []git.RefUpdate{created("reopened", sha("4"))}, []git.Commit{commit(sha("4"), author, shaC)})
	f.pushAs(t, f.olivia, []git.RefUpdate{{Name: "refs/heads/main", Old: shaC, New: sha("4")}}, nil, git.Head{Branch: "reopened", SHA: sha("4")})
	f.pushAs(t, f.nia, []git.RefUpdate{{Name: "refs/heads/reopened", Old: sha("4"), New: sha("5")}}, []git.Commit{commit(sha("5"), author, sha("4"))})
	// sticky got a review of its head, and then new commits, which keep it reviewed.
	f.pushAs(t, f.nia, []git.RefUpdate{created("sticky", sha("6"))}, []git.Commit{commit(sha("6"), author, shaC)})
	// borrowed started at main's head, which another branch brought, and got a review of it there, which counts.
	f.pushAs(t, f.nia, []git.RefUpdate{created("borrowed", shaC)}, nil)
	for _, b := range []struct{ name, sha string }{{"reviewed", sha("1")}, {"self-reviewed", sha("2")}, {"abandoned", sha("3")}} {
		f.pushAs(t, f.nia, []git.RefUpdate{created(b.name, b.sha)}, []git.Commit{commit(b.sha, author, shaC)})
	}
	// late got a review of the commit a push moved it to, before the push worker processed the push. It counts, since
	// the push moved the branch when Cobranch recorded it.
	f.pushAs(t, f.nia, []git.RefUpdate{created("late", sha("8"))}, []git.Commit{commit(sha("8"), author, shaC)})
	f.recordAs(t, f.nia, []git.RefUpdate{{Name: "refs/heads/late", Old: sha("8"), New: sha("9")}}, []git.Commit{commit(sha("9"), author, sha("8"))})
	for _, r := range []struct {
		reviewer uuid.UUID
		head     string
	}{{f.olivia, sha("1")}, {f.nia, sha("2")}, {f.olivia, sha("4")}, {f.olivia, sha("6")}, {f.olivia, shaC}, {f.olivia, sha("9")}} {
		if _, err := f.cs.SubmitReview(context.Background(), r.reviewer, f.website.ID, r.head, code.ReviewInput{State: code.ReviewApproved}); err != nil {
			t.Fatal(err)
		}
	}
	f.process(t)
	f.pushAs(t, f.nia, []git.RefUpdate{{Name: "refs/heads/sticky", Old: sha("6"), New: sha("7")}}, []git.Commit{commit(sha("7"), author, sha("6"))})
	f.pushAs(t, f.nia, []git.RefUpdate{{Name: "refs/heads/borrowed", Old: shaC, New: sha("e")}}, []git.Commit{commit(sha("e"), author, shaC)})
	f.pushAs(t, f.nia, []git.RefUpdate{{Name: "refs/heads/abandoned", Old: sha("3"), New: git.ZeroSHA}}, nil)
	want := map[string]string{"main": "active", "acme-1-login": "delivered", "acme-2-sign-up": "merged", "reopened": "active", "sticky": "reviewed",
		"borrowed": "reviewed", "late": "reviewed", "reviewed": "reviewed", "self-reviewed": "active", "abandoned": "abandoned"}
	if got := f.stages(t); !maps.Equal(got, want) {
		t.Fatalf("stages = %v, want %v", got, want)
	}
	f.migrateAgain(t)
	if got := f.stages(t); !maps.Equal(got, want) {
		t.Errorf("stages after the migration = %v, want %v", got, want)
	}
	// Production now runs a commit that holds both merges, but isn't Healthy: the migration delivers neither.
	f.setProduction(t, shaC, code.Progressing)
	f.migrateAgain(t)
	want["acme-1-login"] = "merged"
	if got := f.stages(t); !maps.Equal(got, want) {
		t.Errorf("stages after the migration, with production Progressing = %v, want %v", got, want)
	}
}

// migrateAgain takes website's database down to before migration 00165, checks that the stages are gone, and
// migrates it up again.
func (f *stageFixture) migrateAgain(t *testing.T) {
	t.Helper()
	schema := newSchema(t, f.pool, migrations.FS, migrations.Go...)
	if _, err := schema.provider.DownTo(context.Background(), 162); err != nil {
		t.Fatal(err)
	}
	if n := count(t, f.pool, "SELECT count(*) FROM information_schema.columns WHERE table_name = 'branches' AND column_name = 'stage'"); n != 0 {
		t.Fatalf("branches keep their stage below the migration")
	}
	if err := schema.Migrate(context.Background()); err != nil {
		t.Fatal(err)
	}
}

// stages are website's branches' stages, by name.
func (f *stageFixture) stages(t *testing.T) map[string]string {
	t.Helper()
	rows, err := f.pool.Query(context.Background(), "SELECT name, stage FROM branches WHERE repo_id = $1", f.website.ID)
	if err != nil {
		t.Fatal(err)
	}
	out, err := pgx.CollectRows(rows, func(r pgx.CollectableRow) ([2]string, error) {
		var row [2]string
		return row, r.Scan(&row[0], &row[1])
	})
	if err != nil {
		t.Fatal(err)
	}
	stages := map[string]string{}
	for _, r := range out {
		stages[r[0]] = r[1]
	}
	return stages
}
