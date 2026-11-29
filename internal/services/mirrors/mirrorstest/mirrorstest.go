// Package mirrorstest holds a fake of the mirrors domain's port, for the tests of its service and of the adapters
// that serve it: a Store in memory over an orgstest.Store, which keeps the repositories, the secrets and the grants
// the authorizer reads.
package mirrorstest

import (
	"context"
	"fmt"
	"maps"
	"slices"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/orgs/orgstest"
)

// Store is a mirrors.Store in memory. Its repositories, secrets and grants are Orgs', so one authorizer over Orgs
// reads what it grants. Fail, when set, fails every write, and BeforeChange, when set, runs as each Change starts, as
// what else changes a mirror between its read and its write does.
type Store struct {
	Orgs *orgstest.Store
	// Mirrors holds the mirrors in the order they were added.
	Mirrors      []mirrors.Mirror
	Events       []string
	Fail         error
	BeforeChange func()
	// Plans holds the plan each waiting mirror waits on.
	Plans map[uuid.UUID]mirrors.AwaitedPlan
	// History holds each mirror's past syncs, newest first.
	History map[uuid.UUID][]mirrors.PastSync
	// Cleared, when set, says whether a repository's newest publication check is clean, which its public mirrors wait
	// for; without it, none is.
	Cleared func(ctx context.Context, repoID uuid.UUID) bool
	// Now is the time the store writes.
	Now time.Time
	// Allowed is what the installation allows of mirrors.
	Allowed mirrors.Policy
	// App is the installation's GitHub App, sealed by authtest.Sealer; nil while it has none.
	App *mirrors.SealedGitHubApp
	// Linked holds the organization that linked each installation of the GitHub App.
	Linked map[int64]uuid.UUID
	// Unchecked is how many repositories have a public mirror that waits for a publication check nothing started.
	Unchecked int64
}

var _ mirrors.Store = (*Store)(nil)

// NewStore returns an empty Store over orgs.
func NewStore(o *orgstest.Store) *Store {
	return &Store{Orgs: o, Now: time.Date(2026, 11, 28, 9, 0, 0, 0, time.UTC)}
}

// Add records a mirror as it stands.
func (s *Store) Add(m mirrors.Mirror) {
	if m.Version == 0 {
		m.Version = 1
	}
	s.Mirrors = append(s.Mirrors, m)
}

// List lists the repository's mirrors, oldest first.
func (s *Store) List(_ context.Context, orgID, repoID uuid.UUID) ([]mirrors.Mirror, error) {
	var out []mirrors.Mirror
	for _, m := range s.Mirrors {
		if m.OrgID == orgID && m.RepoID == repoID {
			out = append(out, m)
		}
	}
	return out, nil
}

// index finds the mirror with id among Mirrors, or -1.
func (s *Store) index(id uuid.UUID) int {
	return slices.IndexFunc(s.Mirrors, func(m mirrors.Mirror) bool { return m.ID == id })
}

// Get finds a mirror.
func (s *Store) Get(_ context.Context, id uuid.UUID) (mirrors.Mirror, error) {
	i := s.index(id)
	if i < 0 {
		return mirrors.Mirror{}, mirrors.ErrNotFound
	}
	return s.Mirrors[i], nil
}

// Credential finds a secret of the organization's among Orgs'.
func (s *Store) Credential(_ context.Context, orgID, secretID uuid.UUID) (mirrors.Credential, error) {
	place, ok := s.Orgs.Secrets[secretID]
	if !ok || place[0] != orgID {
		return mirrors.Credential{}, mirrors.ErrNotFound
	}
	return mirrors.Credential{ID: secretID, RepoID: place[1]}, nil
}

// taken reports whether another mirror of m's repository is on its remote.
func (s *Store) taken(m mirrors.Mirror) bool {
	return slices.ContainsFunc(s.Mirrors, func(other mirrors.Mirror) bool {
		return other.ID != m.ID && other.RepoID == m.RepoID && other.URL == m.URL
	})
}

// Policy answers what the installation allows of mirrors: Allowed.
func (s *Store) Policy(context.Context) (mirrors.Policy, error) {
	return s.Allowed, nil
}

// GitHubApp answers App: mirrors.ErrNoGitHubApp while it is nil.
func (s *Store) GitHubApp(context.Context) (mirrors.SealedGitHubApp, error) {
	if s.App == nil {
		return mirrors.SealedGitHubApp{}, mirrors.ErrNoGitHubApp
	}
	return *s.App, nil
}

// CreateOnGitHub links the installation to the mirror's organization, unless another did, and writes the mirror as
// Create does, once no other mirror is on its GitHub repository.
func (s *Store) CreateOnGitHub(ctx context.Context, actor uuid.UUID, m mirrors.Mirror, installation mirrors.GitHubInstallation, limit int) (mirrors.Mirror, error) {
	if org, linked := s.Linked[installation.ID]; linked && org != m.OrgID {
		return mirrors.Mirror{}, mirrors.ErrGitHubInstallationTaken
	}
	if slices.ContainsFunc(s.Mirrors, func(other mirrors.Mirror) bool { return other.GitHubRepositoryID == m.GitHubRepositoryID }) {
		return mirrors.Mirror{}, mirrors.ErrGitHubRepositoryTaken
	}
	created, err := s.Create(ctx, actor, m, false, limit)
	if err != nil {
		return mirrors.Mirror{}, err
	}
	if s.Linked == nil {
		s.Linked = map[int64]uuid.UUID{}
	}
	s.Linked[installation.ID] = m.OrgID
	return created, nil
}

// Create writes the mirror and, when granted, grants its principal Secret reader on its secret.
func (s *Store) Create(ctx context.Context, actor uuid.UUID, m mirrors.Mirror, granted bool, limit int) (mirrors.Mirror, error) {
	list, _ := s.List(ctx, m.OrgID, m.RepoID)
	switch {
	case s.Fail != nil:
		return mirrors.Mirror{}, s.Fail
	case s.Orgs.Repos[m.RepoID] != m.OrgID:
		return mirrors.Mirror{}, mirrors.ErrNotFound
	case len(list) >= limit:
		return mirrors.Mirror{}, mirrors.ErrTooMany
	case s.taken(m):
		return mirrors.Mirror{}, mirrors.ErrURLTaken
	}
	m.Version, m.CreatedBy, m.CreatedAt, m.UpdatedBy, m.UpdatedAt = 1, actor, s.Now, actor, s.Now
	m.State, m.Sync, m.Protection = mirrors.StateActive, mirrors.SyncPending, mirrors.ProtectionUnverified
	m.PublicationCleared = s.cleared(ctx, m)
	s.Mirrors = append(s.Mirrors, m)
	if granted {
		s.Orgs.Grant(m.PrincipalID, auth.RoleSecretReader, auth.ScopeSecret, m.SecretID)
	}
	s.Events = append(s.Events, "mirror.created")
	return m, nil
}

// cleared reports whether m may publish its repository: on a private remote, or once Cleared says its repository's
// newest check is clean.
func (s *Store) cleared(ctx context.Context, m mirrors.Mirror) bool {
	return m.Visibility != mirrors.VisibilityPublic || (s.Cleared != nil && s.Cleared(ctx, m.RepoID))
}

// Change writes what m sets of the mirror, and with a new aim takes its principal's grants and, with GrantMade,
// grants it its secret.
func (s *Store) Change(ctx context.Context, actor uuid.UUID, version int64, m mirrors.Mirror, grant mirrors.Grant) (mirrors.Mirror, error) {
	if s.BeforeChange != nil {
		s.BeforeChange()
	}
	i := s.index(m.ID)
	switch {
	case s.Fail != nil:
		return mirrors.Mirror{}, s.Fail
	case i < 0:
		return mirrors.Mirror{}, mirrors.ErrNotFound
	case version != mirrors.AnyVersion && version != s.Mirrors[i].Version:
		return mirrors.Mirror{}, mirrors.ErrChanged
	case s.taken(m):
		return mirrors.Mirror{}, mirrors.ErrURLTaken
	}
	out := s.Mirrors[i]
	if out.URL != m.URL {
		out.SyncedAt, out.CheckedAt, out.Protection, out.ProtectionReason = time.Time{}, time.Time{}, mirrors.ProtectionUnverified, ""
	}
	out.URL, out.Username, out.SecretID, out.SSHHostKey, out.CACertificate = m.URL, m.Username, m.SecretID, m.SSHHostKey, m.CACertificate
	out.Visibility, out.OnDrift, out.State = m.Visibility, m.OnDrift, m.State
	out.PublicationCleared = s.cleared(ctx, out)
	out.Version, out.UpdatedBy, out.UpdatedAt = out.Version+1, actor, s.Now
	if grant != mirrors.GrantKept {
		out.Sync, out.SyncReason = mirrors.SyncPending, ""
		s.Orgs.Grants = slices.DeleteFunc(s.Orgs.Grants, func(g orgstest.Grant) bool { return g.Principal == out.PrincipalID && g.Scope == auth.ScopeSecret })
	}
	if grant == mirrors.GrantMade {
		s.Orgs.Grant(out.PrincipalID, auth.RoleSecretReader, auth.ScopeSecret, out.SecretID)
	}
	s.Mirrors[i] = out
	s.Events = append(s.Events, "mirror.changed")
	return out, nil
}

// Delete deletes the mirror and the grants its principal holds.
func (s *Store) Delete(_ context.Context, _ uuid.UUID, id uuid.UUID, version int64) error {
	i := s.index(id)
	switch {
	case s.Fail != nil:
		return s.Fail
	case i < 0:
		return mirrors.ErrNotFound
	case version != mirrors.AnyVersion && version != s.Mirrors[i].Version:
		return mirrors.ErrChanged
	}
	principalID := s.Mirrors[i].PrincipalID
	s.Orgs.Grants = slices.DeleteFunc(s.Orgs.Grants, func(g orgstest.Grant) bool { return g.Principal == principalID })
	s.Mirrors = slices.Delete(s.Mirrors, i, i+1)
	s.Events = append(s.Events, "mirror.deleted")
	return nil
}

// Transact runs fn, and puts the mirrors, their events, the installations' links and the grants back as they were
// when it fails.
func (s *Store) Transact(ctx context.Context, _ uuid.UUID, fn func(ctx context.Context) error) error {
	saved, events, linked, grants := slices.Clone(s.Mirrors), slices.Clone(s.Events), maps.Clone(s.Linked), slices.Clone(s.Orgs.Grants)
	if err := fn(ctx); err != nil {
		s.Mirrors, s.Events, s.Linked, s.Orgs.Grants = saved, events, linked, grants
		return err
	}
	return nil
}

// StartPublicationChecks answers Unchecked, as the checks it started, and leaves none unchecked, or fails with Fail.
func (s *Store) StartPublicationChecks(context.Context) (int64, error) {
	if s.Fail != nil {
		return 0, s.Fail
	}
	startedCount := s.Unchecked
	s.Unchecked = 0
	return startedCount, nil
}

// MarkDeleting turns the mirror deleting, due its removal.
func (s *Store) MarkDeleting(_ context.Context, actor uuid.UUID, id uuid.UUID, version int64) error {
	i := s.index(id)
	switch {
	case s.Fail != nil:
		return s.Fail
	case i < 0:
		return mirrors.ErrNotFound
	case version != mirrors.AnyVersion && version != s.Mirrors[i].Version:
		return mirrors.ErrChanged
	}
	m := &s.Mirrors[i]
	m.State, m.Sync, m.SyncReason, m.UpdatedBy, m.UpdatedAt = mirrors.StateDeleting, mirrors.SyncPending, "", actor, s.Now
	m.Version++
	delete(s.Plans, id)
	s.Events = append(s.Events, "mirror.deleted")
	return nil
}

// Syncs lists the mirror's history from History, which holds it newest first, from before.
func (s *Store) Syncs(_ context.Context, id uuid.UUID, before mirrors.SyncCursor, limit int) ([]mirrors.PastSync, error) {
	list := s.History[id]
	if i := slices.IndexFunc(list, func(p mirrors.PastSync) bool { return p.ID == before.ID }); i >= 0 {
		list = list[i+1:]
	}
	return list[:min(len(list), limit)], nil
}

// Plan reads the plan the mirror waits on.
func (s *Store) Plan(_ context.Context, id uuid.UUID) (mirrors.AwaitedPlan, error) {
	if s.index(id) < 0 {
		return mirrors.AwaitedPlan{}, mirrors.ErrNotFound
	}
	return s.Plans[id], nil
}

// Sync makes the mirror due, and a waiting one active when planID is its plan's.
func (s *Store) Sync(_ context.Context, actor uuid.UUID, id uuid.UUID, planID string) (mirrors.Mirror, error) {
	i := s.index(id)
	switch {
	case s.Fail != nil:
		return mirrors.Mirror{}, s.Fail
	case i < 0:
		return mirrors.Mirror{}, mirrors.ErrNotFound
	case s.Mirrors[i].State == mirrors.StatePaused:
		return mirrors.Mirror{}, mirrors.ErrPaused
	case s.Mirrors[i].State == mirrors.StateWaiting && s.Plans[id].ID != planID:
		return mirrors.Mirror{}, mirrors.ErrPlanChanged
	}
	delete(s.Plans, id)
	m := &s.Mirrors[i]
	m.State, m.Sync, m.SyncReason, m.UpdatedBy, m.UpdatedAt = mirrors.StateActive, mirrors.SyncPending, "", actor, s.Now
	m.Version++
	s.Events = append(s.Events, "mirror.sync_requested")
	return *m, nil
}

// GitHub is a mirrors.GitHub in memory: the accounts that gave each code, the App's installations and the
// repositories they cover. Fail, when set, fails every call, ProtectErr every protection and ReleaseErr every release.
type GitHub struct {
	// Codes holds the account that gave each authorization code.
	Codes map[string]mirrors.GitHubAccount
	// Installations holds the installation that covers each repository, by owner/name.
	Installations map[string]mirrors.GitHubInstallation
	// Repositories holds each repository by owner/name, and Permissions what each login holds on it.
	Repositories map[string]mirrors.GitHubRepository
	Permissions  map[string]map[string]string
	// Tokens holds the repository each token was minted for, in order.
	Tokens []int64
	Fail   error
	// Protected holds what each protection set, by repository ID, and Loosened what the next one finds loosened.
	Protected  map[int64]mirrors.GitHubProtection
	Loosened   []string
	ProtectErr error
	// PrivacyReads counts the reads of a repository's privacy, which fail with PrivateErr while it is set, from read
	// PrivateErrFrom on (counting from 1), or every read while that is 0.
	PrivacyReads   int
	PrivateErr     error
	PrivateErrFrom int
	// Released holds what each release asked, by repository ID.
	Released   map[int64]mirrors.GitHubRelease
	ReleaseErr error
}

var _ mirrors.GitHub = (*GitHub)(nil)

// NewGitHub returns a GitHub on which the account login installed the App, as installation, on the repository
// owner/name it administers, which it numbers repositoryID, and gave code.
func NewGitHub(code, login, owner, name string, installation, repositoryID int64) *GitHub {
	account := mirrors.GitHubAccount{ID: 1, Login: login, Type: "User"}
	fullName := owner + "/" + name
	return &GitHub{
		Codes:         map[string]mirrors.GitHubAccount{code: account},
		Installations: map[string]mirrors.GitHubInstallation{fullName: {ID: installation, Account: mirrors.GitHubAccount{ID: 2, Login: owner, Type: "Organization"}}},
		Repositories:  map[string]mirrors.GitHubRepository{fullName: {ID: repositoryID, FullName: fullName, Private: true}},
		Permissions:   map[string]map[string]string{fullName: {login: "admin"}},
	}
}

// Installation finds the installation that covers owner/name.
func (g *GitHub) Installation(_ context.Context, _ mirrors.GitHubApp, owner, name string) (mirrors.GitHubInstallation, error) {
	if g.Fail != nil {
		return mirrors.GitHubInstallation{}, g.Fail
	}
	installation, ok := g.Installations[owner+"/"+name]
	if !ok {
		return mirrors.GitHubInstallation{}, mirrors.ErrGitHubNotInstalled
	}
	return installation, nil
}

// Authorized answers the account that gave code.
func (g *GitHub) Authorized(_ context.Context, _ mirrors.GitHubApp, code string) (mirrors.GitHubAccount, error) {
	if g.Fail != nil {
		return mirrors.GitHubAccount{}, g.Fail
	}
	account, ok := g.Codes[code]
	if !ok {
		return mirrors.GitHubAccount{}, mirrors.ErrGitHubUnauthorized
	}
	return account, nil
}

// Repository reads owner/name through the installation that covers it, with what login holds on it.
func (g *GitHub) Repository(_ context.Context, _ mirrors.GitHubApp, installationID int64, owner, name, login string) (mirrors.GitHubRepository, error) {
	fullName := owner + "/" + name
	repo, ok := g.Repositories[fullName]
	switch {
	case g.Fail != nil:
		return mirrors.GitHubRepository{}, g.Fail
	case !ok || g.Installations[fullName].ID != installationID:
		return mirrors.GitHubRepository{}, mirrors.ErrGitHubNotInstalled
	}
	repo.Permission = g.Permissions[fullName][login]
	if repo.Permission == "" {
		repo.Permission = "none"
	}
	return repo, nil
}

// Token mints a token for the repository, while an installation covers it.
func (g *GitHub) Token(_ context.Context, _ mirrors.GitHubApp, installationID, repositoryID int64) (string, error) {
	if g.Fail != nil {
		return "", g.Fail
	}
	for fullName, repo := range g.Repositories {
		if repo.ID == repositoryID && g.Installations[fullName].ID == installationID {
			g.Tokens = append(g.Tokens, repositoryID)
			return fmt.Sprintf("ghs_token_%d", repositoryID), nil
		}
	}
	return "", mirrors.ErrGitHubNotInstalled
}

// Private reports whether the repository is private, while an installation covers it.
func (g *GitHub) Private(_ context.Context, _ mirrors.GitHubApp, installationID, repositoryID int64) (bool, error) {
	g.PrivacyReads++
	switch {
	case g.Fail != nil:
		return false, g.Fail
	case g.PrivateErr != nil && g.PrivacyReads >= g.PrivateErrFrom:
		return false, g.PrivateErr
	}
	for fullName, repo := range g.Repositories {
		if repo.ID == repositoryID && g.Installations[fullName].ID == installationID {
			return repo.Private, nil
		}
	}
	return false, mirrors.ErrGitHubNotInstalled
}

// Protect records what it sets the repository to, and makes it private when want says so, while an installation
// covers it; it answers Loosened.
func (g *GitHub) Protect(_ context.Context, _ mirrors.GitHubApp, installationID, repositoryID int64, want mirrors.GitHubProtection) ([]string, error) {
	switch {
	case g.Fail != nil:
		return nil, g.Fail
	case g.ProtectErr != nil:
		return nil, g.ProtectErr
	}
	for fullName, repo := range g.Repositories {
		if repo.ID == repositoryID && g.Installations[fullName].ID == installationID {
			if g.Protected == nil {
				g.Protected = map[int64]mirrors.GitHubProtection{}
			}
			g.Protected[repositoryID] = want
			if want.Private {
				repo.Private = true
				g.Repositories[fullName] = repo
			}
			return g.Loosened, nil
		}
	}
	return nil, mirrors.ErrGitHubNotInstalled
}

// Release records what it asked of the repository, while an installation covers it.
func (g *GitHub) Release(_ context.Context, _ mirrors.GitHubApp, installationID, repositoryID int64, release mirrors.GitHubRelease) error {
	switch {
	case g.Fail != nil:
		return g.Fail
	case g.ReleaseErr != nil:
		return g.ReleaseErr
	}
	for fullName, repo := range g.Repositories {
		if repo.ID == repositoryID && g.Installations[fullName].ID == installationID {
			if g.Released == nil {
				g.Released = map[int64]mirrors.GitHubRelease{}
			}
			g.Released[repositoryID] = release
			return nil
		}
	}
	return mirrors.ErrGitHubNotInstalled
}

// SealedApp is a GitHub App sealed as authtest.Sealer seals, with the client ID and secret given.
func SealedApp(clientID, clientSecret string) *mirrors.SealedGitHubApp {
	return &mirrors.SealedGitHubApp{ID: 42, Slug: "cobranch-test", ClientID: clientID,
		SealedClientSecret: []byte("sealed:" + mirrors.GitHubAppSecretAbout + ":" + clientSecret),
		SealedPrivateKey:   []byte("sealed:" + mirrors.GitHubAppKeyAbout + ":-----BEGIN RSA PRIVATE KEY-----")}
}
