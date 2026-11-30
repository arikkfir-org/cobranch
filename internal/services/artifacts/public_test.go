package artifacts_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/artifacts"
	"cobranch.dev/internal/services/auth"
)

// publicOrganization has the installation allow public access and turns Acme public, its repositories private.
func (f *fixture) publicOrganization() {
	f.orgs.AllowPublicAccess(true)
	f.orgs.Grant(auth.AnonymousID, auth.RoleVisitor, auth.ScopeOrganization, f.acme)
}

// public turns website public too.
func (f *fixture) public() {
	f.publicOrganization()
	f.orgs.Grant(auth.AnonymousID, auth.RolePublicReader, auth.ScopeRepository, f.website)
}

// publish has Olivia open her plan to everyone.
func (f *fixture) publish(ctx context.Context) error {
	view := artifacts.ReachView
	_, err := f.service.Update(ctx, f.olivia, f.acme, f.plan.ID, artifacts.AnyVersion, artifacts.Patch{PublicAccess: &view})
	return passed(err)
}

// readsPlan answers nil when v reads the plan, and the service's error otherwise.
func (f *fixture) readsPlan(ctx context.Context, v artifacts.Viewer) error {
	_, err := f.service.Get(ctx, v, f.acme, f.plan.ID)
	return passed(err)
}

func TestPublicAudienceSetting(t *testing.T) {
	view, edit := artifacts.ReachView, artifacts.ReachEdit
	runCases(t, []serviceCase{
		{name: "the owner opens it to everyone", run: func(ctx context.Context, t *testing.T, f *fixture) error {
			if err := f.publish(ctx); err != nil {
				return err
			}
			access, err := f.service.Access(ctx, f.olivia, f.acme, f.plan.ID)
			if err == nil && access.PublicAccess != artifacts.ReachView {
				t.Errorf("public access = %q, want view", access.PublicAccess)
			}
			return passed(err)
		}},
		{name: "a reader may not", wantErr: auth.ErrForbidden, run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			_, err := f.service.Update(ctx, f.gwen, f.acme, f.report.ID, artifacts.AnyVersion, artifacts.Patch{PublicAccess: &view})
			return passed(err)
		}},
		{name: "everyone views, never edits", wantCode: "artifact.access_invalid", run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			_, err := f.service.Update(ctx, f.olivia, f.acme, f.plan.ID, artifacts.AnyVersion, artifacts.Patch{PublicAccess: &edit})
			return passed(err)
		}},
		{name: "one attached to no repository has none", wantCode: "artifact.access_invalid", run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			a, _, err := f.service.Create(ctx, f.olivia, f.acme, uuid.Nil, input("Notes"))
			if err != nil {
				return passed(err)
			}
			_, err = f.service.Update(ctx, f.olivia, f.acme, a.ID, artifacts.AnyVersion, artifacts.Patch{PublicAccess: &view})
			return passed(err)
		}},
	})
}

func TestPublicAudienceReaders(t *testing.T) {
	runCases(t, []serviceCase{
		{name: "someone from elsewhere reads it in a public repository", run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			f.public()
			if err := f.publish(ctx); err != nil {
				return err
			}
			return f.readsPlan(ctx, f.nia)
		}},
		{name: "nobody from elsewhere reads it before it is opened", wantErr: artifacts.ErrNotFound, run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			f.public()
			return f.readsPlan(ctx, f.nia)
		}},
		{name: "nobody from elsewhere reads it in a private repository", wantErr: artifacts.ErrNotFound, run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			f.publicOrganization()
			if err := f.publish(ctx); err != nil {
				return err
			}
			return f.readsPlan(ctx, f.nia)
		}},
		{name: "nobody from elsewhere reads it while the installation forbids public access", wantErr: artifacts.ErrNotFound,
			run: func(ctx context.Context, _ *testing.T, f *fixture) error {
				f.public()
				if err := f.publish(ctx); err != nil {
					return err
				}
				f.orgs.AllowPublicAccess(false)
				return f.readsPlan(ctx, f.nia)
			}},
		{name: "a reader from elsewhere doesn't learn who else reaches it", wantErr: artifacts.ErrNotFound,
			run: func(ctx context.Context, _ *testing.T, f *fixture) error {
				f.public()
				if err := f.publish(ctx); err != nil {
					return err
				}
				_, err := f.service.Access(ctx, f.nia, f.acme, f.plan.ID)
				return passed(err)
			}},
		{name: "nor changes it", wantErr: auth.ErrForbidden, run: func(ctx context.Context, _ *testing.T, f *fixture) error {
			f.public()
			if err := f.publish(ctx); err != nil {
				return err
			}
			title := "Mine"
			_, err := f.service.Update(ctx, f.nia, f.acme, f.plan.ID, artifacts.AnyVersion, artifacts.Patch{Title: &title})
			return passed(err)
		}},
	})
}

func TestPublicAudienceLists(t *testing.T) {
	f := newFixture(t)
	f.public()
	if err := f.publish(t.Context()); err != nil {
		t.Fatal(err)
	}
	listed, err := f.service.List(t.Context(), f.nia, f.acme, f.website, "")
	if err != nil {
		t.Fatal(err)
	}
	ids := make([]uuid.UUID, 0, len(listed))
	for _, a := range listed {
		ids = append(ids, a.ID)
		if !slices.Equal(a.Permissions, []string{artifacts.PermList, artifacts.PermRead}) {
			t.Errorf("%s: permissions = %v, want artifacts.list and artifacts.read", a.Title, a.Permissions)
		}
	}
	if !slices.Equal(ids, []uuid.UUID{f.plan.ID}) {
		t.Errorf("listed %v, want the plan alone, not the report its repository's readers view", ids)
	}
	own, err := f.service.List(t.Context(), f.olivia, f.acme, f.website, "")
	if err != nil {
		t.Fatal(err)
	}
	if len(own) != 2 {
		t.Errorf("Olivia lists %d artifacts, want both, each once", len(own))
	}
}

// TestPublicAudienceListsInTheOrganization checks that a visitor, who sees a public organization without reading it,
// lists its public artifacts there, and nothing at a private organization.
func TestPublicAudienceListsInTheOrganization(t *testing.T) {
	anyone := artifacts.Viewer{Principal: auth.Anonymous}
	f := newFixture(t)
	if _, err := f.service.ListOrganization(t.Context(), anyone, f.acme, artifacts.Filter{}); !errors.Is(err, artifacts.ErrNotFound) {
		t.Errorf("ListOrganization() of a private organization = %v, want %v", err, artifacts.ErrNotFound)
	}
	f.public()
	if err := f.publish(t.Context()); err != nil {
		t.Fatal(err)
	}
	listed, err := f.service.ListOrganization(t.Context(), anyone, f.acme, artifacts.Filter{})
	if err != nil || len(listed) != 1 || listed[0].ID != f.plan.ID {
		t.Errorf("ListOrganization() = %+v, %v; want the plan alone", listed, err)
	}
}
