// Package webhooks keeps an organization's and its repositories' webhooks, the receivers Cobranch posts the events
// they name to, so that a change in Cobranch starts an outside system, such as an agent, instead of that system asking
// again and again (https://github.com/arikkfir-org/cobranch/blob/main/docs/cobranch/designs/mcp-server.mdx, "Events").
// The transaction that records an event queues a delivery to each webhook that wants it; the controller posts each,
// signed with the webhook's signing secret, with the headers its manager set, whose values are sealed like secrets, and
// tries it again for a day.
package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// Kind is a kind of event a webhook may want.
type Kind string

// The kinds of events, as a webhook names them.
const (
	// KindPush is a push to one of the repository's refs.
	KindPush Kind = "push"
	// KindBranchMerged is a branch whose commits main took.
	KindBranchMerged Kind = "branch.merged"
	// KindBranchStatusChanged is a branch whose status changed: processing, blocked, empty, merged or ready.
	KindBranchStatusChanged Kind = "branch.status_changed"
	// KindReviewSubmitted is a review submitted on a commit.
	KindReviewSubmitted Kind = "review.submitted"
	// KindMessagePosted is a message posted in a branch's chat or an issue's, a thread's first among them.
	KindMessagePosted Kind = "message.posted"
	// KindIssueChanged is an issue created, imported, changed, deleted, or linked to a branch or unlinked from one.
	KindIssueChanged Kind = "issue.changed"
	// KindRunEnded is a run of a job that ended, however it ended.
	KindRunEnded Kind = "run.ended"
	// KindDeliveryEnded is a delivery into an environment that ended; a resync is none.
	KindDeliveryEnded Kind = "delivery.ended"
	// KindAutoMergeChanged is a branch's auto-merge turned on, taken over by another, queued or unqueued as the branch
	// joins or leaves the merge queue, or off, with why.
	KindAutoMergeChanged Kind = "auto_merge.changed"
	// KindRunStalled is a queued run whose start the controller has failed for ten minutes (stalled), or that got on
	// after that (resumed).
	KindRunStalled Kind = "run.stalled"
	// KindDeliveryStalled is a queued delivery, or a waiting root of one, whose start the controller has failed for
	// ten minutes (stalled), or that got on after that (resumed); a resync is none.
	KindDeliveryStalled Kind = "delivery.stalled"
	// KindTaskStalled is an agent's task whose pod the cluster hasn't started for ten minutes (stalled), or that got
	// on after that (resumed), of a task that works in a repository and isn't private.
	KindTaskStalled Kind = "task.stalled"
)

// Kinds are the kinds of events, in the order a webhook lists them.
var Kinds = []Kind{KindPush, KindBranchMerged, KindBranchStatusChanged, KindReviewSubmitted, KindMessagePosted, KindIssueChanged, KindRunEnded,
	KindDeliveryEnded, KindAutoMergeChanged, KindRunStalled, KindDeliveryStalled, KindTaskStalled}

// BodyFormat is how a webhook's posts carry their event.
type BodyFormat string

// The body formats.
const (
	// BodyEvent posts the event as it is, a JSON object.
	BodyEvent BodyFormat = "event"
	// BodyText posts {"text": ...}, the event's JSON as a string, which a receiver that starts an agent with a text,
	// such as a Claude scheduled task's API trigger, takes as it is.
	BodyText BodyFormat = "text"
)

// Webhook is a webhook as its managers see it: never its headers' values or its signing secret.
type Webhook struct {
	ID    uuid.UUID
	OrgID uuid.UUID
	// RepoID is the repository whose webhook it is; uuid.Nil for the organization's own, which gets its repositories'
	// events too.
	RepoID uuid.UUID
	// URL is the receiver's, over HTTPS.
	URL    string
	Events []Kind
	// Branches are the branches it watches, by name, and Issues the issues it watches, by number. When either is set,
	// it gets only the events that concern one of them. When both are empty, it gets every event of its kinds.
	Branches   []string
	Issues     []int
	BodyFormat BodyFormat
	// HeaderNames name the headers each post carries, whose values are sealed.
	HeaderNames []string
	// SigningSecretHint is the last characters of the signing secret, to tell it from another.
	SigningSecretHint string
	// Version counts the webhook's changes: its ETag.
	Version   int64
	CreatedBy uuid.UUID
	CreatedAt time.Time
	UpdatedBy uuid.UUID
	UpdatedAt time.Time
}

// Header is one of the headers a webhook's posts carry. Its value is Value, or the value of the header of the same name
// that the webhook FromWebhookID has. In a change, a header with neither keeps the value it has.
type Header struct {
	Name          string
	Value         string
	FromWebhookID uuid.UUID
}

// Input is what a manager sets of a webhook. In a change, Branches or Issues left nil keep those the webhook watches,
// and an empty one watches none.
type Input struct {
	URL        string
	Events     []Kind
	Branches   []string
	Issues     []int
	BodyFormat BodyFormat
	Headers    []Header
}

// Signed is a webhook with its signing secret, which Cobranch shows once: when it adds the webhook, and when it
// replaces the secret.
type Signed struct {
	Webhook
	SigningSecret string
}

// DeliveryState is where a delivery stands.
type DeliveryState string

// The delivery states.
const (
	// DeliveryPending is a delivery not yet posted, or posted and refused, which is due again.
	DeliveryPending DeliveryState = "pending"
	// DeliveryDelivered is a delivery its receiver answered with a 2xx.
	DeliveryDelivered DeliveryState = "delivered"
	// DeliveryFailed is a delivery that will never be posted: its receiver's address is one webhooks may not reach, or
	// a day of tries passed.
	DeliveryFailed DeliveryState = "failed"
)

// Delivery is the delivery of one event to one webhook and how posting it went.
type Delivery struct {
	ID        uuid.UUID
	EventID   uuid.UUID
	EventKind Kind
	// Event is the event as the receiver gets it, with the URLs of what it names.
	Event    json.RawMessage
	State    DeliveryState
	QueuedAt time.Time
	// DueAt is when a pending delivery is tried next; zero once it ended.
	DueAt        time.Time
	AttemptCount int
	// AttemptedAt is when it was last tried, StatusCode what the receiver answered then (0 for no answer), and Reason
	// why the try failed; zero before the first.
	AttemptedAt time.Time
	StatusCode  int
	Reason      string
	EndedAt     time.Time
}

// Cursor is where a page of deliveries starts: after the delivery queued at QueuedAt with ID, newest first.
type Cursor struct {
	QueuedAt time.Time
	ID       uuid.UUID
}

// DeliveryPage is a page of a webhook's deliveries, newest first, and where the next starts: the zero cursor after
// the last.
type DeliveryPage struct {
	Deliveries []Delivery
	Next       Cursor
}

// The limits of a webhook.
const (
	// MaxWebhooks is the most webhooks the organization's settings, or a repository's, keep.
	MaxWebhooks = 20
	// MaxHeaders is the most headers a webhook's posts carry.
	MaxHeaders = 4
	// MaxBranches and MaxIssues are the most branches and issues a webhook watches, and MaxBranchNameLength the
	// longest name of a branch it watches.
	MaxBranches         = 100
	MaxIssues           = 100
	MaxBranchNameLength = 255
	// MaxURLLength, MaxHeaderNameLength and MaxHeaderValueLength bound a receiver's URL and a header.
	MaxURLLength         = 2048
	MaxHeaderNameLength  = 100
	MaxHeaderValueLength = 8 << 10
	// DefaultPageSize and MaxPageSize bound a page of deliveries.
	DefaultPageSize = 30
	MaxPageSize     = 100
	// KeepDeliveries is how long a delivery is kept, ended or not; RetryFor how long a delivery is tried.
	KeepDeliveries = 30 * 24 * time.Hour
	RetryFor       = 24 * time.Hour
)

// AnyVersion replaces or deletes whichever version of a webhook is there (If-Match: *).
const AnyVersion int64 = -1

// PermManage adds, changes and deletes webhooks, and lists them and their deliveries.
const PermManage = "webhooks.manage"

// The headers every post carries beside its signature (runner.SignatureHeader), which a webhook's own headers may not
// name: EventHeader names the event's kind, and DeliveryHeader the delivery's ID.
const (
	EventHeader    = "X-Cobranch-Event"
	DeliveryHeader = "X-Cobranch-Delivery"
)

// The errors the domain answers; an adapter maps each to its status.
var (
	// ErrNotFound is a webhook or a repository that isn't there, or that the viewer may not see.
	ErrNotFound = errors.New("not found")
	// ErrChanged is a change that names a version of the webhook it no longer is.
	ErrChanged = errors.New("the webhook changed since it was read")
	// ErrTooMany is a webhook beyond the MaxWebhooks its organization or repository keeps.
	ErrTooMany = errors.New("there are as many webhooks here as there may be")
	// ErrNoSecretsKey is a webhook to add or change on an installation that has no secrets key to seal its signing
	// secret and its headers with.
	ErrNoSecretsKey = errors.New("the installation has no secrets key")
	// ErrEventsUnreadable is a webhook to add or change, or an events read, whose events carry what its viewer may not
	// read: an organization's without repo.read at the organization, or issues' events without issues.read where it
	// lives or reads. It is an auth.ErrForbidden.
	ErrEventsUnreadable = fmt.Errorf("%w: the events carry what the viewer may not read", auth.ErrForbidden)
)

// HeadersAbout is what a webhook's headers are sealed for: its row alone, so sealed headers copied to another row
// don't open.
func HeadersAbout(id uuid.UUID) string {
	return "webhooks/" + id.String() + "/headers"
}

// SigningSecretAbout is what a webhook's signing secret is sealed for.
func SigningSecretAbout(id uuid.UUID) string {
	return "webhooks/" + id.String() + "/signing-secret"
}

// reservedHeaders are the headers the HTTP client sets on every post, or Cobranch does beside its own X-Cobranch-
// ones, by their canonical names.
var reservedHeaders = []string{"Content-Type", "Content-Length", "Content-Encoding", "Host", "Transfer-Encoding", "Connection", "Te", "Trailer",
	"Upgrade", "Expect"}

// Validate checks what a manager sets and returns it normalized: the URL and the header names trimmed, the events
// in Kinds' order, each once, the branches and the issues sorted, each once, and the body format event when left out.
// A change (replacing) may leave a header's value empty to keep the one there, which kept names.
func Validate(in Input, kept []string) (Input, error) {
	in.URL = strings.TrimSpace(in.URL)
	if err := validURL(in.URL); err != nil {
		return in, err
	}
	events, err := validEvents(in.Events)
	if err != nil {
		return in, err
	}
	in.Events = events
	if in.Branches, err = validBranches(in.Branches); err != nil {
		return in, err
	}
	if in.Issues, err = validIssues(in.Issues); err != nil {
		return in, err
	}
	switch in.BodyFormat {
	case "":
		in.BodyFormat = BodyEvent
	case BodyEvent, BodyText:
	default:
		return in, &auth.ValidationError{Field: "bodyFormat", Code: "webhook.body_format_invalid", Message: "a webhook's body format is event or text"}
	}
	in.Headers, err = validHeaders(in.Headers, kept)
	return in, err
}

// validURL checks a receiver's URL: an absolute HTTPS URL without credentials, which go in a header.
func validURL(raw string) error {
	invalid := &auth.ValidationError{Field: "url", Code: "webhook.url_invalid",
		Message: fmt.Sprintf("a webhook's receiver is an https URL of at most %d characters, without credentials; put those in a header", MaxURLLength)}
	if raw == "" || len(raw) > MaxURLLength {
		return invalid
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return invalid
	}
	return nil
}

// validEvents is events in Kinds' order, each once: at least one, each a kind Cobranch posts.
func validEvents(events []Kind) ([]Kind, error) {
	if len(events) == 0 {
		return nil, &auth.ValidationError{Field: "events", Code: "webhook.events_invalid", Message: "a webhook wants at least one kind of event"}
	}
	for _, kind := range events {
		if !slices.Contains(Kinds, kind) {
			return nil, &auth.ValidationError{Field: "events", Code: "webhook.events_invalid", Message: fmt.Sprintf("Cobranch posts no events of kind %q", kind)}
		}
	}
	out := make([]Kind, 0, len(events))
	for _, kind := range Kinds {
		if slices.Contains(events, kind) {
			out = append(out, kind)
		}
	}
	return out, nil
}

// validBranches is branches trimmed and sorted, each once: at most MaxBranches, each a name a branch may have.
func validBranches(branches []string) ([]string, error) {
	if len(branches) > MaxBranches {
		return nil, &auth.ValidationError{Field: "branches", Code: "webhook.branches_invalid",
			Message: fmt.Sprintf("a webhook watches at most %d branches", MaxBranches)}
	}
	out := make([]string, 0, len(branches))
	for _, name := range branches {
		name = strings.TrimSpace(name)
		if !validBranchName(name) {
			return nil, &auth.ValidationError{Field: "branches", Code: "webhook.branches_invalid",
				Message: fmt.Sprintf("%q is not a branch's name: a name has 1 to %d characters, without spaces or any of ~^:?*[\\", name, MaxBranchNameLength)}
		}
		out = append(out, name)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// validBranchName reports whether name may name a branch, by the rules for a ref's name that Git checks without a
// repository: no spaces or control characters, none of ~^:?*[\, no "..", "@{" or "//", and no "/" or "." at an end.
func validBranchName(name string) bool {
	switch {
	case name == "" || len(name) > MaxBranchNameLength || !utf8.ValidString(name) || name == "@" || strings.ContainsFunc(name, notInBranchName):
		return false
	case strings.Contains(name, "..") || strings.Contains(name, "@{") || strings.Contains(name, "//"):
		return false
	case strings.HasPrefix(name, "/") || strings.HasPrefix(name, "-") || strings.HasSuffix(name, "/") || strings.HasSuffix(name, ".") ||
		strings.HasSuffix(name, ".lock"):
		return false
	}
	return true
}

// notInBranchName reports whether r may not be part of a branch's name: a space, a control character, or one of
// ~^:?*[\.
func notInBranchName(r rune) bool {
	return unicode.IsSpace(r) || unicode.IsControl(r) || strings.ContainsRune(`~^:?*[\`, r)
}

// validIssues is issues sorted, each once: at most MaxIssues, each a number an issue may have, 1 or more.
func validIssues(issues []int) ([]int, error) {
	if len(issues) > MaxIssues {
		return nil, &auth.ValidationError{Field: "issues", Code: "webhook.issues_invalid", Message: fmt.Sprintf("a webhook watches at most %d issues", MaxIssues)}
	}
	for _, number := range issues {
		if number < 1 || number > math.MaxInt32 {
			return nil, &auth.ValidationError{Field: "issues", Code: "webhook.issues_invalid", Message: fmt.Sprintf("%d is not an issue's number", number)}
		}
	}
	out := append([]int{}, issues...)
	slices.Sort(out)
	return slices.Compact(out), nil
}

// validHeaders checks a webhook's headers: at most MaxHeaders, each named once, by a name a header may have that
// Cobranch doesn't set itself, with a value of one line or another webhook to copy it from, never both; neither only
// for a name of kept.
func validHeaders(headers []Header, kept []string) ([]Header, error) {
	if len(headers) > MaxHeaders {
		return nil, &auth.ValidationError{Field: "headers", Code: "webhook.headers_invalid", Message: fmt.Sprintf("a webhook's posts carry at most %d headers", MaxHeaders)}
	}
	out := make([]Header, 0, len(headers))
	for _, h := range headers {
		h.Name = strings.TrimSpace(h.Name)
		if err := validHeaderName(h.Name, out); err != nil {
			return nil, err
		}
		switch {
		case h.Value != "" && h.FromWebhookID != uuid.Nil:
			return nil, &auth.ValidationError{Field: "headers", Code: "webhook.header_invalid",
				Message: fmt.Sprintf("header %s has a value or copies one from another webhook, not both", h.Name)}
		case h.Value == "" && h.FromWebhookID == uuid.Nil && !slices.ContainsFunc(kept, func(name string) bool { return strings.EqualFold(name, h.Name) }):
			return nil, &auth.ValidationError{Field: "headers", Code: "webhook.header_invalid",
				Message: fmt.Sprintf("header %s has a value, or copies one from another webhook", h.Name)}
		case len(h.Value) > MaxHeaderValueLength || strings.ContainsFunc(h.Value, func(r rune) bool { return r != '\t' && unicode.IsControl(r) }) || !utf8.ValidString(h.Value):
			return nil, &auth.ValidationError{Field: "headers", Code: "webhook.header_invalid",
				Message: fmt.Sprintf("header %s's value is one line of at most %d bytes", h.Name, MaxHeaderValueLength)}
		}
		out = append(out, h)
	}
	return out, nil
}

// validHeaderName checks a header's name: a token (RFC 9110) of at most MaxHeaderNameLength characters, none of the
// headers Cobranch sets, and none of those already in headers.
func validHeaderName(name string, headers []Header) error {
	invalid := func(message string) error {
		return &auth.ValidationError{Field: "headers", Code: "webhook.header_invalid", Message: message}
	}
	if name == "" || len(name) > MaxHeaderNameLength || strings.IndexFunc(name, func(r rune) bool { return !isTokenChar(r) }) >= 0 {
		return invalid(fmt.Sprintf("a header's name is 1 to %d letters, digits and !#$%%&'*+-.^_`|~", MaxHeaderNameLength))
	}
	if slices.ContainsFunc(reservedHeaders, func(reserved string) bool { return strings.EqualFold(reserved, name) }) ||
		strings.HasPrefix(strings.ToLower(name), "x-cobranch-") {
		return invalid(fmt.Sprintf("Cobranch sets header %s itself", name))
	}
	if slices.ContainsFunc(headers, func(h Header) bool { return strings.EqualFold(h.Name, name) }) {
		return invalid(fmt.Sprintf("header %s is named twice", name))
	}
	return nil
}

// isTokenChar reports whether r may be part of a token, as a header's name is.
func isTokenChar(r rune) bool {
	return r < utf8.RuneSelf && (r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || strings.ContainsRune("!#$%&'*+-.^_`|~", r))
}

// Store is what the database keeps for webhooks. Each write is one transaction, which acts for actor, so the audit log
// records who changed each row.
type Store interface {
	// List lists the webhooks of the organization's own (repoID uuid.Nil) or of one of its repositories, oldest first.
	List(ctx context.Context, orgID, repoID uuid.UUID) ([]Webhook, error)
	// Get finds a webhook, or ErrNotFound.
	Get(ctx context.Context, id uuid.UUID) (Webhook, error)
	// Create writes the webhook, its headers and its signing secret sealed, and records the event: ErrNotFound when its
	// repository isn't the organization's, ErrTooMany when the place keeps maxCount webhooks already.
	Create(ctx context.Context, actor uuid.UUID, w Webhook, sealedHeaders, sealedSecret []byte, maxCount int) (Webhook, error)
	// SealedHeaders reads the webhook's header names and their values, sealed together; nil without headers.
	SealedHeaders(ctx context.Context, id uuid.UUID) ([]string, []byte, error)
	// Replace replaces the webhook's URL, events, branches, issues, body format and headers (w's), sealed, if it is still
	// at version (any with AnyVersion), and records the event: ErrChanged otherwise, ErrNotFound when it's gone.
	Replace(ctx context.Context, actor uuid.UUID, id uuid.UUID, version int64, w Webhook, sealedHeaders []byte) (Webhook, error)
	// ReplaceSigningSecret gives the webhook a new signing secret, sealed, and its hint, and records the event.
	ReplaceSigningSecret(ctx context.Context, actor uuid.UUID, id uuid.UUID, sealedSecret []byte, hint string) (Webhook, error)
	// Delete deletes the webhook and its deliveries if it is still at version (any with AnyVersion), and records the
	// event: ErrChanged otherwise, ErrNotFound when it's gone.
	Delete(ctx context.Context, actor uuid.UUID, id uuid.UUID, version int64) error
	// Deliveries reads a page of the webhook's deliveries, newest first, after before (from the newest when zero), of
	// at most limit, and where the next page starts.
	Deliveries(ctx context.Context, webhookID uuid.UUID, before Cursor, limit int) (DeliveryPage, error)
	// TransactionSnapshot reads the database's transactions now: below the oldest running one, or the next one when none
	// is, every event recorded is settled, committed or gone, and every event recorded later is at it or above.
	TransactionSnapshot(ctx context.Context, orgID uuid.UUID) (TransactionSnapshot, error)
	// RecentEvents reads the organization's events that q names, in the order they were recorded.
	RecentEvents(ctx context.Context, orgID uuid.UUID, q RecentQuery) ([]RecordedEvent, error)
}
