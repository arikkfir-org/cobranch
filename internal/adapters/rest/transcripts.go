package rest

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"strconv"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/auth"
)

// defaultTranscriptPage is how many entries a page holds unless the request names a limit.
const defaultTranscriptPage = 100

// transcriptEntry is e as the API shows it, with its ETag: an entry never changes, so its first version is its only
// one.
func transcriptEntry(e agents.Entry) (TranscriptEntry, string, error) {
	body := TranscriptEntry{Seq: e.Seq, Kind: TranscriptEntryKind(e.Kind), Body: e.Body, Html: optional(e.HTML), CreatedAt: e.CreatedAt.UTC()}
	tag, err := versionTag(1, body)
	return body, tag, err
}

// transcriptPath is where entry seq of the organization's task number is, relative to the API's base.
func transcriptPath(org string, number int64, seq int) string {
	return taskPath(org, number) + "/transcript/" + strconv.Itoa(seq)
}

// transcriptOrg finds the organization of the transcript a request names. A task token finds its own task's by the
// task it works, without org.read, which an agent holding only repository roles lacks, and agents.Service then holds it
// to that task; any other request finds it as agentOrg does.
func (a api) transcriptOrg(ctx context.Context, slug string) (agents.Viewer, uuid.UUID, string, error) {
	if who, ok := auth.Viewer(ctx); ok && who.Credential.Kind == auth.CredentialTaskToken {
		w, err := a.agents.Work(ctx, who.User)
		if err != nil {
			return agents.Viewer{}, uuid.Nil, "", fail(err, "task")
		}
		if w.OrgSlug == slug {
			return who.User, w.Task.OrgID, w.OrgSlug, nil
		}
	}
	return a.agentOrg(ctx, slug)
}

// GetMyTask answers the task the request's task token works, for the agent's harness to start from.
func (a api) GetMyTask(ctx context.Context, _ GetMyTaskRequestObject) (GetMyTaskResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	w, err := a.agents.Work(ctx, v)
	if err != nil {
		return nil, fail(err, "task")
	}
	out := GetMyTask200JSONResponse{OrganizationSlug: w.OrgSlug, Task: task(w.Task), AgentInstructions: w.AgentInstructions, AgentEmail: w.AgentEmail}
	if w.IssueNumber != 0 {
		out.IssueNumber, out.IssueKey = &w.IssueNumber, &w.IssueKey
	}
	if c := w.Conversation; c != nil {
		out.Conversation = &MyTaskConversation{RepositorySlug: optional(c.RepoSlug), AgentID: optionalID(c.AgentID)}
	}
	if w.BranchArchived {
		out.BranchArchived = &w.BranchArchived
	}
	return out, nil
}

// ListTranscript lists a page of the entries of one of the organization's tasks, in order.
func (a api) ListTranscript(ctx context.Context, req ListTranscriptRequestObject) (ListTranscriptResponseObject, error) {
	v, orgID, _, err := a.transcriptOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	after, limit := 0, defaultTranscriptPage
	if req.Params.After != nil {
		after = *req.Params.After
	}
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	entries, err := a.agents.Transcript(ctx, v, orgID, req.Number, after, limit)
	if err != nil {
		return nil, fail(err, "task")
	}
	out := ListTranscript200JSONResponse{}
	out.Body.Entries = make([]TranscriptEntry, 0, len(entries))
	for _, e := range entries {
		apiTranscriptEntry, _, err := transcriptEntry(e)
		if err != nil {
			return nil, err
		}
		out.Body.Entries = append(out.Body.Entries, apiTranscriptEntry)
	}
	if len(entries) == limit {
		next := url.Values{"after": {strconv.Itoa(entries[len(entries)-1].Seq)}, "limit": {strconv.Itoa(limit)}}
		link := `<?` + next.Encode() + `>; rel="next"`
		out.Headers.Link = &link
	}
	return out, nil
}

// AppendTranscript appends the next entry to the transcript of one of the organization's tasks, as its own token.
func (a api) AppendTranscript(ctx context.Context, req AppendTranscriptRequestObject) (AppendTranscriptResponseObject, error) {
	v, orgID, slug, err := a.transcriptOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	if req.Body == nil {
		return nil, refuse(http.StatusBadRequest, "body.invalid", "Send the entry as JSON.")
	}
	e, created, err := a.agents.Append(ctx, v, orgID, req.Number, agents.Entry{Seq: req.Body.Seq, Kind: agents.EntryKind(req.Body.Kind), Body: req.Body.Body})
	if err != nil {
		return nil, fail(err, "task")
	}
	body, tag, err := transcriptEntry(e)
	if err != nil {
		return nil, err
	}
	if !created {
		return AppendTranscript200JSONResponse{Body: body, Headers: AppendTranscript200ResponseHeaders{ETag: tag}}, nil
	}
	return AppendTranscript201JSONResponse{Body: body, Headers: AppendTranscript201ResponseHeaders{ETag: tag,
		Location: transcriptPath(slug, req.Number, e.Seq)}}, nil
}

// GetTranscriptEntry answers one entry of a task's transcript by its number.
func (a api) GetTranscriptEntry(ctx context.Context, req GetTranscriptEntryRequestObject) (GetTranscriptEntryResponseObject, error) {
	v, orgID, _, err := a.transcriptOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	entries, err := a.agents.Transcript(ctx, v, orgID, req.Number, req.Seq-1, 1)
	if err != nil {
		return nil, fail(err, "task")
	}
	if len(entries) == 0 || entries[0].Seq != req.Seq {
		return nil, refuse(http.StatusNotFound, "transcript_entry.not_found", "The task's transcript has no such entry.")
	}
	body, tag, err := transcriptEntry(entries[0])
	if err != nil {
		return nil, err
	}
	if matches(req.Params.IfNoneMatch, tag) {
		return GetTranscriptEntry304Response{Headers: GetTranscriptEntry304ResponseHeaders{ETag: tag}}, nil
	}
	return GetTranscriptEntry200JSONResponse{Body: body, Headers: GetTranscriptEntry200ResponseHeaders{ETag: tag}}, nil
}

// GetTranscriptStream streams one of the organization's tasks and its transcript while the task works, as server-sent
// events (agents.FollowTranscript).
func (a api) GetTranscriptStream(ctx context.Context, req GetTranscriptStreamRequestObject) (GetTranscriptStreamResponseObject, error) {
	v, orgID, _, err := a.transcriptOrg(ctx, req.Org)
	if err != nil {
		return nil, err
	}
	after := 0
	if req.Params.LastEventID != nil && *req.Params.LastEventID != "" {
		// An entry's number is a PostgreSQL integer, which holds 32 bits.
		seq, err := strconv.ParseInt(*req.Params.LastEventID, 10, 32)
		if err != nil || seq < 0 {
			return nil, refuse(http.StatusBadRequest, "cursor.invalid", "Send the ID of the last entries event the stream sent.")
		}
		after = int(seq)
	}
	streamCtx, closeStream, err := openStream(ctx, "log_stream.limit")
	if err != nil {
		return nil, err
	}
	events, err := a.agents.FollowTranscript(streamCtx, v, orgID, req.Number, after)
	if err != nil {
		closeStream()
		return nil, fail(err, "task")
	}
	return transcriptStream{eventStream{frames: eventFrames(streamCtx, events, transcriptEvent), keepAlive: streamKeepAlive, close: closeStream}}, nil
}

// transcriptStream answers a task's stream.
type transcriptStream struct{ eventStream }

func (s transcriptStream) VisitGetTranscriptStreamResponse(w http.ResponseWriter) error {
	return s.write(w)
}

// transcriptEvent is one event of a task's stream as the API writes it: the task as getTask answers it, or new
// entries of its transcript, whose ID is the number of the last one.
func transcriptEvent(e agents.TranscriptEvent) (serverEvent, error) {
	switch e.Kind {
	case agents.TranscriptEventState, agents.TranscriptEventEnd:
		return serverEvent{name: string(e.Kind), data: task(e.Task)}, nil
	case agents.TranscriptEventEntries:
		out := TranscriptEntries{Entries: make([]TranscriptEntry, 0, len(e.Entries))}
		for _, entry := range e.Entries {
			apiTranscriptEntry, _, err := transcriptEntry(entry)
			if err != nil {
				return serverEvent{}, err
			}
			out.Entries = append(out.Entries, apiTranscriptEntry)
		}
		var id string
		if n := len(e.Entries); n > 0 {
			id = strconv.Itoa(e.Entries[n-1].Seq)
		}
		return serverEvent{name: string(e.Kind), id: id, data: out}, nil
	}
	return serverEvent{}, fmt.Errorf("a task's stream has no event %q", e.Kind)
}
