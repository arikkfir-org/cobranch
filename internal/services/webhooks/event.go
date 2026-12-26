package webhooks

import (
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// Event is what a delivery posts: an event's ID, which a receiver ignores a repeat by, its kind and time, who did it,
// and the IDs, names and REST URLs of what it happened to. It is thin: the receiver reads the rest through the API with
// its own credential, so a webhook reveals nothing its receiver may not read. The transaction that records the event
// writes it (db/migrations/00111_webhooks.sql), without its URLs, which WithURLs adds.
type Event struct {
	ID           uuid.UUID    `json:"id"`
	Kind         Kind         `json:"kind"`
	At           time.Time    `json:"at"`
	Actor        Actor        `json:"actor"`
	Organization Organization `json:"organization"`
	Repository   *Repository  `json:"repository,omitempty"`
	// Action is what happened to an issue of an issue.changed event: created, imported, changed, deleted, branch_linked,
	// branch_unlinked, relation_added, relation_removed, artifact_added, artifact_opened, artifact_closed or
	// artifact_removed; to the auto-merge of an auto_merge.changed event: on, taken_over, queued, unqueued or off; or to
	// the run, the delivery or the task of a run.stalled, delivery.stalled or task.stalled event: stalled or resumed.
	Action    string         `json:"action,omitempty"`
	Push      *Push          `json:"push,omitempty"`
	Branch    *Branch        `json:"branch,omitempty"`
	AutoMerge *AutoMerge     `json:"autoMerge,omitempty"`
	Review    *Review        `json:"review,omitempty"`
	Issue     *Issue         `json:"issue,omitempty"`
	Thread    *Thread        `json:"thread,omitempty"`
	Message   *Message       `json:"message,omitempty"`
	Run       *Run           `json:"run,omitempty"`
	Delivery  *EventDelivery `json:"delivery,omitempty"`
	Task      *Task          `json:"task,omitempty"`
}

// Actor is who did what an event says: a person, an agent, a job or Cobranch itself, by kind.
type Actor struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name,omitempty"`
	Kind string    `json:"kind,omitempty"`
}

// Organization is the organization an event happened in.
type Organization struct {
	ID   uuid.UUID `json:"id"`
	Slug string    `json:"slug"`
	URL  string    `json:"url,omitempty"`
}

// Repository is the repository an event happened in.
type Repository struct {
	ID   uuid.UUID `json:"id"`
	Slug string    `json:"slug"`
	URL  string    `json:"url,omitempty"`
}

// Push is a push: how many commits it brought, how many refs it moved, and the first 50 of them.
type Push struct {
	ID          uuid.UUID   `json:"id"`
	CommitCount int         `json:"commitCount"`
	RefCount    int         `json:"refCount"`
	Refs        []RefUpdate `json:"refs"`
}

// RefUpdate is a ref a push moved, from Old to New; a zero object name for a ref it created or deleted.
type RefUpdate struct {
	Name string `json:"name"`
	Old  string `json:"old"`
	New  string `json:"new"`
}

// Branch is a branch, by its name; with its head, and for a change of its status the status and the one before.
type Branch struct {
	ID             uuid.UUID `json:"id"`
	Name           string    `json:"name"`
	Head           string    `json:"head,omitempty"`
	Status         string    `json:"status,omitempty"`
	PreviousStatus string    `json:"previousStatus,omitempty"`
	URL            string    `json:"url,omitempty"`
}

// AutoMerge is the auto-merge of the event's branch: its holder, whose merge it makes, its method, none for the base's,
// once queued or unqueued, the head it is or was queued at, and once it went off, why, at which head and
// with what message, as the branch's autoMergeEnded says.
type AutoMerge struct {
	Holder  Actor  `json:"holder"`
	Method  string `json:"method,omitempty"`
	Reason  string `json:"reason,omitempty"`
	Head    string `json:"head,omitempty"`
	Message string `json:"message,omitempty"`
	URL     string `json:"url,omitempty"`
}

// Review is a review submitted on a commit, with the live branches at that commit when it was submitted.
type Review struct {
	ID       uuid.UUID `json:"id"`
	SHA      string    `json:"sha"`
	State    string    `json:"state"`
	Branches []Branch  `json:"branches"`
	URL      string    `json:"url,omitempty"`
}

// Issue is an issue, by its number and its identifier, such as ACME-42, with where it stands and who set that last. Its
// kind is issue or epic, and Epic is the epic it is in, nil when the issue's repository isn't the epic's.
type Issue struct {
	ID           uuid.UUID `json:"id"`
	Kind         string    `json:"kind,omitempty"`
	Number       int       `json:"number"`
	Identifier   string    `json:"identifier,omitempty"`
	Title        string    `json:"title"`
	Status       string    `json:"status,omitempty"`
	StatusOrigin string    `json:"statusOrigin,omitempty"`
	Epic         *Epic     `json:"epic,omitempty"`
	URL          string    `json:"url,omitempty"`
}

// Epic is the epic of an issue.
type Epic struct {
	ID         uuid.UUID `json:"id"`
	Number     int       `json:"number"`
	Identifier string    `json:"identifier"`
}

// Thread is a thread of a branch's chat or an issue's, which the event's Branch or Issue names.
type Thread struct {
	ID  uuid.UUID `json:"id"`
	URL string    `json:"url,omitempty"`
}

// Message is a message of the event's thread.
type Message struct {
	ID  uuid.UUID `json:"id"`
	URL string    `json:"url,omitempty"`
}

// Run is a run of a job, by its number in its repository, and how it ended; one that is stalled says why it can't
// start, in Cobranch's words.
type Run struct {
	ID     uuid.UUID `json:"id"`
	Number int64     `json:"number"`
	State  string    `json:"state"`
	SHA    string    `json:"sha"`
	Ref    string    `json:"ref"`
	Reason string    `json:"reason,omitempty"`
	Job    *Job      `json:"job,omitempty"`
	URL    string    `json:"url,omitempty"`
}

// Job is the job a run is of.
type Job struct {
	ID   uuid.UUID `json:"id"`
	Name string    `json:"name"`
}

// EventDelivery is a delivery into an environment, by its number in its repository, and how it ended. Tag is the tag
// it delivers into a target's environment of tags. DryRun says it applied nothing. Branches are the branches whose
// merges into main it carries since the environment's delivery
// that last succeeded, each with the head merged, the 50 merged last at most: a delivery of main's commit names them,
// so whoever follows a branch learns when its merge is delivered. One that is stalled, or whose root Root is, says why
// it can't start, in Cobranch's words.
type EventDelivery struct {
	ID          uuid.UUID   `json:"id"`
	Number      int64       `json:"number"`
	Kind        string      `json:"kind"`
	State       string      `json:"state"`
	SHA         string      `json:"sha,omitempty"`
	Tag         string      `json:"tag,omitempty"`
	DryRun      bool        `json:"dryRun,omitempty"`
	Root        string      `json:"root,omitempty"`
	Reason      string      `json:"reason,omitempty"`
	Environment Environment `json:"environment"`
	Branches    []Branch    `json:"branches,omitempty"`
	URL         string      `json:"url,omitempty"`
}

// Task is an agent's task, by its number in its organization; one that is stalled says what its pod waits for, in
// Cobranch's words.
type Task struct {
	ID     uuid.UUID `json:"id"`
	Number int64     `json:"number"`
	State  string    `json:"state"`
	Reason string    `json:"reason,omitempty"`
	URL    string    `json:"url,omitempty"`
}

// Environment is the environment a delivery went into, by the branch it delivers; none for a target's environment of
// tags.
type Environment struct {
	ID     uuid.UUID `json:"id"`
	Branch string    `json:"branch,omitempty"`
}

// WithURLs is event, as the transaction that recorded it wrote it, with the REST URL of each thing it names under
// restURL, the REST API's public URL; as it is when restURL is empty, since the installation's API has no public URL.
func WithURLs(event json.RawMessage, restURL string) (json.RawMessage, error) {
	if restURL == "" {
		return event, nil
	}
	var e Event
	if err := json.Unmarshal(event, &e); err != nil {
		return nil, fmt.Errorf("reading the event: %w", err)
	}
	e.addURLs(strings.TrimSuffix(restURL, "/") + "/v1")
	out, err := json.Marshal(e)
	if err != nil {
		return nil, fmt.Errorf("writing the event: %w", err)
	}
	return out, nil
}

// addURLs sets the URL, under api, of each thing e names that the REST API has a path for.
func (e *Event) addURLs(api string) {
	org := api + "/orgs/" + url.PathEscape(e.Organization.Slug)
	e.Organization.URL = org
	repo := ""
	if e.Repository != nil {
		repo = org + "/repos/" + url.PathEscape(e.Repository.Slug)
		e.Repository.URL = repo
	}
	chat := ""
	if e.Issue != nil && e.Action != "deleted" {
		e.Issue.URL = org + "/issues/" + strconv.Itoa(e.Issue.Number)
		chat = e.Issue.URL + "/chat"
	}
	if e.Task != nil {
		e.Task.URL = org + "/tasks/" + strconv.FormatInt(e.Task.Number, 10)
	}
	if repo == "" {
		e.addChatURLs(chat)
		return
	}
	branchURL := func(b *Branch) {
		b.URL = repo + "/branches/" + url.PathEscape(b.Name)
	}
	if e.Branch != nil {
		branchURL(e.Branch)
		chat = e.Branch.URL + "/chat"
		if e.AutoMerge != nil {
			e.AutoMerge.URL = e.Branch.URL + "/auto-merge"
		}
	}
	if e.Review != nil {
		e.Review.URL = repo + "/reviews/" + e.Review.ID.String()
		for i := range e.Review.Branches {
			branchURL(&e.Review.Branches[i])
		}
	}
	if e.Run != nil {
		e.Run.URL = repo + "/runs/" + strconv.FormatInt(e.Run.Number, 10)
	}
	if e.Delivery != nil {
		e.Delivery.URL = repo + "/deliveries/" + strconv.FormatInt(e.Delivery.Number, 10)
		for i := range e.Delivery.Branches {
			branchURL(&e.Delivery.Branches[i])
		}
	}
	e.addChatURLs(chat)
}

// addChatURLs sets the URLs of e's thread and message in chat, the chat of its branch or its issue; none when chat is
// empty.
func (e *Event) addChatURLs(chat string) {
	if chat == "" || e.Thread == nil {
		return
	}
	e.Thread.URL = chat + "/threads/" + e.Thread.ID.String()
	if e.Message != nil {
		e.Message.URL = e.Thread.URL + "/messages/" + e.Message.ID.String()
	}
}

// Body is what a post of event carries in format: the event itself, or {"text": ...} with its JSON as the text.
func Body(event json.RawMessage, format BodyFormat) ([]byte, error) {
	if format != BodyText {
		return event, nil
	}
	body, err := json.Marshal(struct {
		Text string `json:"text"`
	}{Text: string(event)})
	if err != nil {
		return nil, fmt.Errorf("wrapping the event as text: %w", err)
	}
	return body, nil
}
