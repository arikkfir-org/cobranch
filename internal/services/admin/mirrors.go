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

// GitHubApp is the installation's GitHub App, which people install on the repositories they mirror to: its ID, its
// slug, as GitHub names it in https://github.com/apps/<slug>, and its OAuth client's ID, which learns who installs it.
type GitHubApp struct {
	ID       int64
	Slug     string
	ClientID string
}

// StoredGitHubApp is the installation's GitHub App as the database keeps it: with its private key and its client's
// secret, sealed with the installation's secrets key.
type StoredGitHubApp struct {
	GitHubApp
	SealedKey          []byte
	SealedClientSecret []byte
}

// GitHubAppChange sets the installation's GitHub App. PrivateKey is the PEM GitHub gave for it and ClientSecret its
// OAuth client's secret; each empty keeps the one the installation already has, when ID still names its App.
type GitHubAppChange struct {
	ID           int64
	Slug         string
	ClientID     string
	ClientSecret string
	PrivateKey   string
}

// GitHubAppKeyAbout and GitHubAppSecretAbout are what the GitHub App's private key and its client's secret are sealed
// for.
const (
	GitHubAppKeyAbout    = mirrors.GitHubAppKeyAbout
	GitHubAppSecretAbout = mirrors.GitHubAppSecretAbout
)

// maxPrivateKey is the longest private key the settings take: an 8192-bit RSA key in PEM is under 7 KB.
const maxPrivateKey = 16 << 10

// maxAppClientSecret is the longest client secret the App's settings take; GitHub's are 40 characters.
const maxAppClientSecret = 200

var (
	// hostPattern is a lowercase host name: a DNS name of one label or more.
	hostPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?(?:\.[a-z0-9](?:[a-z0-9-]{0,61}[a-z0-9])?)*$`)
	// appSlugPattern is a GitHub App's slug.
	appSlugPattern = regexp.MustCompile(`^[a-z0-9](?:[a-z0-9-]{0,98}[a-z0-9])?$`)
	// clientIDPattern is a GitHub App's OAuth client ID, such as Iv23liAbCdEf01234567.
	clientIDPattern = regexp.MustCompile(`^[A-Za-z0-9._-]{1,100}$`)
	// clientSecretPattern is an OAuth client's secret: printable, without spaces.
	clientSecretPattern = regexp.MustCompile(`^[\x21-\x7e]+$`)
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

// appliedGitHubApp is the installation's GitHub App once change is made to stored: its private key and its client's
// secret checked and sealed, or stored's kept when change gives none for the same App. It refuses an ID, a slug, a
// client or a key that isn't one, and ErrNoSecretsKey when the installation has no key to seal with.
func (s *Service) appliedGitHubApp(stored *StoredGitHubApp, change GitHubAppChange) (*StoredGitHubApp, error) {
	slug, clientID := strings.ToLower(strings.TrimSpace(change.Slug)), strings.TrimSpace(change.ClientID)
	switch {
	case change.ID <= 0:
		return nil, &orgs.ValidationError{Field: "githubApp.id", Code: "github_app.id_invalid", Message: "the App ID is the number GitHub shows on the App's settings page"}
	case !appSlugPattern.MatchString(slug):
		return nil, &orgs.ValidationError{Field: "githubApp.slug", Code: "github_app.slug_invalid",
			Message: "the slug is the App's name in its public link, github.com/apps/<slug>"}
	case !clientIDPattern.MatchString(clientID):
		return nil, &orgs.ValidationError{Field: "githubApp.clientID", Code: "github_app.client_id_invalid",
			Message: "the client ID is the one GitHub shows on the App's settings page, such as Iv23liAbCdEf01234567"}
	}
	if stored != nil && stored.ID != change.ID {
		stored = nil
	}
	next := &StoredGitHubApp{GitHubApp: GitHubApp{ID: change.ID, Slug: slug, ClientID: clientID}}
	var err error
	if next.SealedKey, err = s.sealedGitHubKey(stored, change.PrivateKey); err != nil {
		return nil, err
	}
	if next.SealedClientSecret, err = s.sealedClientSecret(stored, change.ClientSecret); err != nil {
		return nil, err
	}
	return next, nil
}

// sealedGitHubKey is key checked and sealed, or the App's stored key when key is empty: one it keeps needs one there.
func (s *Service) sealedGitHubKey(stored *StoredGitHubApp, key string) ([]byte, error) {
	if strings.TrimSpace(key) == "" {
		if stored == nil || len(stored.SealedKey) == 0 {
			return nil, &orgs.ValidationError{Field: "githubApp.privateKey", Code: "github_app.private_key_required",
				Message: "a new App needs its private key, the .pem file GitHub generates on the App's settings page"}
		}
		return stored.SealedKey, nil
	}
	if err := validPrivateKey(key); err != nil {
		return nil, err
	}
	return s.sealApp([]byte(strings.TrimSpace(key)+"\n"), GitHubAppKeyAbout, "the GitHub App's private key")
}

// sealedClientSecret is secret checked and sealed, or the App's stored one when secret is empty: one it keeps needs
// one there.
func (s *Service) sealedClientSecret(stored *StoredGitHubApp, secret string) ([]byte, error) {
	secret = strings.TrimSpace(secret)
	switch {
	case secret == "" && (stored == nil || len(stored.SealedClientSecret) == 0):
		return nil, &orgs.ValidationError{Field: "githubApp.clientSecret", Code: "github_app.client_secret_required",
			Message: "the App needs a client secret, which GitHub generates on the App's settings page"}
	case secret == "":
		return stored.SealedClientSecret, nil
	case len(secret) > maxAppClientSecret || !clientSecretPattern.MatchString(secret):
		return nil, &orgs.ValidationError{Field: "githubApp.clientSecret", Code: "github_app.client_secret_invalid",
			Message: "the client secret is the one GitHub generated for the App, without spaces"}
	}
	return s.sealApp([]byte(secret), GitHubAppSecretAbout, "the GitHub App's client secret")
}

// sealApp seals plain, what of the GitHub App's, with the installation's secrets key for about: ErrNoSecretsKey when
// it has none.
func (s *Service) sealApp(plain []byte, about, what string) ([]byte, error) {
	if s.providers.Sealer == nil {
		return nil, ErrNoSecretsKey
	}
	sealed, err := s.providers.Sealer.Seal(plain, about)
	if err != nil {
		return nil, fmt.Errorf("sealing %s: %w", what, err)
	}
	return sealed, nil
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
