// Package secrets keeps the outside credentials an organization's settings hold for its repositories, and a
// repository's for its own, and hands their values to the job runs and agent tasks whose grants allow
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/jobs.mdx, "Secrets"). Each value is sealed
// with the installation's secrets key for its own row, and nothing reads one back but Receive, and Values for the
// publication check, which searches for them.
package secrets

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/orgs"
)

// Secret is a secret as anyone may see it: everything but its value.
type Secret struct {
	ID    uuid.UUID
	OrgID uuid.UUID
	// RepoID is the repository whose settings hold the secret; uuid.Nil for the organization's own.
	RepoID uuid.UUID
	Name   string
	// Version counts the secret's changes: its ETag.
	Version   int64
	CreatedBy uuid.UUID
	CreatedAt time.Time
	UpdatedBy uuid.UUID
	UpdatedAt time.Time
}

// Principal is one of the organization's principals that may receive a secret: a member, an API key, a job or an
// agent.
type Principal struct {
	ID          uuid.UUID
	Kind        auth.Kind
	DisplayName string
	// Username is its username; empty for a principal that holds none, such as an API key or a job.
	Username string
}

// Input is what a manager writes: a name, unique where the secret lives, and its value.
type Input struct {
	Name  string
	Value string
}

// The limits of a secret's name and value.
const (
	MaxNameLength  = 100
	MaxValueLength = 64 << 10
)

// AnyVersion replaces or deletes whichever version of a secret is there (If-Match: *).
const AnyVersion int64 = -1

// The permissions this package checks.
const (
	// PermManage adds, replaces and deletes secrets, and lists them and who receives each.
	PermManage = "secrets.manage"
	// PermRead receives a secret's value, in a job run or an agent task.
	PermRead = "secrets.read"
)

// The errors the domain answers; an adapter maps each to its status.
var (
	// ErrNotFound is a secret, a repository or a principal that isn't there, or that the viewer may not see.
	ErrNotFound = errors.New("not found")
	// ErrNameTaken is a name another secret of the same organization or repository has.
	ErrNameTaken = errors.New("another secret here has this name")
	// ErrChanged is a change that names a version of the secret it no longer is.
	ErrChanged = errors.New("the secret changed since it was read")
	// ErrGranted is a principal that already receives the secret through a grant on it.
	ErrGranted = errors.New("the principal already receives this secret")
	// ErrNoSecretsKey is a value to seal or open on an installation that has no secrets key.
	ErrNoSecretsKey = errors.New("the installation has no secrets key")
)

// Label names a secret as a failure shows it: by its name and where it lives, so whoever reads the failure finds it
// on that Secrets page, or by its ID, as /cobranch.yaml names it, when it isn't there.
type Label struct {
	ID   uuid.UUID
	Name string
	// Repo is the slug of the repository whose settings hold the secret; empty for the organization's own.
	Repo string
}

func (l Label) String() string {
	switch {
	case l.Name == "":
		return "secret " + l.ID.String()
	case l.Repo == "":
		return fmt.Sprintf("the organization's secret %q", l.Name)
	}
	return fmt.Sprintf("repository %s's secret %q", l.Repo, l.Name)
}

// GrantScope says where a grant of Secret reader reaches the secret l labels: a repository's secret through a grant on
// it or on its repository, an organization's only through one on it.
func (l Label) GrantScope() string {
	if l.Repo == "" {
		return "the secret"
	}
	return "the secret or on repository " + l.Repo
}

// labelled matches what a Label writes into a failure: a secret's name and the repository that holds it (String),
// whether or not it starts a sentence and whether or not a summary cut the name short, and the repository a grant on
// it may be made on (GrantScope).
var labelled = regexp.MustCompile(`([Tt]he organization's|[Rr]epository [a-z0-9][a-z0-9._-]*'s) secret "(?:[^"\\]|\\.)*"?|` +
	`the secret or on repository [a-z0-9](?:[a-z0-9._-]*[a-z0-9_-])?`)

// Unnamed is text without the secrets a Label names in it: each label reads "one of the organization's secrets" or
// "one of a repository's secrets", and the repository a grant may be made on "its repository". A visitor reads the
// failures Cobranch writes so, since secrets, even their names, and private repositories stay closed to visitors
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/public-access.mdx); a secret named by its
// ID alone, as /cobranch.yaml names it, stays as it is.
func Unnamed(text string) string {
	return labelled.ReplaceAllStringFunc(text, func(label string) string {
		switch {
		case strings.HasPrefix(label, "the secret or on"):
			return "the secret or on its repository"
		case strings.HasPrefix(label, "the organization's"):
			return "one of the organization's secrets"
		case strings.HasPrefix(label, "The organization's"):
			return "One of the organization's secrets"
		case strings.HasPrefix(label, "repository"):
			return "one of a repository's secrets"
		}
		return "One of a repository's secrets"
	})
}

// Received is a secret as Receive hands it over: its label and its value. The store's Sealed answers the value sealed.
type Received struct {
	Label
	Value []byte
}

// RefusedError is a secret Receive won't hand over: one the principal holds no secrets.read on, or one that isn't
// there, which its label names by ID alone.
type RefusedError struct {
	Label
	Missing bool
}

func (e *RefusedError) Error() string {
	if e.Missing {
		return e.String() + " isn't there"
	}
	return "may not read " + e.String()
}

// TooManyError is what Values answers when an organization's secrets are more, or hold more, than it was asked to open
// at most: it opens none of them then.
type TooManyError struct {
	// Count counts the organization's secrets, its repositories' included, and Size is how many bytes their values hold
	// together, sealed as the store keeps them.
	Count int
	Size  int64
}

func (e *TooManyError) Error() string {
	return fmt.Sprintf("the organization's %d secrets hold %d bytes, more than may be opened at once", e.Count, e.Size)
}

// About is what a secret's value is sealed for: its row alone, so a sealed value copied to another row doesn't open.
func About(id uuid.UUID) string {
	return "secrets/" + id.String() + "/value"
}

// Validate checks what a manager writes and returns it normalized, the name trimmed. A replacement may leave the
// value empty to keep the one there.
func Validate(in Input, replacing bool) (Input, error) {
	in.Name = strings.TrimSpace(in.Name)
	switch {
	case in.Name == "" || utf8.RuneCountInString(in.Name) > MaxNameLength || strings.IndexFunc(in.Name, unicode.IsControl) >= 0:
		return in, &orgs.ValidationError{Field: "name", Code: "secret.name_invalid", Message: fmt.Sprintf("a secret's name is 1 to %d characters, none of them control characters", MaxNameLength)}
	case in.Value == "" && !replacing:
		return in, &orgs.ValidationError{Field: "value", Code: "secret.value_invalid", Message: "a secret has a value"}
	case len(in.Value) > MaxValueLength:
		return in, &orgs.ValidationError{Field: "value", Code: "secret.value_invalid", Message: fmt.Sprintf("a secret's value is at most %d bytes", MaxValueLength)}
	}
	return in, nil
}

// Store is what the database keeps for secrets. Each write is one transaction, which acts for actor, so the audit log
// records who changed each row.
type Store interface {
	// List lists the secrets of the organization (repoID uuid.Nil) or of one of its repositories, by name.
	List(ctx context.Context, orgID, repoID uuid.UUID) ([]Secret, error)
	// Get finds a secret, or ErrNotFound.
	Get(ctx context.Context, id uuid.UUID) (Secret, error)
	// Create writes the secret with its sealed value and records the event: ErrNotFound when its repository isn't
	// the organization's, ErrNameTaken when the name is.
	Create(ctx context.Context, actor uuid.UUID, s Secret, sealed []byte) (Secret, error)
	// Replace renames the secret, and replaces its value unless sealed is nil, if it is still at version (any with
	// AnyVersion), and records the event: ErrChanged otherwise, ErrNotFound when it's gone, ErrNameTaken.
	Replace(ctx context.Context, actor uuid.UUID, id uuid.UUID, version int64, name string, sealed []byte) (Secret, error)
	// Delete deletes the secret and the grants on it if it is still at version (any with AnyVersion), and records
	// the event: ErrChanged otherwise, ErrNotFound when it's gone.
	Delete(ctx context.Context, actor uuid.UUID, id uuid.UUID, version int64) error
	// Sealed reads those of ids that are there, labelled, with their sealed values.
	Sealed(ctx context.Context, ids []uuid.UUID) (map[uuid.UUID]Received, error)
	// SealedIn reads every secret of the organization, its repositories' included, labelled, with its sealed value, by
	// ID, unless they are more than maxCount or their sealed values hold more than maxSize bytes together: then it
	// reads none of their values and answers a *TooManyError.
	SealedIn(ctx context.Context, orgID uuid.UUID, maxCount int, maxSize int64) ([]Received, error)
	// Access lists the principals holding a grant on the secret, by display name.
	Access(ctx context.Context, id uuid.UUID) ([]Principal, error)
	// Jobs lists the jobs of the organization's repository, by name.
	Jobs(ctx context.Context, orgID, repoID uuid.UUID) ([]Principal, error)
	// Principal finds one of the organization's members, API keys, jobs or agents, or ErrNotFound.
	Principal(ctx context.Context, orgID, principalID uuid.UUID) (Principal, error)
	// Grant gives the principal Secret reader on the secret and records it, or ErrGranted when it holds it.
	Grant(ctx context.Context, actor uuid.UUID, s Secret, principalID uuid.UUID) error
	// Revoke takes Secret reader from the principal on the secret and records it, or ErrNotFound when it doesn't
	// hold it.
	Revoke(ctx context.Context, actor uuid.UUID, s Secret, principalID uuid.UUID) error
}
