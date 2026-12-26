package postgres

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/issues"
)

// linkFixture is gitFixture with issues' and code's stores, and Acme's issues ACME-1 in Backlog and ACME-2 in Todo, by
// Olivia.
type linkFixture struct {
	*gitFixture
	is            *IssueStore
	cs            *CodeStore
	first, second issues.Issue
}

func newLinkFixture(t *testing.T) *linkFixture {
	t.Helper()
	f := &linkFixture{gitFixture: newGitFixture(t)}
	f.is, f.cs = NewIssueStore(f.pool), NewCodeStore(f.pool)
	f.first = f.createIssue(t, "Log in", issues.StatusBacklog)
	f.second = f.createIssue(t, "Sign up", issues.StatusTodo)
	return f
}

func (f *linkFixture) createIssue(t *testing.T, title string, status issues.Status) issues.Issue {
	t.Helper()
	issue, err := f.is.Create(context.Background(), f.olivia, issues.Issue{ID: uuid.Must(uuid.NewV7()), OrgID: f.acme.ID, Repository: &issues.Repository{ID: f.website.ID}, Kind: issues.KindIssue, Title: title, Status: status,
		CreatedBy: &issues.Principal{ID: f.olivia}, CreatedAt: now, UpdatedAt: now})
	if err != nil {
		t.Fatal(err)
	}
	return issue
}

// push records Max's push into website of updates, bringing heads into main, and processes it.
func (f *linkFixture) push(t *testing.T, updates []git.RefUpdate, merged ...git.Head) {
	t.Helper()
	f.record(t, updates, merged...)
	f.process(t)
}

// record records Max's push into website of updates, bringing heads into main, for the push worker to process.
func (f *linkFixture) record(t *testing.T, updates []git.RefUpdate, merged ...git.Head) {
	t.Helper()
	p := pushOf(f.website.ID, f.max, "", updates)
	if len(merged) > 0 {
		p.Brought = []git.Brought{{Branch: git.DefaultBranch, Heads: merged}}
	}
	if err := f.g.Record(context.Background(), p); err != nil {
		t.Fatal(err)
	}
}

func (f *linkFixture) issue(t *testing.T, id uuid.UUID) issues.Issue {
	t.Helper()
	issue, err := f.is.ByID(context.Background(), id)
	if err != nil {
		t.Fatal(err)
	}
	return issue
}

// linked is the issue's branches, as "repository/name verb by origin", deleted ones marked.
func (f *linkFixture) linked(t *testing.T, issueID uuid.UUID) []string {
	t.Helper()
	branches, err := f.is.Branches(context.Background(), issueID)
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, b := range branches {
		s := b.Repository.Slug + "/" + b.Name + " " + string(b.Verb) + " by " + string(b.LinkOrigin)
		if b.Deleted {
			s += ", deleted"
		}
		out = append(out, s)
	}
	return out
}

// shows fails t unless the issue, read alone and in Acme's list, shows branches, each "repository/name stage", then
// ", deleted" for a deleted one.
func (f *linkFixture) shows(t *testing.T, issueID uuid.UUID, branches ...string) {
	t.Helper()
	list, _, err := f.is.List(context.Background(), f.acme.ID, issues.Query{Limit: 10})
	if err != nil {
		t.Fatal(err)
	}
	listed := slices.IndexFunc(list, func(i issues.Issue) bool { return i.ID == issueID })
	for how, issue := range map[string]issues.Issue{"ByID": f.issue(t, issueID), "List": list[listed]} {
		var got []string
		for _, b := range issue.Branches {
			if b.Repository.ID != f.website.ID {
				t.Errorf("%s: a branch of ACME-%d is in repository %s, want website's", how, issue.Number, b.Repository.ID)
			}
			shown := b.Repository.Slug + "/" + b.Name + " " + string(b.Stage)
			if b.Deleted {
				shown += ", deleted"
			}
			got = append(got, shown)
		}
		if !slices.Equal(got, branches) {
			t.Errorf("%s: ACME-%d's branches = %q, want %q", how, issue.Number, got, branches)
		}
	}
}

func (f *linkFixture) events(t *testing.T, issueID uuid.UUID) []issues.Event {
	t.Helper()
	events, err := f.is.Activity(context.Background(), issueID)
	if err != nil {
		t.Fatal(err)
	}
	return events
}

// branch is website's live branch of name, with its links.
func (f *linkFixture) branch(t *testing.T, name string) issues.Branch {
	t.Helper()
	b, err := f.is.Branch(context.Background(), f.acme.ID, f.website.ID, name)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// describe has Olivia describe website's branch of name.
func (f *linkFixture) describe(t *testing.T, name, markdown string) {
	t.Helper()
	if _, _, err := f.cs.DescribeBranch(context.Background(), f.olivia, f.website.ID, name, code.AnyDescription, markdown); err != nil {
		t.Fatal(err)
	}
}

// lastBranchEvent is the issue's last event, as "kind by origin, verb, previous verb", for an event about a link.
func (f *linkFixture) lastBranchEvent(t *testing.T, issueID uuid.UUID) string {
	t.Helper()
	events := f.events(t, issueID)
	last := events[len(events)-1]
	if last.Branch == nil {
		return last.Kind
	}
	return last.Kind + " by " + string(last.Branch.Origin) + ", " + string(last.Branch.Verb) + ", " + string(last.Branch.PreviousVerb)
}

func created(name, sha string) git.RefUpdate {
	return git.RefUpdate{Name: "refs/heads/" + name, Old: git.ZeroSHA, New: sha}
}

func TestBranchLinksByName(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	ctx := context.Background()
	f.push(t, []git.RefUpdate{created("main", shaA), created("acme-1-login", shaA), created("alice/ACME-3", shaA), created("feature", shaA)})
	if got := f.linked(t, f.first.ID); !slices.Equal(got, []string{"website/acme-1-login fixes by name"}) {
		t.Fatalf("ACME-1's branches = %v", got)
	}
	got := f.issue(t, f.first.ID)
	if got.Status != issues.StatusInProgress || got.Version != 2 {
		t.Fatalf("ACME-1 after its branch's push = %s at version %d, want in_progress at 2", got.Status, got.Version)
	}
	events := f.events(t, f.first.ID)
	if len(events) != 3 || events[1].Kind != "issue.branch_linked" || events[1].Actor == nil || events[1].Actor.ID != f.max ||
		events[1].Branch == nil || *events[1].Branch != (issues.EventBranch{RepositoryID: f.website.ID, RepositorySlug: "website", Name: "acme-1-login",
		Origin: issues.LinkOriginName, Verb: issues.VerbFixes}) || events[2].Kind != "issue.changed" || events[2].Changes[0] != (issues.Change{Field: "status", From: "backlog",
		To: "in_progress"}) {
		t.Fatalf("ACME-1's activity = %+v", events)
	}
	// A branch that names an issue to come links when the issue is created, which starts it.
	third := f.createIssue(t, "Later", issues.StatusBacklog)
	if third.Number != 3 || third.Status != issues.StatusInProgress || !slices.Equal(f.linked(t, third.ID), []string{"website/alice/ACME-3 fixes by name"}) {
		t.Fatalf("ACME-3 = %+v, branches %v", third, f.linked(t, third.ID))
	}
	if n := count(t, f.pool, "SELECT count(*) FROM branch_issues"); n != 2 {
		t.Fatalf("%d links, want 2: main and feature name no issue", n)
	}
	// Another push into a linked branch changes nothing.
	f.push(t, []git.RefUpdate{{Name: "refs/heads/acme-1-login", Old: shaA, New: shaB}})
	if n := len(f.events(t, f.first.ID)); n != 3 {
		t.Fatalf("ACME-1 has %d events after another push, want 3", n)
	}
	if _, err := f.is.ByID(ctx, uuid.New()); !errors.Is(err, issues.ErrNotFound) {
		t.Fatalf("ByID() of no issue = %v", err)
	}
}

// TestBranchLinksByHand checks links, verbs and unlinks made by hand, which the branch's text never undoes, and that a
// deleted branch keeps its links but takes no new one.
func TestBranchLinksByHand(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	f.push(t, []git.RefUpdate{created("main", shaA), created("acme-1-login", shaA), created("feature", shaA)})
	feature := f.branch(t, "feature")
	linkFeatureByHand(t, f, feature)
	login := linkBesideTheName(t, f)
	unlinkByHand(t, f, login, feature)
	deletedKeepsLinks(t, f, feature)
}

// linkFeatureByHand links branch feature, which names no issue, to ACME-2 by hand, which starts the issue.
func linkFeatureByHand(t *testing.T, f *linkFixture, feature issues.Branch) {
	t.Helper()
	ctx := context.Background()
	if len(feature.Links) != 0 || feature.Repository.Slug != "website" {
		t.Fatalf("Branch(feature) = %+v", feature)
	}
	link, err := f.is.Link(ctx, f.olivia, feature, f.second.ID, "")
	if err != nil || link != (issues.BranchLink{IssueID: f.second.ID, Verb: issues.VerbFixes, LinkOrigin: issues.LinkOriginHand,
		VerbOrigin: issues.VerbOriginText, Key: "ACME"}) {
		t.Fatalf("Link() = %+v, %v", link, err)
	}
	if got := f.issue(t, f.second.ID); got.Status != issues.StatusInProgress || !slices.Equal(f.linked(t, f.second.ID), []string{"website/feature fixes by hand"}) {
		t.Fatalf("ACME-2 after the link = %s, %v", got.Status, f.linked(t, f.second.ID))
	}
	f.shows(t, f.second.ID, "website/feature active")
}

// linkBesideTheName links branch acme-1-login, which its name links to ACME-1, to ACME-2 by hand too, then sets that
// link's verb by hand, and answers the branch.
func linkBesideTheName(t *testing.T, f *linkFixture) issues.Branch {
	t.Helper()
	ctx := context.Background()
	// A branch its name links links another issue beside it, and doesn't move an issue that has started.
	login := f.branch(t, "acme-1-login")
	if len(login.Links) != 1 || login.Links[0].IssueID != f.first.ID || login.Links[0].LinkOrigin != issues.LinkOriginName {
		t.Fatalf("Branch(acme-1-login) = %+v", login)
	}
	if _, err := f.is.Link(ctx, f.olivia, login, f.second.ID, ""); err != nil {
		t.Fatal(err)
	}
	if got := f.linked(t, f.first.ID); !slices.Equal(got, []string{"website/acme-1-login fixes by name"}) {
		t.Fatalf("ACME-1's branches = %v", got)
	}
	if got := f.linked(t, f.second.ID); !slices.Equal(got, []string{"website/acme-1-login fixes by hand", "website/feature fixes by hand"}) {
		t.Fatalf("ACME-2's branches = %v", got)
	}
	// An issue shows the branch linked to it last first.
	f.shows(t, f.first.ID, "website/acme-1-login active")
	f.shows(t, f.second.ID, "website/acme-1-login active", "website/feature active")
	if n := len(f.events(t, f.second.ID)); n != 4 {
		t.Fatalf("ACME-2 has %d events, want created, two links and one change", n)
	}
	// A verb set by hand is recorded with the one it replaced.
	if link, err := f.is.Link(ctx, f.olivia, login, f.second.ID, issues.VerbPartOf); err != nil || link.Verb != issues.VerbPartOf ||
		link.VerbOrigin != issues.VerbOriginHand || link.LinkOrigin != issues.LinkOriginHand {
		t.Fatalf("Link() with a verb = %+v, %v", link, err)
	}
	if got := f.lastBranchEvent(t, f.second.ID); got != "issue.branch_linked by hand, part-of, fixes" {
		t.Fatalf("ACME-2's last event = %s", got)
	}
	return login
}

// unlinkByHand unlinks login from ACME-1, which its name links, and feature from ACME-1, which it doesn't link, and
// checks that neither name, push nor description links them again.
func unlinkByHand(t *testing.T, f *linkFixture, login, feature issues.Branch) {
	t.Helper()
	ctx := context.Background()
	// Unlinked by hand, a branch stays unlinked whatever its pushes.
	if err := f.is.Unlink(ctx, f.olivia, login, f.first.ID); err != nil {
		t.Fatal(err)
	}
	if got := f.lastBranchEvent(t, f.first.ID); got != "issue.branch_unlinked by hand, , " {
		t.Fatalf("ACME-1's last event = %s", got)
	}
	f.push(t, []git.RefUpdate{{Name: "refs/heads/acme-1-login", Old: shaA, New: shaB}})
	if got := f.linked(t, f.first.ID); len(got) != 0 {
		t.Fatalf("ACME-1's branches after the unlink and a push = %v", got)
	}
	f.shows(t, f.first.ID)
	if got := f.branch(t, "acme-1-login").Links; len(got) != 2 || !got[0].Unlinked {
		t.Fatalf("acme-1-login's links after the unlink = %+v", got)
	}
	// An unlink of an issue a branch doesn't link keeps its text from linking it.
	if err := f.is.Unlink(ctx, f.olivia, feature, f.first.ID); err != nil {
		t.Fatal(err)
	}
	f.describe(t, "feature", "Fixes ACME-1")
	if got := f.linked(t, f.first.ID); len(got) != 0 {
		t.Fatalf("ACME-1's branches after feature named it = %v", got)
	}
}

// deletedKeepsLinks deletes branch feature, which keeps its link to ACME-2, and checks that it takes no change of its
// links.
func deletedKeepsLinks(t *testing.T, f *linkFixture, feature issues.Branch) {
	t.Helper()
	ctx := context.Background()
	// A deleted branch keeps its link, and can't be linked.
	f.push(t, []git.RefUpdate{{Name: "refs/heads/feature", Old: shaA, New: git.ZeroSHA}})
	if got := f.linked(t, f.second.ID); !slices.Equal(got, []string{"website/acme-1-login part-of by hand", "website/feature fixes by hand, deleted"}) {
		t.Fatalf("ACME-2's branches after the delete = %v", got)
	}
	f.shows(t, f.second.ID, "website/acme-1-login active", "website/feature abandoned, deleted")
	if _, err := f.is.Branch(ctx, f.acme.ID, f.website.ID, "feature"); !errors.Is(err, issues.ErrBranchNotFound) {
		t.Fatalf("Branch() of a deleted branch = %v", err)
	}
	if _, err := f.is.Link(ctx, f.olivia, feature, f.first.ID, ""); !errors.Is(err, issues.ErrBranchNotFound) {
		t.Fatalf("Link() of a deleted branch = %v", err)
	}
	if err := f.is.Unlink(ctx, f.olivia, feature, f.second.ID); !errors.Is(err, issues.ErrBranchNotFound) {
		t.Fatalf("Unlink() of a deleted branch = %v", err)
	}
}

func TestBranchLinksByDescription(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	ctx := context.Background()
	third := f.createIssue(t, "Reset the password", issues.StatusBacklog)
	f.push(t, []git.RefUpdate{created("main", shaA), created("acme-1-login", shaA)})
	// The description links every key it holds, and the word before a key picks the verb.
	f.describe(t, "acme-1-login", "Part of ACME-1 and ACME-2. Fixes ACME-3. Not `ACME-4`.")
	for _, tc := range []struct {
		issue issues.Issue
		want  []string
	}{
		{f.first, []string{"website/acme-1-login part-of by description"}},
		{f.second, []string{"website/acme-1-login part-of by description"}},
		{third, []string{"website/acme-1-login fixes by description"}},
	} {
		if got := f.linked(t, tc.issue.ID); !slices.Equal(got, tc.want) {
			t.Errorf("ACME-%d's branches = %v, want %v", tc.issue.Number, got, tc.want)
		}
	}
	if got := f.issue(t, f.second.ID); got.Status != issues.StatusInProgress {
		t.Errorf("ACME-2 after the description named it = %s, want in_progress", got.Status)
	}
	if got := f.lastBranchEvent(t, f.first.ID); got != "issue.branch_linked by description, part-of, fixes" {
		t.Errorf("ACME-1's last event = %s", got)
	}
	// A verb set by hand stands.
	if _, err := f.is.Link(ctx, f.max, f.branch(t, "acme-1-login"), third.ID, issues.VerbPartOf); err != nil {
		t.Fatal(err)
	}
	// Links follow the text: a key the description no longer holds unlinks, unless the name holds it, whose link is
	// fixes again.
	f.describe(t, "acme-1-login", "Fixes ACME-3, and ACME-5 which comes later")
	for _, tc := range []struct {
		issue issues.Issue
		want  []string
		event string
	}{
		{f.first, []string{"website/acme-1-login fixes by name"}, "issue.branch_linked by name, fixes, part-of"},
		{f.second, nil, "issue.branch_unlinked by description, , "},
		{third, []string{"website/acme-1-login part-of by description"}, "issue.branch_linked by hand, part-of, fixes"},
	} {
		if got := f.linked(t, tc.issue.ID); !slices.Equal(got, tc.want) {
			t.Errorf("ACME-%d's branches = %v, want %v", tc.issue.Number, got, tc.want)
		}
		if got := f.lastBranchEvent(t, tc.issue.ID); got != tc.event {
			t.Errorf("ACME-%d's last event = %s, want %s", tc.issue.Number, got, tc.event)
		}
	}
	// A new issue links the branches whose description names it.
	f.createIssue(t, "Fourth", issues.StatusBacklog)
	fifth := f.createIssue(t, "Fifth", issues.StatusBacklog)
	if fifth.Status != issues.StatusInProgress || !slices.Equal(f.linked(t, fifth.ID), []string{"website/acme-1-login fixes by description"}) {
		t.Errorf("ACME-5 = %s, branches %v", fifth.Status, f.linked(t, fifth.ID))
	}
	// The default branch links no issue.
	f.describe(t, "main", "Fixes ACME-2")
	if got := f.linked(t, f.second.ID); len(got) != 0 {
		t.Errorf("ACME-2's branches after main named it = %v", got)
	}
}

// TestBranchLinksAfterKeyChange checks that the links the text made keep following it under the old key when the
// organization changes its issue key, and under the new key once the text names their issues that way.
func TestBranchLinksAfterKeyChange(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	ctx := context.Background()
	f.push(t, []git.RefUpdate{created("main", shaA), created("login", shaA)})
	f.describe(t, "login", "Part of ACME-1 and ACME-2.")
	exec(ctx, t, f.pool, "UPDATE organizations SET issue_key = 'SHOP' WHERE id = $1", f.acme.ID)
	// A push and a save read the text under the new key, which names neither issue.
	f.push(t, []git.RefUpdate{{Name: "refs/heads/login", Old: shaA, New: shaB}})
	f.describe(t, "login", "Part of ACME-1 and ACME-2, still.")
	partOf := []string{"website/login part-of by description"}
	for _, issue := range []issues.Issue{f.first, f.second} {
		if got := f.linked(t, issue.ID); !slices.Equal(got, partOf) {
			t.Errorf("ACME-%d's branches after the key changed = %v, want %v", issue.Number, got, partOf)
		}
	}
	// The old identifier still follows the text: dropping it unlinks, and the new one takes over.
	f.describe(t, "login", "Part of ACME-1. Fixes SHOP-2.")
	if got := f.linked(t, f.first.ID); !slices.Equal(got, partOf) {
		t.Errorf("SHOP-1's branches while the description names it as ACME-1 = %v, want %v", got, partOf)
	}
	if got, want := f.linked(t, f.second.ID), []string{"website/login fixes by description"}; !slices.Equal(got, want) {
		t.Errorf("SHOP-2's branches once the description names it under the new key = %v, want %v", got, want)
	}
	f.describe(t, "login", "Fixes SHOP-2.")
	if got := f.linked(t, f.first.ID); len(got) != 0 {
		t.Errorf("SHOP-1's branches once the description no longer names it = %v", got)
	}
	f.describe(t, "login", "Nothing")
	if got := f.linked(t, f.second.ID); len(got) != 0 {
		t.Errorf("SHOP-2's branches once the description no longer names it = %v", got)
	}
}

// TestBranchLinkVerbsByHandAndText checks the events of a verb that a person or the text sets beside the other.
func TestBranchLinkVerbsByHandAndText(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	ctx := context.Background()
	f.push(t, []git.RefUpdate{created("main", shaA), created("login", shaA)})
	f.describe(t, "login", "Part of ACME-1.")
	// Pinning the verb the text already gave records no change of verb.
	eventCount := len(f.events(t, f.first.ID))
	if _, err := f.is.Link(ctx, f.max, f.branch(t, "login"), f.first.ID, issues.VerbPartOf); err != nil {
		t.Fatal(err)
	}
	if got := f.events(t, f.first.ID); len(got) != eventCount {
		t.Errorf("ACME-1's events after the verb was pinned = %d, want %d: %+v", len(got), eventCount, got[len(got)-1])
	}
	if got := f.branch(t, "login").Links; len(got) != 1 || got[0].VerbOrigin != issues.VerbOriginHand {
		t.Errorf("login's links after the verb was pinned = %+v", got)
	}
	// A link by hand takes its verb from the description while the description names its issue. When the description
	// takes the verb back, the event names the description.
	if _, err := f.is.Link(ctx, f.max, f.branch(t, "login"), f.second.ID, ""); err != nil {
		t.Fatal(err)
	}
	f.describe(t, "login", "Part of ACME-2.")
	f.describe(t, "login", "Nothing")
	if got := f.linked(t, f.second.ID); !slices.Equal(got, []string{"website/login fixes by hand"}) {
		t.Errorf("ACME-2's branches = %v", got)
	}
	if got := f.lastBranchEvent(t, f.second.ID); got != "issue.branch_linked by description, fixes, part-of" {
		t.Errorf("ACME-2's last event after the description dropped it = %s", got)
	}
}

func TestBranchLinksMerge(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	merged := f.createIssue(t, "Ship the sign-up", issues.StatusMerged)
	partly := f.createIssue(t, "Ship it all", issues.StatusBacklog)
	f.push(t, []git.RefUpdate{created("main", shaA), created("acme-1-login", shaB), created("acme-2-sign-up", shaB), created("acme-3-ship", shaB)})
	f.describe(t, "acme-1-login", "Part of ACME-4")
	canceled := f.issue(t, f.second.ID)
	canceled.Status, canceled.StatusOrigin, canceled.ClosedAt = issues.StatusCanceled, issues.StatusOriginHand, &now
	if _, err := f.is.Update(context.Background(), f.olivia, canceled, canceled.Version, nil); err != nil {
		t.Fatal(err)
	}
	f.push(t, []git.RefUpdate{{Name: "refs/heads/main", Old: shaA, New: shaB}},
		git.Head{Branch: "acme-1-login", SHA: shaB}, git.Head{Branch: "acme-2-sign-up", SHA: shaB}, git.Head{Branch: "acme-3-ship", SHA: shaB})
	first := f.issue(t, f.first.ID)
	if first.Status != issues.StatusDelivered || first.ClosedAt == nil {
		t.Fatalf("ACME-1 after its branch's merge = %s, closed %v", first.Status, first.ClosedAt)
	}
	events := f.events(t, f.first.ID)
	if last := events[len(events)-1]; last.Kind != "issue.changed" || last.Actor.ID != f.max ||
		last.Changes[0] != (issues.Change{Field: "status", From: "in_progress", To: "delivered"}) {
		t.Fatalf("ACME-1's last event = %+v", last)
	}
	if got := f.issue(t, merged.ID); got.Status != issues.StatusDelivered || got.ClosedAt == nil {
		t.Fatalf("a Merged issue after its branch's merge = %s, closed %v", got.Status, got.ClosedAt)
	}
	if got := f.issue(t, f.second.ID); got.Status != issues.StatusCanceled {
		t.Fatalf("a canceled issue's merge moved it to %s", got.Status)
	}
	// A branch that is part of an issue doesn't finish it.
	if got := f.issue(t, partly.ID); got.Status != issues.StatusInProgress {
		t.Fatalf("an issue a merged branch is part of moved to %s, want in_progress", got.Status)
	}
}

// A merge finishes the issue its branch was linked to though the branch is deleted before the push worker gets to the
// merge: by the push that merges it, or by the next.
func TestBranchLinksMergeOfDeletedBranch(t *testing.T) {
	t.Parallel()
	deletion := git.RefUpdate{Name: "refs/heads/acme-1-login", Old: shaB, New: git.ZeroSHA}
	for _, tc := range []struct {
		name   string
		pushes [][]git.RefUpdate
	}{
		{name: "by the merging push", pushes: [][]git.RefUpdate{{{Name: "refs/heads/main", Old: shaA, New: shaB}, deletion}}},
		{name: "by the next push", pushes: [][]git.RefUpdate{{{Name: "refs/heads/main", Old: shaA, New: shaB}}, {deletion}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			f := newLinkFixture(t)
			f.push(t, []git.RefUpdate{created("main", shaA), created("acme-1-login", shaB)})
			f.record(t, tc.pushes[0], git.Head{Branch: "acme-1-login", SHA: shaB})
			for _, updates := range tc.pushes[1:] {
				f.record(t, updates)
			}
			if n := f.process(t); n != len(tc.pushes) {
				t.Fatalf("processed %d pushes, want %d", n, len(tc.pushes))
			}
			if got := f.issue(t, f.first.ID); got.Status != issues.StatusDelivered || got.ClosedAt == nil {
				t.Fatalf("ACME-1 after its deleted branch's merge = %s, closed %v", got.Status, got.ClosedAt)
			}
			if got := f.linked(t, f.first.ID); !slices.Equal(got, []string{"website/acme-1-login fixes by name, deleted"}) {
				t.Fatalf("ACME-1's branches = %v", got)
			}
		})
	}
}

func TestIssueStoreListByBranches(t *testing.T) {
	t.Parallel()
	f := newLinkFixture(t)
	ctx := context.Background()
	f.push(t, []git.RefUpdate{created("main", shaA), created("acme-1-login", shaA)})
	branch, err := f.is.Branch(ctx, f.acme.ID, f.website.ID, "acme-1-login")
	if err != nil {
		t.Fatal(err)
	}
	readable, none := []uuid.UUID{f.website.ID}, []uuid.UUID{}
	for _, tc := range []struct {
		name     string
		readable []uuid.UUID
		c        issues.Condition
		want     []int
	}{
		{"with a branch", readable, issues.Condition{Property: issues.PropertyBranches, Operator: issues.OperatorIsSet}, []int{1}},
		{"without one", readable, issues.Condition{Property: issues.PropertyBranches, Operator: issues.OperatorIsNotSet}, []int{2}},
		{"with that branch", readable, issues.Condition{Property: issues.PropertyBranches, Operator: issues.OperatorAnyOf, Values: []string{branch.ID.String()}},
			[]int{1}},
		{"with a branch the viewer doesn't read", none, issues.Condition{Property: issues.PropertyBranches, Operator: issues.OperatorIsSet}, []int{}},
		{"naming it", none, issues.Condition{Property: issues.PropertyBranches, Operator: issues.OperatorAnyOf, Values: []string{branch.ID.String()}}, []int{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			q := issues.Query{Filter: issues.Filter{Match: issues.MatchAll, Conditions: []issues.Condition{tc.c}}, ReadableIDs: tc.readable, Limit: 10}
			list, _, err := f.is.List(ctx, f.acme.ID, q)
			if err != nil {
				t.Fatal(err)
			}
			got := []int{}
			for _, i := range list {
				got = append(got, i.Number)
			}
			if !slices.Equal(got, tc.want) {
				t.Errorf("List = %v, want %v", got, tc.want)
			}
		})
	}
	q := issues.Query{Filter: issues.Filter{Match: issues.MatchAll, Conditions: []issues.Condition{{Property: issues.PropertyBranches, Operator: issues.OperatorIsSet}}},
		ReadableIDs: readable, Limit: 10}
	exec(ctx, t, f.pool, "UPDATE branches SET archived_at = now(), archive_cause = 'request' WHERE id = $1", branch.ID)
	if list, _, err := f.is.List(ctx, f.acme.ID, q); err != nil || len(list) != 1 {
		t.Errorf("List after archiving the branch = %d issues, %v; want ACME-1, whose branch still counts", len(list), err)
	}
	exec(ctx, t, f.pool, "UPDATE branches SET archived_at = NULL, archive_cause = NULL WHERE id = $1", branch.ID)
	if err := f.is.Unlink(ctx, f.olivia, branch, f.first.ID); err != nil {
		t.Fatal(err)
	}
	if list, _, err := f.is.List(ctx, f.acme.ID, q); err != nil || len(list) != 0 {
		t.Errorf("List after unlinking by hand = %d issues, %v; want none with a branch", len(list), err)
	}
}
