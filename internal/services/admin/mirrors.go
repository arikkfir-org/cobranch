package admin

import (
	"context"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/mirrors"
	"cobranch.dev/internal/services/orgs"
)

// GitHubApp is the installation's GitHub App, which people install on the repositories they mirror to: its ID and
// its slug, as GitHub names it in https://github.com/apps/<slug>.
type GitHubApp struct {
	ID   int64
	Slug string
}

// StoredGitHubApp is the installation's GitHub App as the database keeps it: with its private key, sealed with the
// installation's secrets key.
type StoredGitHubApp struct {
	GitHubApp
	SealedKey []byte
}

// GitHubAppChange sets the installation's GitHub App. PrivateKey is the PEM GitHub gave for it; empty keeps the key
// of the App the installation already has, when ID still names it.
type GitHubAppChange struct {
	ID         int64
	Slug       string
	PrivateKey string
}

// GitHubAppKeyAbout is what the GitHub App's private key is sealed for.
const GitHubAppKeyAbout = "installation_settings/github_app_private_key"

// maxPrivateKey is the longest private key the settings take: an 8192-bit RSA key in PEM is under 7 KB.
const maxPrivateKey = 16 << 10

var (
	// hostPattern is a lowercase host name: a DNS name of one label or more.
	hostPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$`)
	// appSlugPattern is a GitHub App's slug.
	appSlugPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,98}[a-z0-9])?$`)
)

// appliedMirrors is what an administrator allows of mirrors once change is made to stored, or the refusal of a value
// that isn't one.
func appliedMirrors(stored mirrors.Policy, change SettingsChange) (mirrors.Policy, error) {
	next := stored
	if change.MirrorsForbidden != nil {
		next.Forbidden = *change.MirrorsForbidden
	}
	if change.MirrorHosts != nil {
		hosts, err := normalizeHosts(*change.MirrorHosts)
		if err != nil {
			return stored, err
		}
		next.Hosts = hosts
	}
	if change.MirrorsPerRepository != nil {
		if *change.MirrorsPerRepository < 1 || *change.MirrorsPerRepository > mirrors.MaxPerRepositoryLimit {
			return stored, &orgs.ValidationError{Field: "mirrorsPerRepository", Code: "mirrors_per_repository.invalid",
				Message: fmt.Sprintf("a repository keeps 1 to %d mirrors", mirrors.MaxPerRepositoryLimit)}
		}
		next.MaxPerRepository = int(*change.MirrorsPerRepository)
	}
	return next, nil
}

// normalizeHosts lowercases and trims hosts, drops empty and repeated ones and sorts them, or refuses one that isn't a
// host name, or more than mirrors.MaxPolicyHosts.
func normalizeHosts(hosts []string) ([]string, error) {
	out := make([]string, 0, len(hosts))
	for _, h := range hosts {
		h = strings.ToLower(strings.TrimSpace(h))
		switch {
		case h == "" || slices.Contains(out, h):
			continue
		case len(h) > 253 || !hostPattern.MatchString(h):
			return nil, &orgs.ValidationError{Field: "mirrorHosts", Code: "mirror_host.invalid",
				Message: fmt.Sprintf("%q isn't a host, such as github.com: no scheme, port or path", h)}
		}
		out = append(out, h)
	}
	if len(out) > mirrors.MaxPolicyHosts {
		return nil, &orgs.ValidationError{Field: "mirrorHosts", Code: "mirror_hosts.too_many", Message: fmt.Sprintf("list at most %d hosts", mirrors.MaxPolicyHosts)}
	}
	slices.Sort(out)
	return out, nil
}

// appliedGitHubApp is the installation's GitHub App once change is made to stored: its private key checked and
// sealed, or stored's kept when change gives none for the same App. It refuses an ID, a slug or a key that isn't one,
// and ErrNoSecretsKey when the installation has no key to seal with.
func (s *Service) appliedGitHubApp(stored *StoredGitHubApp, change GitHubAppChange) (*StoredGitHubApp, error) {
	slug := strings.ToLower(strings.TrimSpace(change.Slug))
	switch {
	case change.ID <= 0:
		return nil, &orgs.ValidationError{Field: "githubApp.id", Code: "github_app.id_invalid", Message: "the App ID is the number GitHub shows on the App's settings page"}
	case !appSlugPattern.MatchString(slug):
		return nil, &orgs.ValidationError{Field: "githubApp.slug", Code: "github_app.slug_invalid",
			Message: "the slug is the App's name in its public link, github.com/apps/<slug>"}
	}
	next := &StoredGitHubApp{GitHubApp: GitHubApp{ID: change.ID, Slug: slug}}
	if strings.TrimSpace(change.PrivateKey) == "" {
		if stored == nil || stored.ID != change.ID {
			return nil, &orgs.ValidationError{Field: "githubApp.privateKey", Code: "github_app.private_key_required",
				Message: "a new App needs its private key, the .pem file GitHub generates on the App's settings page"}
		}
		next.SealedKey = stored.SealedKey
		return next, nil
	}
	if err := validPrivateKey(change.PrivateKey); err != nil {
		return nil, err
	}
	if s.providers.Sealer == nil {
		return nil, ErrNoSecretsKey
	}
	sealed, err := s.providers.Sealer.Seal([]byte(strings.TrimSpace(change.PrivateKey)+"\n"), GitHubAppKeyAbout)
	if err != nil {
		return nil, fmt.Errorf("sealing the GitHub App's private key: %w", err)
	}
	next.SealedKey = sealed
	return next, nil
}

// validPrivateKey refuses a private key that isn't one PEM block holding an RSA key, as GitHub generates them, without
// repeating any of it.
func validPrivateKey(key string) error {
	refusal := &orgs.ValidationError{Field: "githubApp.privateKey", Code: "github_app.private_key_invalid",
		Message: "the private key is the whole .pem file GitHub generated: one RSA private key"}
	if len(key) > maxPrivateKey {
		return refusal
	}
	block, rest := pem.Decode([]byte(strings.TrimSpace(key)))
	if block == nil || len(strings.TrimSpace(string(rest))) != 0 {
		return refusal
	}
	if _, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return refusal
	}
	if _, ok := parsed.(*rsa.PrivateKey); !ok {
		return refusal
	}
	return nil
}

// RemoveGitHubApp forgets the installation's GitHub App, with its key, unless the settings changed since the caller
// read them, as their fingerprint match says (* for any): then ErrStale. Mirrors on GitHub then sync as plain Git
// does, or fail until an App is set again. It takes installation.manage.
func (s *Service) RemoveGitHubApp(ctx context.Context, v auth.User, match string) (Settings, error) {
	if err := s.require(ctx, v, PermManage); err != nil {
		return Settings{}, err
	}
	storedSettings, err := s.store.InstallationSettings(ctx)
	if err != nil {
		return Settings{}, fmt.Errorf("reading the settings: %w", err)
	}
	if match != "*" && s.show(storedSettings).Fingerprint() != match {
		return Settings{}, ErrStale
	}
	if storedSettings.GitHubApp == nil {
		return s.show(storedSettings), nil
	}
	storedSettings.GitHubApp = nil
	writtenSettings, err := s.store.ChangeInstallationSettings(ctx, v.ID, storedSettings, s.now())
	if err != nil {
		if errors.Is(err, ErrStale) {
			return Settings{}, ErrStale
		}
		return Settings{}, fmt.Errorf("removing the GitHub App: %w", err)
	}
	return s.show(writtenSettings), nil
}
