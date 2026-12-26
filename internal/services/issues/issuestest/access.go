package issuestest

import (
	"context"
	"slices"
	"strings"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/issues"
	"cobranch.dev/internal/services/orgs/orgstest"
)

// Grants lists the roles principals hold on the issue itself, as the organizations' fake keeps them, by display name.
func (s *Store) Grants(_ context.Context, orgID, issueID uuid.UUID) ([]issues.Grant, error) {
	var out []issues.Grant
	for _, g := range s.Orgs.Grants {
		if g.Scope != auth.ScopeIssue || g.ScopeID != issueID {
			continue
		}
		role, _ := issues.RoleOf(g.Role)            // Share grants no other
		grantee, _ := s.grantee(orgID, g.Principal) // whoever isn't there anymore shows without a name
		out = append(out, issues.Grant{Principal: grantee, Role: role})
	}
	slices.SortFunc(out, func(a, b issues.Grant) int { return strings.Compare(a.Principal.DisplayName, b.Principal.DisplayName) })
	return out, nil
}

// Grantee finds one of the organization's members, or an agent or an API key of its own.
func (s *Store) Grantee(_ context.Context, orgID, principalID uuid.UUID) (issues.Grantee, error) {
	grantee, ok := s.grantee(orgID, principalID)
	if !ok {
		return issues.Grantee{}, issues.ErrGranteeNotFound
	}
	return grantee, nil
}

func (s *Store) grantee(orgID, principalID uuid.UUID) (issues.Grantee, bool) {
	grantee := issues.Grantee{ID: principalID, Kind: auth.KindUser, DisplayName: s.Orgs.Names[principalID], Username: s.Orgs.Usernames[principalID]}
	if key, ok := s.Orgs.Keys[principalID]; ok {
		grantee.Kind, grantee.DisplayName = auth.KindAPIKey, key.Name
		return grantee, key.OrgID == orgID
	}
	if s.Agents[principalID] == orgID || s.Orgs.AgentOrgs[principalID] == orgID {
		grantee.Kind = auth.KindAgent
		return grantee, true
	}
	return grantee, slices.Contains(s.Orgs.Memberships[orgID], principalID)
}

// Share gives the principal the role on the issue, in place of any it held there.
func (s *Store) Share(_ context.Context, _ uuid.UUID, issue issues.Issue, principalID, roleID uuid.UUID) error {
	if s.Fail != nil {
		return s.Fail
	}
	s.takeGrants(issue.ID, principalID)
	s.Orgs.Grants = append(s.Orgs.Grants, orgstest.Grant{Principal: principalID, Role: roleID, Scope: auth.ScopeIssue, ScopeID: issue.ID})
	s.Orgs.Events = append(s.Orgs.Events, "issue.shared")
	return nil
}

// Unshare takes the role the principal holds on the issue itself.
func (s *Store) Unshare(_ context.Context, _ uuid.UUID, issue issues.Issue, principalID uuid.UUID) error {
	if s.Fail != nil {
		return s.Fail
	}
	if !s.takeGrants(issue.ID, principalID) {
		return issues.ErrGranteeNotFound
	}
	s.Orgs.Events = append(s.Orgs.Events, "issue.unshared")
	return nil
}

// takeGrants takes what principalID holds on the issue itself, or what anyone does for uuid.Nil, and reports whether
// there was anything.
func (s *Store) takeGrants(issueID, principalID uuid.UUID) bool {
	grantCount := len(s.Orgs.Grants)
	s.Orgs.Grants = slices.DeleteFunc(s.Orgs.Grants, func(g orgstest.Grant) bool {
		return g.Scope == auth.ScopeIssue && g.ScopeID == issueID && (principalID == uuid.Nil || g.Principal == principalID)
	})
	return len(s.Orgs.Grants) < grantCount
}

// Tallies counts the issues of issueIDs that are in an epic, by the epic and then by repository, as the database does.
func (s *Store) Tallies(_ context.Context, orgID uuid.UUID, issueIDs []uuid.UUID) (map[uuid.UUID][]issues.Tally, error) {
	out := map[uuid.UUID][]issues.Tally{}
	for _, i := range s.Issues {
		if i.OrgID == orgID && i.Epic != nil && slices.Contains(issueIDs, i.ID) {
			out[i.Epic.ID] = tallied(out[i.Epic.ID], i)
		}
	}
	return out, nil
}
