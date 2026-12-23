// Package mirrors keeps the exact, read-only copies a repository has of itself on other Git hosts: the remotes
// Cobranch alone pushes to, so that the repository stays the one place anyone changes it
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/remote-mirrors.mdx). A mirror is data of its
// repository and a principal of its organization, which holds Secret reader on its credential and nothing else.
package mirrors

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strings"
	"time"
	"unicode"

	"github.com/google/uuid"
	"golang.org/x/crypto/ssh"

	"cobranch.dev/internal/services/orgs"
)

// Host is the kind of Git host a mirror's remote is on, which says what Cobranch can do there besides pushing.
type Host string

// HostGit is any Git remote, reached with Git alone: Cobranch pushes to it and can neither configure nor inspect it.
const HostGit Host = "git"

// Limits are what a remote's host refuses to take, which a push keeps within; zero for none.
type Limits struct {
	// MaxFileBytes is the largest file the host takes: a push that would send a larger one fails before it starts,
	// naming it.
	MaxFileBytes int64
	// MaxPushBytes is the most the host takes in one push: a push of more sends its history in steps first, to
	// StepRef, each well within it.
	MaxPushBytes int64
}

// Limits are h's limits: GitHub takes no file over 100 MiB and no push over 2 GiB; a plain Git remote has none
// Cobranch knows, so a remote's own refusal says what it doesn't take.
func (h Host) Limits() Limits {
	if h == HostGitHub {
		return Limits{MaxFileBytes: 100 << 20, MaxPushBytes: 2 << 30}
	}
	return Limits{}
}

// Protects reports whether Cobranch protects a remote on h through the host's adapter, which deleting its mirror
// undoes before the mirror goes: GitHub's.
func (h Host) Protects() bool {
	return h == HostGitHub
}

// StepRef is the ref a push of more than its remote's host takes at once sends the history to in steps, and deletes
// with its last. It is the mirror's own: a sync that fails partway may leave it, and the next deletes it, never taking
// it for drift or for something a first sync overwrites.
const StepRef = "refs/cobranch/mirror-step"

// ReservedNamespaces are the ref namespaces h keeps for itself, such as a host's pull requests, which a mirror neither
// writes nor deletes. Every other ref of a remote is its mirror's. A plain Git remote reserves none; GitHub its pull
// requests' refs.
func (h Host) ReservedNamespaces() []string {
	if h == HostGitHub {
		return []string{"refs/pull/"}
	}
	return nil
}

// Visibility is who reads a mirror's remote.
type Visibility string

// The visibilities of a remote: private, or public, which publishes the repository.
const (
	VisibilityPrivate Visibility = "private"
	VisibilityPublic  Visibility = "public"
)

// OnDrift is what a mirror does with what someone else wrote to its remote.
type OnDrift string

// What a mirror does on drift: force its remote back, or stop syncing until someone looks.
const (
	OnDriftRepair OnDrift = "repair"
	OnDriftPause  OnDrift = "pause"
)

// State is whether a mirror syncs.
type State string

// The states of a mirror: waiting for someone to confirm what its first sync would overwrite on its remote, syncing
// as its repository changes, paused by someone, or being deleted: deleted, or its organization, while the mirror worker
// has its host's adapter let its remote go before it deletes it.
const (
	StateWaiting  State = "waiting"
	StateActive   State = "active"
	StatePaused   State = "paused"
	StateDeleting State = "deleting"
)

// Sync is where a mirror's remote stands against its repository.
type Sync string

// A mirror's sync: behind its repository and waiting for its sync, being synced, holding what the repository holds, or
// failed, with its reason.
const (
	SyncPending Sync = "pending"
	SyncSyncing Sync = "syncing"
	SyncInSync  Sync = "in_sync"
	SyncFailed  Sync = "failed"
)

// Protection is how a mirror's remote is kept read-only.
type Protection string

// A remote's protection: its host refuses every write but Cobranch's, Cobranch can't tell, or the host's protection
// was found missing.
const (
	ProtectionEnforced   Protection = "enforced"
	ProtectionUnverified Protection = "unverified"
	ProtectionBroken     Protection = "broken"
)

// Mirror is a mirror of a repository.
type Mirror struct {
	ID     uuid.UUID
	OrgID  uuid.UUID
	RepoID uuid.UUID
	// PrincipalID is the mirror's own principal, which receives its credential.
	PrincipalID uuid.UUID
	// URL is the remote, over HTTPS or SSH, without credentials.
	URL  string
	Host Host
	// Username is who the mirror signs in to the remote as.
	Username string
	// SecretID is the secret that holds the mirror's token or private key; uuid.Nil once that secret is deleted.
	SecretID uuid.UUID
	// CredentialGranted is whether the mirror's principal may read its secret; the service says, never the store.
	CredentialGranted bool
	// SSHHostKey is the public key an SSH remote must present, as a known_hosts line has it without the host.
	SSHHostKey string
	// CACertificate is the PEM certificates an HTTPS remote's own is checked against, besides the system's.
	CACertificate string
	Visibility    Visibility
	// PublicationCleared is whether the mirror may publish its repository: always on a private remote, and on a public
	// one while its repository's newest publication check is clean. Until it is, the mirror's syncs wait.
	PublicationCleared bool
	OnDrift            OnDrift
	State              State
	Sync               Sync
	// SyncReason says why the last sync failed; empty otherwise.
	SyncReason string
	// SyncedAt is when the remote last held what the repository held; zero before the first sync.
	SyncedAt   time.Time
	Protection Protection
	// ProtectionReason says what the host's last inspection found wrong; empty otherwise.
	ProtectionReason string
	// CheckedAt is when the remote was last compared with the repository; zero before the first.
	CheckedAt time.Time
	// GitHubInstallationID is the installation of the App a GitHub mirror reaches its repository through, as GitHub
	// numbers it; 0 on another host.
	GitHubInstallationID int64
	// GitHubRepositoryID is a GitHub mirror's repository, as GitHub numbers it, which a rename keeps; 0 on another host.
	GitHubRepositoryID int64
	// Version counts the mirror's changes: its ETag.
	Version   int64
	CreatedBy uuid.UUID
	CreatedAt time.Time
	UpdatedBy uuid.UUID
	UpdatedAt time.Time
}

// Input is what makes a mirror. Host, Username, Visibility and OnDrift may be empty, for any Git host, git, private and
// repair. A mirror on GitHub names no secret, user, host key or certificate: GitHubCode, the code GitHub sent its
// adder back with, proves they administer its repository.
type Input struct {
	Host          Host
	GitHubCode    string
	URL           string
	Username      string
	SecretID      uuid.UUID
	SSHHostKey    string
	CACertificate string
	Visibility    Visibility
	OnDrift       OnDrift
}

// Patch is what changes a mirror: each field that isn't nil replaces the mirror's.
type Patch struct {
	URL           *string
	Username      *string
	SecretID      *uuid.UUID
	SSHHostKey    *string
	CACertificate *string
	Visibility    *Visibility
	OnDrift       *OnDrift
	State         *State
}

// Credential is a secret a mirror may name: RepoID is the repository whose settings hold it, uuid.Nil for the
// organization's own.
type Credential struct {
	ID     uuid.UUID
	RepoID uuid.UUID
}

// Grant is what a change does to the grants of a mirror's principal.
type Grant int

// What a change does to a mirror's grants: nothing, take every one, or take every one and give it Secret reader on
// its secret.
const (
	GrantKept Grant = iota
	GrantRevoked
	GrantMade
)

// The limits of a mirror's settings, and how many mirrors a repository keeps.
const (
	MaxURLLength         = 2000
	MaxUsernameLength    = 100
	MaxCertificateLength = 64 << 10
	MaxPerRepository     = 5
)

// DefaultUsername is who a mirror signs in as unless it says: the user Git hosts take keys and tokens for.
const DefaultUsername = "git"

// AnyVersion changes or deletes whichever version of a mirror is there (If-Match: *).
const AnyVersion int64 = -1

// PermManage adds, changes, pauses and deletes a repository's mirrors.
const PermManage = "repo.mirrors.manage"

// The errors the domain answers; an adapter maps each to its status.
var (
	// ErrNotFound is a mirror or a repository that isn't there, or that the viewer may not see.
	ErrNotFound = errors.New("not found")
	// ErrURLTaken is a remote another mirror of the repository pushes to.
	ErrURLTaken = errors.New("the repository already has a mirror on this remote")
	// ErrTooMany is a mirror more than a repository keeps: MaxPerRepository, or what the installation's Policy says.
	ErrTooMany = errors.New("the repository keeps as many mirrors as it may")
	// ErrChanged is a change that names a version of the mirror it no longer is.
	ErrChanged = errors.New("the mirror changed since it was read")
	// ErrPaused is a sync asked of a mirror someone paused.
	ErrPaused = errors.New("the mirror is paused")
	// ErrDeleting is a change or a sync asked of a mirror being deleted.
	ErrDeleting = errors.New("the mirror is being deleted")
	// ErrUnconfirmed is a waiting mirror asked to sync without its plan confirmed.
	ErrUnconfirmed = errors.New("the mirror waits for its plan to be confirmed")
	// ErrPlanChanged is a confirmation that names a plan that is no longer the mirror's.
	ErrPlanChanged = errors.New("the mirror's plan changed since it was read")
)

// AwaitedPlan is what a waiting mirror's first sync would do on its remote, as the mirror worker last found it.
type AwaitedPlan struct {
	// ID names what of the remote the plan overwrites, which a confirmation names; empty for a mirror that waits for
	// none.
	ID string
	// Commands are the creates, moves and deletes, by ref.
	Commands []Command
	// CheckedAt is when the worker listed the remote.
	CheckedAt time.Time
}

// scpRemote is the short form Git takes for an SSH remote: user@host:path.
var scpRemote = regexp.MustCompile(`^(?:([^@/:\s]+)@)?([^@/:\s]+):([^/\s][^\s]*)$`)

func invalid(field, code, message string) error {
	return &orgs.ValidationError{Field: field, Code: code, Message: message}
}

// Remote reads the URL a person gave for a remote and returns it as a mirror keeps it, without a user, with the user
// it named, if any. It takes https:// and ssh:// URLs and Git's short SSH form, user@host:path; an HTTPS URL names no
// user, since its credential is a secret, and none holds a password, a query or a fragment.
func Remote(raw string) (remoteURL, username string, err error) {
	raw = strings.TrimSpace(raw)
	if m := scpRemote.FindStringSubmatch(raw); m != nil && !strings.Contains(raw, "://") {
		raw = "ssh://" + m[2] + "/" + m[3]
		username = m[1]
	}
	u, err := url.Parse(raw)
	if err != nil || raw == "" || len(raw) > MaxURLLength || strings.IndexFunc(raw, unicode.IsControl) >= 0 {
		return "", "", invalid("url", "mirror.url_invalid", fmt.Sprintf("a mirror's remote is an https:// or ssh:// URL of at most %d characters", MaxURLLength))
	}
	u.Scheme = strings.ToLower(u.Scheme)
	_, hasPassword := u.User.Password()
	switch {
	case u.Scheme != "https" && u.Scheme != "ssh":
		return "", "", invalid("url", "mirror.url_invalid", "a mirror's remote is reached over https:// or ssh://")
	case u.Hostname() == "" || strings.Trim(u.Path, "/") == "" || u.Opaque != "":
		return "", "", invalid("url", "mirror.url_invalid", "a mirror's remote names a host and a repository's path")
	case u.RawQuery != "" || u.ForceQuery || u.Fragment != "":
		return "", "", invalid("url", "mirror.url_invalid", "a mirror's remote has no query and no fragment")
	case hasPassword || (u.User != nil && u.Scheme == "https"):
		return "", "", invalid("url", "mirror.url_credentials", "a mirror's remote holds no credentials: its secret does")
	}
	if u.User != nil {
		username = u.User.Username()
	}
	u.User = nil
	u.Host = strings.ToLower(u.Host)
	return u.String(), username, nil
}

// OverSSH reports whether the remote is reached over SSH.
func OverSSH(remoteURL string) bool {
	return strings.HasPrefix(remoteURL, "ssh://")
}

// Name is how a mirror's principal is named: its remote without its scheme.
func Name(remoteURL string) string {
	_, name, _ := strings.Cut(remoteURL, "://")
	return name
}

// validUsername returns username trimmed, or DefaultUsername for none.
func validUsername(username string) (string, error) {
	username = strings.TrimSpace(username)
	switch {
	case username == "":
		return DefaultUsername, nil
	case len(username) > MaxUsernameLength || strings.ContainsFunc(username, func(r rune) bool { return unicode.IsControl(r) || unicode.IsSpace(r) || r == ':' || r == '@' }):
		return "", invalid("username", "mirror.username_invalid", fmt.Sprintf("a mirror's user name is at most %d characters, without spaces, colons or @", MaxUsernameLength))
	}
	return username, nil
}

// validHostKey returns the SSH host key normalized, its type and its key alone: an SSH remote has one, and an HTTPS
// remote none.
func validHostKey(remoteURL, key string) (string, error) {
	key = strings.TrimSpace(key)
	switch {
	case !OverSSH(remoteURL) && key != "":
		return "", invalid("sshHostKey", "mirror.ssh_host_key_invalid", "only an SSH remote has a host key")
	case !OverSSH(remoteURL):
		return "", nil
	case key == "":
		return "", invalid("sshHostKey", "mirror.ssh_host_key_required", "an SSH remote needs its host's public key, which the mirror trusts it by")
	}
	parsed, _, _, rest, err := ssh.ParseAuthorizedKey([]byte(key))
	if err != nil || len(strings.TrimSpace(string(rest))) > 0 {
		return "", invalid("sshHostKey", "mirror.ssh_host_key_invalid", "a host key is one public key, as ssh-keyscan prints it without the host: its type and its key")
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(parsed))), nil
}

// validCertificate returns the PEM certificates trimmed: only an HTTPS remote has any, and each must parse.
func validCertificate(remoteURL, certificate string) (string, error) {
	certificate = strings.TrimSpace(certificate)
	switch {
	case certificate == "":
		return "", nil
	case OverSSH(remoteURL):
		return "", invalid("caCertificate", "mirror.ca_certificate_invalid", "only an HTTPS remote has a CA certificate")
	case len(certificate) > MaxCertificateLength:
		return "", invalid("caCertificate", "mirror.ca_certificate_invalid", fmt.Sprintf("a mirror's CA certificates are at most %d bytes", MaxCertificateLength))
	}
	for rest := []byte(certificate); len(strings.TrimSpace(string(rest))) > 0; {
		var block *pem.Block
		if block, rest = pem.Decode(rest); block == nil || block.Type != "CERTIFICATE" {
			return "", invalid("caCertificate", "mirror.ca_certificate_invalid", "a mirror's CA certificates are PEM certificates")
		}
		if _, err := x509.ParseCertificate(block.Bytes); err != nil {
			return "", invalid("caCertificate", "mirror.ca_certificate_invalid", "a mirror's CA certificates are PEM certificates")
		}
	}
	return certificate, nil
}

// Validate checks a mirror's settings and returns it with them normalized: the remote without a user, the user it
// named or git, the host key in one form, and private and repair where it says nothing.
func Validate(m Mirror) (Mirror, error) {
	remoteURL, named, err := Remote(m.URL)
	if err != nil {
		return m, err
	}
	if m.URL = remoteURL; strings.TrimSpace(m.Username) == "" {
		m.Username = named
	}
	if m.Username, err = validUsername(m.Username); err != nil {
		return m, err
	}
	if m.SSHHostKey, err = validHostKey(m.URL, m.SSHHostKey); err != nil {
		return m, err
	}
	if m.CACertificate, err = validCertificate(m.URL, m.CACertificate); err != nil {
		return m, err
	}
	if m.Visibility == "" {
		m.Visibility = VisibilityPrivate
	}
	if m.OnDrift == "" {
		m.OnDrift = OnDriftRepair
	}
	if m.State == "" {
		m.State = StateActive
	}
	switch {
	case m.Visibility != VisibilityPrivate && m.Visibility != VisibilityPublic:
		return m, invalid("visibility", "mirror.visibility_invalid", "a mirror's remote is private or public")
	case m.OnDrift != OnDriftRepair && m.OnDrift != OnDriftPause:
		return m, invalid("onDrift", "mirror.on_drift_invalid", "on drift, a mirror repairs its remote or pauses")
	case m.State != StateActive && m.State != StatePaused && m.State != StateWaiting:
		return m, invalid("state", "mirror.state_invalid", "a mirror is active or paused")
	}
	return m, nil
}

// Aimed reports whether a and b send the same credential to the same place: the remote, who signs in, the secret,
// and what the remote is trusted by. A change to any is a new aim, which takes the right to grant the credential.
func Aimed(a, b Mirror) bool {
	return a.URL == b.URL && a.Username == b.Username && a.SecretID == b.SecretID && a.SSHHostKey == b.SSHHostKey && a.CACertificate == b.CACertificate
}

// Store is what the database keeps for mirrors. Each write is one transaction, which acts for actor, so the audit log
// records who changed each row.
type Store interface {
	// List lists the mirrors of the organization's repository, oldest first.
	List(ctx context.Context, orgID, repoID uuid.UUID) ([]Mirror, error)
	// Get finds a mirror, or ErrNotFound.
	Get(ctx context.Context, id uuid.UUID) (Mirror, error)
	// Credential finds a secret of the organization's, or ErrNotFound.
	Credential(ctx context.Context, orgID, secretID uuid.UUID) (Credential, error)
	// Policy reads what the installation allows of mirrors.
	Policy(ctx context.Context) (Policy, error)
	// Create writes the mirror with its principal, due its first sync, grants the principal Secret reader on its
	// secret when granted, and records the event: ErrNotFound when its repository isn't the organization's, ErrTooMany
	// when the repository keeps limit mirrors, ErrURLTaken when one of them is on its remote.
	Create(ctx context.Context, actor uuid.UUID, m Mirror, granted bool, limit int) (Mirror, error)
	// CreateOnGitHub writes a GitHub mirror as Create does, its organization linking the installation it reaches its
	// repository through unless it did already: ErrGitHubInstallationTaken when another organization did, and
	// ErrGitHubRepositoryTaken when another mirror is on its repository.
	CreateOnGitHub(ctx context.Context, actor uuid.UUID, m Mirror, installation GitHubInstallation, limit int) (Mirror, error)
	// Change writes what m sets of the mirror, if it is still at version, and records the event: ErrChanged
	// otherwise, ErrNotFound when it's gone, ErrURLTaken. A grant other than GrantKept marks a new aim: the mirror
	// forgets what it synced and its principal loses every grant, then with GrantMade receives Secret reader on its
	// secret.
	Change(ctx context.Context, actor uuid.UUID, version int64, m Mirror, grant Grant) (Mirror, error)
	// Delete deletes the mirror, its principal and the grants it holds, if it is still at version (any with
	// AnyVersion), and records the event: ErrChanged otherwise, ErrNotFound when it's gone.
	Delete(ctx context.Context, actor uuid.UUID, id uuid.UUID, version int64) error
	// MarkDeleting turns the mirror deleting, due at once for the mirror worker, which lets its remote go and then
	// deletes it, if it is still at version (any with AnyVersion), and records the event: ErrChanged otherwise,
	// ErrNotFound when it's gone.
	MarkDeleting(ctx context.Context, actor uuid.UUID, id uuid.UUID, version int64) error
	// Plan reads the plan the mirror waits on, empty for one that waits for none, or ErrNotFound.
	Plan(ctx context.Context, id uuid.UUID) (AwaitedPlan, error)
	// Sync makes the mirror due at once, and a waiting one active with planID confirmed: ErrPlanChanged when it
	// waits on another plan, ErrPaused when it is paused, ErrNotFound when it's gone.
	Sync(ctx context.Context, actor uuid.UUID, id uuid.UUID, planID string) (Mirror, error)
	// Syncs lists the mirror's history, the newest sync first, from before (the zero cursor for the newest), at most
	// limit.
	Syncs(ctx context.Context, id uuid.UUID, before SyncCursor, limit int) ([]PastSync, error)
	// Transact runs fn in one transaction that acts for actor: the writes of this store and of the publication checks
	// that fn makes with the context it gets all happen, or none do.
	Transact(ctx context.Context, actor uuid.UUID, fn func(ctx context.Context) error) error
	// StartPublicationChecks starts a publication check of each repository, in every organization, whose public mirror
	// waits for one that nothing started, and answers how many it started.
	StartPublicationChecks(ctx context.Context) (int64, error)
}
