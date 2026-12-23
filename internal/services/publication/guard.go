package publication

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"

	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/repos"
	"cobranch.dev/internal/services/secrets"
)

// Guard scans what a push to a public repository adds before Cobranch records it, and refuses a push that would
// publish what looks like a secret: the publication check's search, in the path of every push
// (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/push-scanning.mdx). A repository's check
// vouched for what it held when it turned public; a push to it publishes what it adds the moment it lands. The Git
// server asks it of every push, and of every restoring of an archived branch, whose code no live ref reached.
type Guard struct {
	values Values
}

// NewGuard returns a Guard that searches for the values of the organization's stored secrets values opens, beside
// Rules.
func NewGuard(values Values) *Guard {
	return &Guard{values: values}
}

// Added reads what a push adds that its repository's live refs don't reach yet: each new file version, commit message
// and annotated tag, as History reads a whole history, with no content of a file larger than maxFileSize. A commit or
// annotated tag larger than MaxMessageSize stops it with a *TooLargeError.
type Added interface {
	Walk(ctx context.Context, maxFileSize int64, visit func(Object) error) error
}

// Push is a push as the guard scans it: the repository it goes to, its ref updates, of which those that create a ref
// publish its name, and what it adds.
type Push struct {
	Repository repos.Repository
	Updates    []git.RefUpdate
	Added      Added
}

// Refusal is why Cobranch refuses a push to a public repository: what it would publish that looks like a secret,
// where and never the value, or why it couldn't scan it. A refusal that holds neither accepts the push.
type Refusal struct {
	// Findings are what the push would publish, in the order the scan found them, at most MaxFindings; Truncated says
	// whether it found more.
	Findings  []Finding
	Truncated bool
	// Reason says why the push couldn't be scanned as it is, which refuses it too, and Remedy what lets the pusher push
	// it again.
	Reason string
	Remedy string
}

// MessageNotScanned is a push whose scan failed inside Cobranch.
const MessageNotScanned = "Cobranch could not scan the push for secrets; nothing changed, so try again"

// refusalLines is how many findings a refusal names; it counts the rest.
const refusalLines = 20

// Refused reports whether the refusal refuses the push.
func (r Refusal) Refused() bool {
	return r.Reason != "" || len(r.Findings) > 0
}

// Scan reads what p adds to a public repository and answers what it would publish that looks like a secret: Rules'
// patterns and the values of the organization's stored secrets, as a check searches for them, in the names of the refs
// it creates and in what it adds. A push to a repository that isn't public is published by the check that makes it
// public, and is accepted unread. A push the scan can't read as it is, or whose organization's secrets it can't open,
// is refused, saying why: a scan that didn't run vouches for nothing. Scan fails only when reading fails.
func (g *Guard) Scan(ctx context.Context, p Push) (_ Refusal, err error) {
	if p.Repository.Visibility != repos.VisibilityPublic {
		return Refusal{}, nil
	}
	ctx, span := tracer.Start(ctx, "publication.Guard.Scan", trace.WithAttributes(orgAttr(p.Repository.OrgID), repoAttr(p.Repository.ID)))
	defer span.End()
	defer func() { record(span, err) }()
	stored, err := g.values.Values(ctx, p.Repository.OrgID, MaxSecretCount, MaxSecretsSize)
	if err != nil {
		return refusalOf(fmt.Errorf("opening the organization's secrets: %w", err))
	}
	scanner, _ := NewScanner(stored)
	scan := &pass{scanner: scanner, found: newFindings(uuid.Nil)}
	for _, u := range p.Updates {
		if u.Old != git.ZeroSHA || u.New == git.ZeroSHA {
			continue
		}
		o := Object{Kind: ObjectRef, SHA: u.New, Content: []byte(u.Name)}
		if strings.HasPrefix(u.Name, "refs/heads/") {
			o.Commit = u.New
		}
		if err := scan.object(o); err != nil {
			return Refusal{}, err
		}
	}
	if err := p.Added.Walk(ctx, MaxFileSize, scan.object); err != nil {
		return refusalOf(fmt.Errorf("reading what the push adds: %w", err))
	}
	refusal := Refusal{}
	refusal.Findings, refusal.Truncated = scan.found.list()
	span.SetAttributes(attribute.Int("cobranch.push.findings", len(refusal.Findings)))
	return refusal, nil
}

// refusalOf is the refusal of a push whose scan failed with err: one that says why for a push that can't be scanned
// as it is, or none, with err, for a failure inside Cobranch.
func refusalOf(err error) (Refusal, error) {
	var tooLarge *TooLargeError
	var tooMany *secrets.TooManyError
	switch {
	case errors.As(err, &tooLarge):
		return Refusal{Reason: "Cobranch can't scan " + tooLarge.Object + ", which is larger than the 16 MiB it reads whole.",
			Remedy: "Take it out of the push, then push again."}, nil
	case errors.As(err, &tooMany):
		return Refusal{Reason: fmt.Sprintf("The organization's %d secrets hold %s, more than the %d secrets or %d MiB Cobranch searches a public "+
			"repository for.", tooMany.Count, mebibytes(tooMany.Size), MaxSecretCount, MaxSecretsSize>>20),
			Remedy: "Once those it no longer uses are deleted, push again."}, nil
	case errors.Is(err, secrets.ErrNoSecretsKey):
		return Refusal{Reason: "The organization has secrets, but the Git server has no secrets key to search for them with.",
			Remedy: "Once the installation's operator gives it one, push again."}, nil
	}
	return Refusal{}, err
}

// Message is the refusal as the pusher's terminal shows it, a line for each of its first findings: what it found and
// where, never the value, and how to push again.
func (r Refusal) Message() string {
	if r.Reason != "" {
		return "Cobranch refused this push to a public repository. " + r.Reason + " " + r.Remedy
	}
	lines := []string{"Cobranch refused this push: the repository is public, and the push would publish what looks like " + r.count() + ":"}
	for _, f := range r.Findings[:min(len(r.Findings), refusalLines)] {
		lines = append(lines, "  "+describe(f))
	}
	if more := len(r.Findings) - refusalLines; more > 0 {
		lines = append(lines, "  and "+r.more(more))
	}
	lines = append(lines, "Rewrite the commits that hold them, since a later commit that deletes one still publishes it, or rename the branch or tag whose name holds one, then push again.")
	return strings.Join(lines, "\n")
}

// Restoring is the refusal of restoring an archived branch, on one line, as the Console shows it.
func (r Refusal) Restoring() string {
	if r.Reason != "" {
		return "Restoring the branch would publish what Cobranch can't scan in a public repository. " + r.Reason + " It stays archived."
	}
	described := make([]string, 0, min(len(r.Findings), refusalLines)+1)
	for _, f := range r.Findings[:min(len(r.Findings), refusalLines)] {
		described = append(described, describe(f))
	}
	if more := len(r.Findings) - refusalLines; more > 0 {
		described = append(described, "and "+r.more(more))
	}
	return "Restoring the branch would publish what looks like " + r.count() + " in a public repository: " + strings.Join(described, "; ") +
		". It stays archived."
}

// count counts the refusal's findings as secrets, in words.
func (r Refusal) count() string {
	switch {
	case r.Truncated:
		return "more than " + strconv.Itoa(len(r.Findings)) + " secrets"
	case len(r.Findings) == 1:
		return "a secret"
	}
	return strconv.Itoa(len(r.Findings)) + " secrets"
}

// more counts the findings past those the refusal names.
func (r Refusal) more(n int) string {
	if r.Truncated {
		return "more than " + strconv.Itoa(n) + " more"
	}
	return strconv.Itoa(n) + " more"
}

// describe says what f found and where, never the value: a file by its path and line, a message by its commit or tag,
// and a ref's name by the object it names, never by the name, which holds what was found.
func describe(f Finding) string {
	what := f.Rule
	if f.Kind == KindSecret {
		what = "the value of secret " + f.SecretName
	}
	line := strconv.Itoa(f.Line)
	switch f.Object {
	case ObjectFile:
		if f.CommitSHA == "" {
			return what + " in " + f.Path + ", line " + line
		}
		return what + " in " + f.Path + ", line " + line + ", of commit " + short(f.CommitSHA)
	case ObjectCommit:
		return what + " in the message of commit " + short(f.ObjectSHA) + ", line " + line
	case ObjectTag:
		return what + " in the message of tag " + short(f.ObjectSHA) + ", line " + line
	case ObjectRef:
		if f.CommitSHA != "" {
			return what + " in the name of a branch at commit " + short(f.CommitSHA)
		}
		return what + " in the name of a tag at " + short(f.ObjectSHA)
	}
	return what + " in " + string(f.Object) + " " + short(f.ObjectSHA)
}

// short is the first 12 characters of sha, as people read one.
func short(sha string) string {
	return sha[:min(len(sha), 12)]
}
