package issues_test

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code/codetest"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/issues/issuestest"
	"cobranch.dev/internal/services/orgs"
	"cobranch.dev/internal/services/orgs/orgstest"
	"cobranch.dev/internal/services/repos"
)

var now = time.Date(2026, 11, 2, 12, 0, 0, 0, time.UTC)

// fixture is Acme, key ACME, with Olivia its Owner, Max a Member, Tom a Triager, whose role of Acme's writes every
// issue and assigns agents,
// and Gwen a Guest; Nia belongs nowhere. Acme has two repositories: website, which Max and Tom develop and Gwen reads
// without its issues, and secret, which only Olivia reads.
type fixture struct {
	orgs                   *orgstest.Store
	store                  *issuestest.Store
	service                *issues.Service
	acme                   orgs.Organization
	olivia, max, gwen, nia issues.Viewer
	tom                    issues.Viewer
	website, secret        repos.Repository
}

func user(name string) issues.Viewer {
	return issues.Viewer{Principal: auth.Principal{ID: uuid.New(), Kind: auth.KindUser, DisplayName: name}}
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	o := orgstest.NewStore()
	s := issuestest.NewStore(o)
	f := &fixture{orgs: o, store: s, service: issues.NewService(s, &codetest.Renderer{}, auth.NewAuthorizer(o))}
	f.service.SetClock(func() time.Time { return now })
	f.olivia, f.max, f.gwen, f.nia, f.tom = user("Olivia"), user("Max"), user("Gwen"), user("Nia"), user("Tom")
	for _, v := range []issues.Viewer{f.olivia, f.max, f.gwen, f.nia, f.tom} {
		o.AddUser(v.ID, v.DisplayName)
	}
	f.acme = orgs.Organization{ID: uuid.New(), Slug: "acme", Name: "Acme", IssueKey: "ACME", CreatedAt: now}
	o.Orgs[f.acme.ID], o.Slugs[f.acme.Slug] = f.acme, f.acme.ID
	o.AddMember(f.acme.ID, f.olivia.ID, auth.RoleOwner)
	o.AddMember(f.acme.ID, f.max.ID, auth.RoleMember)
	o.AddMember(f.acme.ID, f.gwen.ID, auth.RoleGuest)
	triager := orgs.Role{ID: uuid.New(), Name: "Triager", OrgID: f.acme.ID, Permissions: []string{orgs.PermView, orgs.PermRead, issues.PermRead, issues.PermWrite, agents.PermAssign}}
	coder := orgs.Role{ID: uuid.New(), Name: "Coder", OrgID: f.acme.ID, Permissions: []string{repos.PermRead}}
	o.RoleList = append(o.RoleList, triager)
	o.RepositoryRoles = append(o.RepositoryRoles, coder)
	o.AddMember(f.acme.ID, f.tom.ID, triager.ID)
	f.website = repos.Repository{ID: uuid.New(), OrgID: f.acme.ID, Slug: "website", Name: "Website"}
	f.secret = repos.Repository{ID: uuid.New(), OrgID: f.acme.ID, Slug: "secret", Name: "Secret"}
	s.AddRepository(f.website)
	s.AddRepository(f.secret)
	o.Grant(f.max.ID, auth.RoleDeveloper, auth.ScopeRepository, f.website.ID)
	o.Grant(f.tom.ID, auth.RoleDeveloper, auth.ScopeRepository, f.website.ID)
	o.Grant(f.gwen.ID, coder.ID, auth.ScopeRepository, f.website.ID)
	return f
}

// create has v create the issue in describes, website's unless in names another repository.
func (f *fixture) create(t *testing.T, v issues.Viewer, in issues.Input) issues.Issue {
	t.Helper()
	if in.RepositoryID == uuid.Nil {
		in.RepositoryID = f.website.ID
	}
	issue, err := f.service.Create(context.Background(), v, f.acme.ID, in)
	if err != nil {
		t.Fatal(err)
	}
	return issue
}

// displace takes the repository of the issue of number away, as deleting the repository does.
func (f *fixture) displace(number int) {
	for i := range f.store.Issues {
		if f.store.Issues[i].Number == number {
			f.store.Issues[i].Repository = nil
		}
	}
}

// failed reports whether call failed as want says it should, and fails t when it failed otherwise, or when it didn't
// fail but should have. A *orgs.ValidationError with a code wants that code, and one without wants any.
func failed(t *testing.T, call string, err, want error) bool {
	t.Helper()
	var verr, wantErr *orgs.ValidationError
	switch {
	case want == nil && err != nil:
		t.Fatalf("%s = %v", call, err)
	case errors.As(want, &wantErr):
		if !errors.As(err, &verr) || (wantErr.Code != "" && verr.Code != wantErr.Code) {
			t.Fatalf("%s = %v, want a validation error %s", call, err, wantErr.Code)
		}
	case want != nil && !errors.Is(err, want):
		t.Fatalf("%s = %v, want %v", call, err, want)
	}
	return want != nil
}

func TestCreate(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name   string
		viewer func(f *fixture) issues.Viewer
		in     func(f *fixture) issues.Input
		want   error
	}{
		{"a member", func(f *fixture) issues.Viewer { return f.max }, func(f *fixture) issues.Input {
			return issues.Input{Title: "  Show pushes ", Description: "**Now**", Priority: issues.PriorityHigh, Estimate: issues.EstimateL,
				AssigneeID: f.olivia.ID, RepositoryID: f.website.ID}
		}, nil},
		{"delivered from the start", func(f *fixture) issues.Viewer { return f.olivia }, func(f *fixture) issues.Input {
			return issues.Input{Title: "Delivered", Status: issues.StatusDelivered, RepositoryID: f.website.ID}
		}, nil},
		{"merged, still open", func(f *fixture) issues.Viewer { return f.olivia }, func(f *fixture) issues.Input {
			return issues.Input{Title: "Merged", Status: issues.StatusMerged, RepositoryID: f.website.ID}
		}, nil},
		{"a guest", func(f *fixture) issues.Viewer { return f.gwen }, func(*fixture) issues.Input { return issues.Input{Title: "x"} }, auth.ErrForbidden},
		{"no member", func(f *fixture) issues.Viewer { return f.nia }, func(*fixture) issues.Input { return issues.Input{Title: "x"} }, orgs.ErrNotFound},
		{"no title", func(f *fixture) issues.Viewer { return f.max }, func(*fixture) issues.Input { return issues.Input{Title: " "} }, &orgs.ValidationError{}},
		{"two lines", func(f *fixture) issues.Viewer { return f.max }, func(*fixture) issues.Input { return issues.Input{Title: "a\nb"} }, &orgs.ValidationError{}},
		{"an unknown status", func(f *fixture) issues.Viewer { return f.max }, func(*fixture) issues.Input {
			return issues.Input{Title: "x", Status: "doing"}
		}, &orgs.ValidationError{}},
		{"the old Done", func(f *fixture) issues.Viewer { return f.max }, func(*fixture) issues.Input {
			return issues.Input{Title: "x", Status: "done"}
		}, &orgs.ValidationError{}},
		{"an unknown estimate", func(f *fixture) issues.Viewer { return f.max }, func(*fixture) issues.Input {
			return issues.Input{Title: "x", Estimate: "xxl"}
		}, &orgs.ValidationError{}},
		{"an unknown priority", func(f *fixture) issues.Viewer { return f.max }, func(*fixture) issues.Input {
			return issues.Input{Title: "x", Priority: 5}
		}, &orgs.ValidationError{}},
		{"an assignee from outside", func(f *fixture) issues.Viewer { return f.max }, func(f *fixture) issues.Input {
			return issues.Input{Title: "x", AssigneeID: f.nia.ID}
		}, &orgs.ValidationError{}},
		{"a repository the viewer doesn't read", func(f *fixture) issues.Viewer { return f.max }, func(f *fixture) issues.Input {
			return issues.Input{Title: "x", RepositoryID: f.secret.ID}
		}, &orgs.ValidationError{}},
		{"another organization's repository", func(f *fixture) issues.Viewer { return f.olivia }, func(*fixture) issues.Input {
			return issues.Input{Title: "x", RepositoryID: uuid.New()}
		}, &orgs.ValidationError{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			got, err := f.service.Create(ctx, tc.viewer(f), f.acme.ID, tc.in(f))
			if failed(t, "Create()", err, tc.want) {
				return
			}
			if got.Number != 1 || got.Identifier() != "ACME-1" || got.CreatedBy == nil || got.CreatedBy.ID != tc.viewer(f).ID || got.Version != 1 {
				t.Errorf("Create() = %+v", got)
			}
			if got.Status.Closed() != (got.ClosedAt != nil) {
				t.Errorf("Create() in %s closed at %v", got.Status, got.ClosedAt)
			}
			if got.Estimate != tc.in(f).Estimate {
				t.Errorf("Create() estimated %q, want %q", got.Estimate, tc.in(f).Estimate)
			}
		})
	}
}

func TestCreateNormalizes(t *testing.T) {
	f := newFixture(t)
	got := f.create(t, f.max, issues.Input{Title: "  Show pushes ", Description: "**Now**", AssigneeID: f.olivia.ID, RepositoryID: f.website.ID})
	if got.Title != "Show pushes" || got.Status != issues.StatusBacklog || got.Estimate != issues.EstimateNone || got.Assignee == nil ||
		got.Assignee.DisplayName != "Olivia" || got.Repository == nil || got.Repository.Slug != "website" ||
		got.DescriptionHTML != `<div data-doc="acme/@::issues/ACME-1">**Now**</div>` {
		t.Errorf("Create() = %+v", got)
	}
}

// TestRendersMarkdownDescriptions checks that the service renders a Markdown description, on every answer that
// carries one, and leaves an MDX one to the Console.
func TestRendersMarkdownDescriptions(t *testing.T) {
	ctx := context.Background()
	for _, tc := range []struct {
		name        string
		description string
		format      issues.Format
		html        string
	}{
		{name: "Markdown", description: "**Now**", format: issues.FormatMarkdown, html: `<div data-doc="acme/@::issues/ACME-1">**Now**</div>`},
		{name: "Markdown that shows a component as code", description: "Write `<Aside>`", format: issues.FormatMarkdown,
			html: "<div data-doc=\"acme/@::issues/ACME-1\">Write `<Aside>`</div>"},
		{name: "MDX", description: "<Aside type=\"tip\">Now</Aside>", format: issues.FormatMDX},
		{name: "none", description: "", format: issues.FormatMarkdown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			created, err := f.service.Create(ctx, f.olivia, f.acme.ID, issues.Input{Title: "Show pushes", Description: tc.description, RepositoryID: f.website.ID})
			if err != nil {
				t.Fatal(err)
			}
			got, err := f.service.Get(ctx, f.olivia, f.acme.ID, created.Number)
			if err != nil {
				t.Fatal(err)
			}
			updated, err := f.service.Update(ctx, f.olivia, f.acme.ID, created.Number, issues.Patch{Version: created.Version, Title: ptr("Show all pushes")})
			if err != nil {
				t.Fatal(err)
			}
			for _, answer := range []issues.Issue{created, got, updated} {
				if answer.DescriptionFormat() != tc.format || answer.DescriptionHTML != tc.html {
					t.Errorf("answer = %q as %q, rendered %q; want %q rendered %q", answer.Description, answer.DescriptionFormat(),
						answer.DescriptionHTML, tc.format, tc.html)
				}
			}
		})
	}
}

func TestGetHidesRepositories(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.create(t, f.olivia, issues.Input{Title: "Secret work", RepositoryID: f.secret.ID})
	if got, err := f.service.Get(ctx, f.olivia, f.acme.ID, 1); err != nil || got.Repository == nil || got.Repository.ID != f.secret.ID {
		t.Errorf("Olivia's Get() = %+v, %v; want it about secret", got, err)
	}
	if got, err := f.service.Get(ctx, f.tom, f.acme.ID, 1); err != nil || got.Repository != nil {
		t.Errorf("Tom's Get() = %+v, %v; want no repository, which he doesn't read", got, err)
	}
	if _, err := f.service.Get(ctx, f.tom, f.acme.ID, 2); !errors.Is(err, issues.ErrNotFound) {
		t.Errorf("Get(2) = %v, want %v", err, issues.ErrNotFound)
	}
	if _, err := f.service.Get(ctx, f.gwen, f.acme.ID, 1); !errors.Is(err, auth.ErrForbidden) {
		t.Errorf("a guest's Get() = %v, want %v", err, auth.ErrForbidden)
	}
	// Filtering by a repository Tom doesn't read finds nothing, as if no issue were about it.
	secret := f.secret.ID
	if page, err := f.service.List(ctx, f.tom, f.acme.ID, issues.ListRequest{RepositoryID: &secret}); err != nil || len(page.Issues) != 0 {
		t.Errorf("Tom's List(secret) = %+v, %v; want none", page, err)
	}
}

func TestUpdate(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	docs := f.repository(f.max, "docs", auth.RoleDeveloper)
	f.create(t, f.max, issues.Input{Title: "Show pushes", AssigneeID: f.max.ID, RepositoryID: docs.ID})
	status, estimate, title, nobody, website := issues.StatusDelivered, issues.EstimateM, "Show every push", uuid.Nil, f.website.ID
	got, err := f.service.Update(ctx, f.max, f.acme.ID, 1, issues.Patch{Title: &title, Status: &status, Estimate: &estimate, AssigneeID: &nobody,
		RepositoryID: &website, Version: 1})
	if err != nil || got.Title != title || got.Status != issues.StatusDelivered || got.ClosedAt == nil || !got.ClosedAt.Equal(now) ||
		got.Estimate != issues.EstimateM || got.Assignee != nil || got.Repository == nil || got.Version != 2 {
		t.Fatalf("Update() = %+v, %v", got, err)
	}
	activity, err := f.service.Activity(ctx, f.max, f.acme.ID, 1)
	if err != nil || len(activity) != 2 {
		t.Fatalf("Activity() = %+v, %v", activity, err)
	}
	var fields []string
	for _, c := range activity[1].Changes {
		fields = append(fields, c.Field)
	}
	if !slices.Equal(fields, []string{"title", "status", "estimate", "assignee", "repository"}) || activity[1].Changes[1].From != "backlog" ||
		activity[1].Changes[2].From != "none" || activity[1].Changes[2].To != "m" || activity[1].Changes[3].From != "Max" ||
		activity[1].Changes[4].From != "docs" || activity[1].Changes[4].To != "website" {
		t.Errorf("Activity()'s changes = %+v", activity[1].Changes)
	}

	if _, err := f.service.Update(ctx, f.max, f.acme.ID, 1, issues.Patch{Title: &title, Version: 1}); !errors.Is(err, issues.ErrChanged) {
		t.Errorf("Update() from version 1 again = %v, want %v", err, issues.ErrChanged)
	}
	same, err := f.service.Update(ctx, f.max, f.acme.ID, 1, issues.Patch{Title: &title})
	if err != nil || same.Version != 2 {
		t.Errorf("Update() that changes nothing = %+v, %v; want version 2 still", same, err)
	}
	canceled := issues.StatusCanceled
	if again, err := f.service.Update(ctx, f.max, f.acme.ID, 1, issues.Patch{Status: &canceled}); err != nil || again.ClosedAt == nil {
		t.Errorf("Update(canceled) = %+v, %v; want it closed still", again, err)
	}
	merged := issues.StatusMerged
	if open, err := f.service.Update(ctx, f.max, f.acme.ID, 1, issues.Patch{Status: &merged}); err != nil || open.ClosedAt != nil {
		t.Errorf("Update(merged) = %+v, %v; want it open", open, err)
	}
	none, unknown := issues.EstimateNone, issues.Estimate("xxl")
	if cleared, err := f.service.Update(ctx, f.max, f.acme.ID, 1, issues.Patch{Estimate: &none}); err != nil || cleared.Estimate != issues.EstimateNone {
		t.Errorf("Update(no estimate) = %+v, %v; want no estimate", cleared, err)
	}
	var estimateErr *orgs.ValidationError
	if _, err := f.service.Update(ctx, f.max, f.acme.ID, 1, issues.Patch{Estimate: &unknown}); !errors.As(err, &estimateErr) || estimateErr.Field != "estimate" {
		t.Errorf("Update() to an unknown estimate = %v, want a validation error of the estimate", err)
	}
	secret := f.secret.ID
	var verr *orgs.ValidationError
	if _, err := f.service.Update(ctx, f.max, f.acme.ID, 1, issues.Patch{RepositoryID: &secret}); !errors.As(err, &verr) {
		t.Errorf("Update() to a repository Max doesn't read = %v, want a validation error", err)
	}
	if _, err := f.service.Update(ctx, f.gwen, f.acme.ID, 1, issues.Patch{Title: &title}); !errors.Is(err, auth.ErrForbidden) {
		t.Errorf("a guest's Update() = %v, want %v", err, auth.ErrForbidden)
	}
}

func TestActivityHidesRepositories(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.create(t, f.olivia, issues.Input{Title: "Secret work", RepositoryID: f.secret.ID})
	website := f.website.ID
	if _, err := f.service.Update(ctx, f.olivia, f.acme.ID, 1, issues.Patch{RepositoryID: &website}); err != nil {
		t.Fatal(err)
	}
	issue, err := f.service.Get(ctx, f.olivia, f.acme.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	// Tasks' starts in a repository Max doesn't read are left out; those in one he reads, or in none, stay.
	for _, task := range []issues.EventTask{{Number: 1, RepoID: f.secret.ID}, {Number: 2, RepoID: f.website.ID, Branch: "feature/x"}, {Number: 3}} {
		f.store.Events[issue.ID] = append(f.store.Events[issue.ID], issues.Event{ID: uuid.New(), Kind: "issue.task_started", At: time.Now(), Task: &task})
	}
	activity, err := f.service.Activity(ctx, f.max, f.acme.ID, 1)
	if err != nil || len(activity) != 4 || activity[1].Changes[0].From != "" || activity[1].Changes[0].To != "website" ||
		activity[2].Task.Number != 2 || activity[3].Task.Number != 3 {
		t.Errorf("Max's Activity() = %+v, %v; want the move from a repository he doesn't read to website, then tasks 2 and 3", activity, err)
	}
	if activity, err := f.service.Activity(ctx, f.olivia, f.acme.ID, 1); err != nil || len(activity) != 5 {
		t.Errorf("Olivia's Activity() = %+v, %v; want every task's start", activity, err)
	}
}

func TestDelete(t *testing.T) {
	f := newFixture(t)
	ctx := context.Background()
	f.create(t, f.max, issues.Input{Title: "A mistake"})
	if err := f.service.Delete(ctx, f.max, f.acme.ID, 1, 1); !errors.Is(err, auth.ErrForbidden) {
		t.Errorf("a member's Delete() = %v, want %v", err, auth.ErrForbidden)
	}
	if err := f.service.Delete(ctx, f.olivia, f.acme.ID, 1, 2); !errors.Is(err, issues.ErrChanged) {
		t.Errorf("Delete() at version 2 = %v, want %v", err, issues.ErrChanged)
	}
	if err := f.service.Delete(ctx, f.olivia, f.acme.ID, 1, 1); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Get(ctx, f.olivia, f.acme.ID, 1); !errors.Is(err, issues.ErrNotFound) {
		t.Errorf("Get() after Delete() = %v, want %v", err, issues.ErrNotFound)
	}
}

func TestParseIdentifier(t *testing.T) {
	for in, want := range map[string]int{"ACME-42": 42, "acme-42": 42, "42": 42, " 7 ": 7, "ACME-0": 0, "ACME-": 0, "-4": 0, "a b-4": 0, "x": 0, "+4": 0} {
		got, ok := issues.ParseIdentifier(in)
		if got != want || ok != (want != 0) {
			t.Errorf("ParseIdentifier(%q) = %d, %v; want %d", in, got, ok, want)
		}
	}
}

func TestPriority(t *testing.T) {
	for _, p := range []issues.Priority{issues.PriorityNone, issues.PriorityUrgent, issues.PriorityHigh, issues.PriorityMedium, issues.PriorityLow} {
		if got, err := issues.ParsePriority(p.String()); err != nil || got != p {
			t.Errorf("ParsePriority(%q) = %v, %v", p.String(), got, err)
		}
	}
	if _, err := issues.ParsePriority("asap"); err == nil {
		t.Error("ParsePriority(asap) took it")
	}
}

func TestEstimate(t *testing.T) {
	for name, want := range map[string]issues.Estimate{"none": issues.EstimateNone, "xs": issues.EstimateXS, "s": issues.EstimateS, "m": issues.EstimateM,
		"l": issues.EstimateL, "xl": issues.EstimateXL} {
		if got, err := issues.ParseEstimate(name); err != nil || got != want || got.String() != name {
			t.Errorf("ParseEstimate(%q) = %q, %v; want %q", name, got, err, want)
		}
	}
	for _, name := range []string{"", "xxl", "M", "3"} {
		if _, err := issues.ParseEstimate(name); err == nil {
			t.Errorf("ParseEstimate(%q) took it", name)
		}
	}
}

func TestIssueKey(t *testing.T) {
	for key, ok := range map[string]bool{"ACME": true, "A": true, "A1B2C3D4E5": true, "A1B2C3D4E5F": false, "1A": false, "acme": false, "": false, "AC-ME": false} {
		if err := orgs.ValidateIssueKey(key); (err == nil) != ok {
			t.Errorf("ValidateIssueKey(%q) = %v", key, err)
		}
	}
	for slug, want := range map[string]string{"acme": "ACME", "acme-corp": "ACME", "globex-corp": "GLOBE", "2fa": "FA", "42": "ISSUE"} {
		if got := orgs.DefaultIssueKey(slug); got != want {
			t.Errorf("DefaultIssueKey(%q) = %q, want %q", slug, got, want)
		}
	}
}
