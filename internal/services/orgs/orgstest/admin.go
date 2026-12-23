package orgstest

import (
	"bytes"
	"context"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/admin"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/limits"
	"cobranch.dev/internal/services/orgs"
)

var _ admin.Store = (*Store)(nil)

// newestFirst sorts ids by their UUIDv7 order, newest first, and keeps those after `after` (uuid.Nil: all).
func newestFirst(ids []uuid.UUID, after uuid.UUID) []uuid.UUID {
	slices.SortFunc(ids, func(a, b uuid.UUID) int { return strings.Compare(b.String(), a.String()) })
	if after == uuid.Nil {
		return ids
	}
	return slices.DeleteFunc(ids, func(id uuid.UUID) bool { return id.String() >= after.String() })
}

// holds reports whether any of values holds query, in any case.
func holds(query string, values ...string) bool {
	return slices.ContainsFunc(values, func(v string) bool { return strings.Contains(strings.ToLower(v), strings.ToLower(query)) })
}

// AllOrganizations lists a page of the organizations.
func (s *Store) AllOrganizations(_ context.Context, page admin.Page) ([]admin.Organization, error) {
	var ids []uuid.UUID
	for id := range s.Orgs {
		ids = append(ids, id)
	}
	var out []admin.Organization
	for _, id := range newestFirst(ids, page.After) {
		o := s.Orgs[id]
		if holds(page.Query, o.Slug, o.Name) && len(out) < page.Limit {
			out = append(out, admin.Organization{ID: o.ID, Slug: o.Slug, Name: o.Name, CreatedAt: o.CreatedAt, Visibility: s.shown(o).Visibility, MemberCount: len(s.Memberships[id]),
				Usage: limits.Usage{Repositories: s.repositories(id), GitData: s.GitData[id]}, Own: s.Limits[id].Overrides})
		}
	}
	return out, nil
}

// AllStartProblems lists the start problems StartProblems holds, after page.After, at most page.Limit.
func (s *Store) AllStartProblems(_ context.Context, page admin.Page) ([]admin.StartProblem, error) {
	var out []admin.StartProblem
	for _, sp := range s.StartProblems {
		if bytes.Compare(sp.ID[:], page.After[:]) > 0 && len(out) < page.Limit {
			out = append(out, sp)
		}
	}
	return out, nil
}

// AllUsers lists a page of the users AddUser registered.
func (s *Store) AllUsers(_ context.Context, page admin.Page) ([]admin.User, error) {
	var ids []uuid.UUID
	for id := range s.Names {
		ids = append(ids, id)
	}
	var out []admin.User
	for _, id := range newestFirst(ids, page.After) {
		if !holds(page.Query, append([]string{s.Names[id]}, s.Emails[id]...)...) || len(out) == page.Limit {
			continue
		}
		u := admin.User{ID: id, DisplayName: s.Names[id], Username: s.Usernames[id]}
		for _, e := range s.Emails[id] {
			u.Emails = append(u.Emails, auth.Email{Email: e, Verified: true})
		}
		for _, g := range s.Grants {
			if r, ok := s.role(g.Role); ok && g.Principal == id && g.Scope == auth.ScopeInstallation {
				u.Roles = append(u.Roles, r.Name)
			}
		}
		for _, users := range s.Memberships {
			if slices.Contains(users, id) {
				u.OrganizationCount++
			}
		}
		out = append(out, u)
	}
	return out, nil
}

// VerifiedEmailHolder finds the user AddUser registered with email.
func (s *Store) VerifiedEmailHolder(_ context.Context, email string) (uuid.UUID, error) {
	for id, emails := range s.Emails {
		if slices.Contains(emails, email) {
			return id, nil
		}
	}
	return uuid.Nil, orgs.ErrNotFound
}

// CreateFor records the organization with owner its first Owner, counted against nobody.
func (s *Store) CreateFor(ctx context.Context, _, owner uuid.UUID, org orgs.Organization) error {
	return s.create(ctx, owner, org)
}

// Enter makes actor an Owner of the organization, a member first, and records the entry.
func (s *Store) Enter(_ context.Context, actor, orgID uuid.UUID, reason string, _ time.Time) error {
	if s.Fail != nil {
		return s.Fail
	}
	if _, ok := s.Orgs[orgID]; !ok {
		return orgs.ErrNotFound
	}
	if !slices.Contains(s.Memberships[orgID], actor) {
		s.Memberships[orgID] = append(s.Memberships[orgID], actor)
		s.Events = append(s.Events, "member.joined")
	}
	s.Grant(actor, auth.RoleOwner, auth.ScopeOrganization, orgID)
	s.Entered = append(s.Entered, Entry{Org: orgID, User: actor, Reason: reason})
	s.Events = append(s.Events, "org.entered")
	return nil
}

// repositories counts the organization's repositories.
func (s *Store) repositories(orgID uuid.UUID) int64 {
	var n int64
	for _, org := range s.Repos {
		if org == orgID {
			n++
		}
	}
	return n
}

// InstallationSettings reads the settings the Back-office changes.
func (s *Store) InstallationSettings(context.Context) (admin.StoredSettings, error) {
	if s.Fail != nil {
		return admin.StoredSettings{}, s.Fail
	}
	return s.Installation, nil
}

// ChangeInstallationSettings writes settings unless the stored version is no longer theirs, and bumps the version.
func (s *Store) ChangeInstallationSettings(_ context.Context, actor uuid.UUID, settings admin.StoredSettings, at time.Time) (admin.StoredSettings, error) {
	if s.Fail != nil {
		return admin.StoredSettings{}, s.Fail
	}
	if settings.Version != s.Installation.Version {
		return admin.StoredSettings{}, admin.ErrStale
	}
	settings.Version++
	settings.UpdatedAt, settings.UpdatedBy = at, actor
	s.Installation = settings
	return settings, nil
}

// OwnLimits reads the organization's own limits, at version 0 while it has none.
func (s *Store) OwnLimits(_ context.Context, orgID uuid.UUID) (admin.OwnLimits, error) {
	if s.Fail != nil {
		return admin.OwnLimits{}, s.Fail
	}
	return s.Limits[orgID], nil
}

// ChangeOwnLimits writes the organization's own limits unless their stored version is no longer own's, bumps the
// version and records the change.
func (s *Store) ChangeOwnLimits(_ context.Context, actor, orgID uuid.UUID, own admin.OwnLimits, at time.Time) (admin.OwnLimits, error) {
	if s.Fail != nil {
		return admin.OwnLimits{}, s.Fail
	}
	if own.Version != s.Limits[orgID].Version {
		return admin.OwnLimits{}, admin.ErrStale
	}
	own.Version++
	own.UpdatedAt, own.UpdatedBy = at, actor
	s.Limits[orgID] = own
	s.Events = append(s.Events, "org.limits_changed")
	return own, nil
}

// IdentityProviders lists the Back-office's providers by ID.
func (s *Store) IdentityProviders(context.Context) ([]auth.StoredProvider, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	out := make([]auth.StoredProvider, 0, len(s.Providers))
	for _, id := range slices.Sorted(maps.Keys(s.Providers)) {
		out = append(out, s.Providers[id])
	}
	return out, nil
}

// IdentityProvider finds the Back-office's provider id.
func (s *Store) IdentityProvider(_ context.Context, id string) (auth.StoredProvider, error) {
	p, ok := s.Providers[id]
	if !ok {
		return auth.StoredProvider{}, orgs.ErrNotFound
	}
	return p, nil
}

// CreateIdentityProvider adds p at version 1, unless its ID is taken.
func (s *Store) CreateIdentityProvider(_ context.Context, actor uuid.UUID, p auth.StoredProvider, at time.Time) (auth.StoredProvider, error) {
	if s.Fail != nil {
		return auth.StoredProvider{}, s.Fail
	}
	if _, taken := s.Providers[p.ID]; taken {
		return auth.StoredProvider{}, admin.ErrProviderTaken
	}
	p.Version, p.CreatedAt, p.UpdatedAt, p.UpdatedBy = 1, at, at, actor
	s.Providers[p.ID] = p
	return p, nil
}

// ChangeIdentityProvider writes p unless the stored version is no longer its, and bumps the version.
func (s *Store) ChangeIdentityProvider(_ context.Context, actor uuid.UUID, p auth.StoredProvider, at time.Time) (auth.StoredProvider, error) {
	if s.Fail != nil {
		return auth.StoredProvider{}, s.Fail
	}
	if storedProvider, ok := s.Providers[p.ID]; !ok || storedProvider.Version != p.Version {
		return auth.StoredProvider{}, admin.ErrStale
	}
	p.Version++
	p.UpdatedAt, p.UpdatedBy = at, actor
	s.Providers[p.ID] = p
	return p, nil
}

// DeleteIdentityProvider removes provider id unless its version is no longer version.
func (s *Store) DeleteIdentityProvider(_ context.Context, _ uuid.UUID, id string, version int64) error {
	if s.Fail != nil {
		return s.Fail
	}
	if storedProvider, ok := s.Providers[id]; !ok || storedProvider.Version != version {
		return admin.ErrStale
	}
	delete(s.Providers, id)
	return nil
}
