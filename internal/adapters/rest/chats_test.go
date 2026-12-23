package rest

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/chats"
	"cobranch.dev/internal/services/orgs/orgstest"
)

// chatStep is one request of a conversation on feature/login's chat, against one fixture: path is relative to the
// chat's, and may name {thread} and {message}, the last ones started and posted.
type chatStep struct {
	name    string
	viewer  func(f *orgFixture) *auth.Authentication
	method  string
	path    string
	body    string
	ifMatch string
	// move is the commit feature/login moves to before the request; empty leaves it.
	move string
	// rename is the slug website takes, as the chat sees it, before the request; empty leaves it.
	rename string
	// ifNoneMatch is the ETag the caller holds; ifMatch and it may name {tag}, the last ETag answered.
	ifNoneMatch string
	wantStatus  int
	wantCode    string
	want        []string
	wantHeader  map[string]string
	// wantTag is how the ETag answered starts: its version, quoted, and a dash.
	wantTag string
	// newTag is whether the ETag answered differs from the last one.
	newTag bool
}

// maxAs is Max, holding role on the website.
func maxAs(role uuid.UUID) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		f.store.Grant(f.max.User.ID, role, auth.ScopeRepository, f.website.ID)
		return &f.max
	}
}

// agentOnTask is Scout, a Developer on the website, through the token of its task numbered number, whose number the
// chats know.
func agentOnTask(number int64) func(*orgFixture) *auth.Authentication {
	return func(f *orgFixture) *auth.Authentication {
		a := working(number)(f)
		f.store.Grant(f.scout.ID, auth.RoleDeveloper, auth.ScopeRepository, f.website.ID)
		f.chatStore.Names[f.scout.ID] = "Scout"
		f.chatStore.Tasks[a.Credential.Task.ID] = number
		return a
	}
}

func TestChats(t *testing.T) {
	t.Parallel()
	const chat = "/v1/orgs/acme/repos/website/branches/feature%2Flogin/chat"
	anchor := `"anchor":{"sha":"` + shaOf("c") + `","path":"README.md","startLine":1,"endLine":2}`
	steps := []chatStep{
		{name: "an Owner starts an anchored thread", viewer: olivia, method: "POST", path: "/threads", body: `{"body":"Why *this*?",` + anchor + `}`,
			wantStatus: 201, want: []string{`"outdated":false`, `"html":"\u003cp\u003eWhy \u003cem\u003ethis\u003c/em\u003e?`, `"startedBy":{"displayName":"Olivia"`,
				`"position":{"changed":false,"endLine":3,"path":"README.md","sha":"` + shaOf("c") + `","side":"head","startLine":2}`},
			wantTag: `"1-`, wantHeader: map[string]string{"Location": chat + "/threads/{thread}"}},
		{name: "a Reader reads the chat", viewer: maxAs(auth.RoleReader), method: "GET", path: "", wantStatus: 200,
			want: []string{`"updatesCursor":"1"`, `"id":"{thread}"`, `"path":"README.md"`, `"side":"head","startLine":2`}},
		{name: "a Reader may not post", viewer: maxAs(auth.RoleReader), method: "POST", path: "/threads/{thread}/messages", body: `{"body":"Hi"}`,
			wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "a Developer replies", viewer: maxAs(auth.RoleDeveloper), method: "POST", path: "/threads/{thread}/messages", body: `{"body":"Because"}`,
			wantStatus: 201, want: []string{`"body":"Because"`, `"author":{"displayName":"Max"`,
				`"url":"https://cobranch.test/acme/website/branches/feature/login?tab=changes#message-{message}"`},
			wantTag: `"1-`, wantHeader: map[string]string{"Location": chat + "/threads/{thread}/messages/{message}"}},
		{name: "the reply, read", viewer: olivia, method: "GET", path: "/threads/{thread}/messages/{message}", wantStatus: 200,
			wantTag: `"1-`},
		{name: "the reply, still the one held", viewer: olivia, method: "GET", path: "/threads/{thread}/messages/{message}", ifNoneMatch: "{tag}",
			wantStatus: 304, wantTag: `"1-`},
		{name: "the reply bumped the thread's version", viewer: olivia, method: "GET", path: "/threads/{thread}", ifNoneMatch: "{tag}",
			wantStatus: 200, want: []string{`"version":2`}, wantTag: `"2-`},
		{name: "the thread, still the one held", viewer: olivia, method: "GET", path: "/threads/{thread}", ifNoneMatch: "{tag}",
			wantStatus: 304, wantTag: `"2-`},
		{name: "another's ID", viewer: olivia, method: "POST", path: "/threads/{thread}/messages", body: `{"id":"{message}","body":"Mine"}`,
			wantStatus: 409, wantCode: "chat.id_taken"},
		{name: "an edit names the ETag", viewer: maxAs(auth.RoleDeveloper), method: "PATCH", path: "/threads/{thread}/messages/{message}",
			body: `{"body":"Because, really"}`, wantStatus: 428, wantCode: "precondition.required"},
		{name: "its author edits it", viewer: maxAs(auth.RoleDeveloper), method: "PATCH", path: "/threads/{thread}/messages/{message}",
			body: `{"body":"Because, really"}`, ifMatch: `"1"`, wantStatus: 200, want: []string{`"body":"Because, really"`, `"editedAt":`},
			wantTag: `"2-`},
		{name: "a stale edit", viewer: maxAs(auth.RoleDeveloper), method: "PATCH", path: "/threads/{thread}/messages/{message}",
			body: `{"body":"Stale"}`, ifMatch: `"1"`, wantStatus: 412, wantCode: "precondition.failed"},
		{name: "another may not edit it", viewer: olivia, method: "PATCH", path: "/threads/{thread}/messages/{message}",
			body: `{"body":"Mine now"}`, ifMatch: "*", wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "a resolution from before the edit", viewer: olivia, method: "PATCH", path: "/threads/{thread}", body: `{"resolved":true}`, ifMatch: `"2"`,
			wantStatus: 412, wantCode: "precondition.failed"},
		{name: "its starter resolves the thread", viewer: olivia, method: "PATCH", path: "/threads/{thread}", body: `{"resolved":true}`, ifMatch: `"3"`,
			wantStatus: 200, want: []string{`"resolvedBy":{"displayName":"Olivia"`, `"version":4`}, wantTag: `"4-`},
		{name: "the updates, in order", viewer: olivia, method: "GET", path: "/updates?updatesCursor=0", wantStatus: 200,
			want: []string{`"updatesCursor":"4"`, `"kind":"thread.started"`, `"kind":"message.posted"`, `"kind":"message.edited"`, `"kind":"thread.resolved"`}},
		{name: "none after the last", viewer: olivia, method: "GET", path: "/updates?updatesCursor=4&waitSeconds=0", wantStatus: 200,
			want: []string{`{"updates":[],"updatesCursor":"4"}`}},
		{name: "an Owner moderates a reply away", viewer: olivia, method: "DELETE", path: "/threads/{thread}/messages/{message}", ifMatch: "*",
			wantStatus: 204},
		{name: "the deleted reply keeps its place", viewer: olivia, method: "GET", path: "/threads/{thread}", wantStatus: 200,
			want: []string{`"body":""`, `"deletedBy":{"displayName":"Olivia"`, `"url":"https://cobranch.test/acme/website/branches/feature/login?tab=changes#message-{message}"`}},
		{name: "a deleted reply takes no edit", viewer: maxAs(auth.RoleDeveloper), method: "PATCH", path: "/threads/{thread}/messages/{message}",
			body: `{"body":"Back"}`, ifMatch: "*", wantStatus: 409, wantCode: "message.deleted"},
		{name: "an agent posts through its task's token", viewer: agentOnTask(2), method: "POST", path: "/threads/{thread}/messages", body: `{"body":"Done."}`,
			wantStatus: 201, want: []string{`"author":{"displayName":"Scout"`, `"taskID":"`, `"taskNumber":2`}},
		{name: "an agent follows the chat through its task's token", viewer: agentOnTask(2), method: "GET", path: "/updates?updatesCursor=4&waitSeconds=1", wantStatus: 200,
			want: []string{`"updatesCursor":"6"`, `"kind":"message.deleted"`, `"kind":"message.posted"`, `"taskNumber":2`}},
	}
	f := newOrgFixture(t)
	var ids chatIDs
	for _, s := range append(steps, chatRefusals()...) {
		s.run(t, f, chat, &ids)
	}
}

// chatRefusals are the steps TestChats ends with: what a branch's chat refuses.
func chatRefusals() []chatStep {
	return []chatStep{
		{name: "a blank thread", viewer: olivia, method: "POST", path: "/threads", body: `{"body":" "}`, wantStatus: 400, wantCode: "body.empty"},
		{name: "a commit the repository lacks", viewer: olivia, method: "POST", path: "/threads",
			body: `{"body":"Hm","anchor":{"sha":"` + shaOf("f") + `","path":"a","startLine":1,"endLine":1}}`, wantStatus: 400, wantCode: "anchor.commit_not_found"},
		{name: "a cursor of no page", viewer: olivia, method: "GET", path: "?cursor=nope", wantStatus: 400, wantCode: "cursor.invalid"},
		{name: "after names no update", viewer: olivia, method: "GET", path: "/updates?updatesCursor=nope", wantStatus: 400, wantCode: "cursor.invalid"},
		{name: "a wait past 15 seconds", viewer: olivia, method: "GET", path: "/updates?updatesCursor=0&waitSeconds=60", wantStatus: 400, wantCode: "wait.invalid"},
		{name: "no such thread", viewer: olivia, method: "GET", path: "/threads/" + uuid.NewString(), wantStatus: 404, wantCode: "thread.not_found"},
		{name: "an outsider finds no repository", viewer: nia, method: "GET", path: "", wantStatus: 404, wantCode: "repository.not_found"},
	}
}

func TestChatTagsFollowHowItReads(t *testing.T) {
	t.Parallel()
	const chat = "/v1/orgs/acme/repos/website/branches/feature%2Flogin/chat"
	anchor := `"anchor":{"sha":"` + shaOf("c") + `","path":"README.md","startLine":1,"endLine":2}`
	steps := []chatStep{
		{name: "an Owner starts an anchored thread", viewer: olivia, method: "POST", path: "/threads", body: `{"body":"Why?",` + anchor + `}`,
			wantStatus: 201, want: []string{`"outdated":false`}, wantTag: `"1-`},
		{name: "she replies with an image", viewer: olivia, method: "POST", path: "/threads/{thread}/messages", body: `{"body":"![logo](logo.png)"}`,
			wantStatus: 201, want: []string{shaOf("c"), "/website/"}, wantTag: `"1-`},
		{name: "the reply, still the one held", viewer: olivia, method: "GET", path: "/threads/{thread}/messages/{message}", ifNoneMatch: "{tag}",
			wantStatus: 304, wantTag: `"1-`},
		{name: "a push changes how the reply reads", move: "d", viewer: olivia, method: "GET", path: "/threads/{thread}/messages/{message}", ifNoneMatch: "{tag}",
			wantStatus: 200, want: []string{shaOf("d")}, wantTag: `"1-`, newTag: true},
		{name: "a rename changes how the reply reads", rename: "site", viewer: olivia, method: "GET", path: "/threads/{thread}/messages/{message}", ifNoneMatch: "{tag}",
			wantStatus: 200, want: []string{"/site/"}, wantTag: `"1-`, newTag: true},
		{name: "the thread, outdated", viewer: olivia, method: "GET", path: "/threads/{thread}", wantStatus: 200, want: []string{`"outdated":true`}, wantTag: `"2-`},
		{name: "the thread, still the one held", viewer: olivia, method: "GET", path: "/threads/{thread}", ifNoneMatch: "{tag}", wantStatus: 304, wantTag: `"2-`},
		{name: "a change from before a push applies", move: "b", viewer: olivia, method: "PATCH", path: "/threads/{thread}", body: `{"resolved":true}`,
			ifMatch: "{tag}", wantStatus: 200, want: []string{`"version":3`}, wantTag: `"3-`, newTag: true},
	}
	f := newOrgFixture(t)
	var ids chatIDs
	for _, s := range steps {
		s.run(t, f, chat, &ids)
	}
}

// chatIDs are the last thread started and message posted, and the last ETag answered.
type chatIDs struct{ thread, message, tag string }

func (ids *chatIDs) expand(s string) string {
	return strings.NewReplacer("{thread}", ids.thread, "{message}", ids.message, "{tag}", ids.tag).Replace(s)
}

// run takes the step on chat, the path of feature/login's chat, keeping in ids the thread it starts or the message it
// posts.
func (s chatStep) run(t *testing.T, f *orgFixture, chat string, ids *chatIDs) {
	t.Helper()
	s.change(t, f)
	header := http.Header{}
	if s.ifMatch != "" {
		header.Set("If-Match", ids.expand(s.ifMatch))
	}
	if s.ifNoneMatch != "" {
		header.Set("If-None-Match", ids.expand(s.ifNoneMatch))
	}
	if s.method == "PATCH" {
		header.Set("Content-Type", "application/merge-patch+json")
	}
	rec := f.callWith(s.viewer(f), s.method, ids.expand(chat+s.path), ids.expand(s.body), header)
	if rec.Code != s.wantStatus {
		t.Fatalf("%s: status = %d, want %d: %s", s.name, rec.Code, s.wantStatus, rec.Body)
	}
	if s.wantCode != "" {
		checkBody(t, rec, "", s.wantCode)
	}
	if loc := rec.Header().Get("Location"); strings.Contains(loc, "/messages/") {
		ids.message = loc[strings.LastIndex(loc, "/")+1:]
	} else if loc != "" {
		ids.thread = loc[strings.LastIndex(loc, "/")+1:]
	}
	s.checkTag(t, rec.Header().Get("ETag"), ids)
	for k, v := range s.wantHeader {
		if got := rec.Header().Get(k); got != ids.expand(v) {
			t.Errorf("%s: %s = %q, want %q", s.name, k, got, ids.expand(v))
		}
	}
	for _, w := range s.want {
		if !strings.Contains(rec.Body.String(), ids.expand(w)) {
			t.Errorf("%s: body = %s, want %s in it", s.name, rec.Body, ids.expand(w))
		}
	}
}

// change moves feature/login, or renames website as its chat sees it, as the step says.
func (s chatStep) change(t *testing.T, f *orgFixture) {
	t.Helper()
	if s.move == "" && s.rename == "" {
		return
	}
	subj, err := f.chatStore.Subject(t.Context(), f.website.ID, "feature/login")
	if err != nil {
		t.Fatalf("%s: %v", s.name, err)
	}
	if s.move != "" {
		f.chatStore.Move(subj.BranchID, shaOf(s.move))
	}
	if s.rename != "" {
		subj.RepoSlug = s.rename
		f.chatStore.SetBranch(subj)
	}
}

// checkTag checks the ETag answered against the step's, and keeps it in ids as the last one.
func (s chatStep) checkTag(t *testing.T, tag string, ids *chatIDs) {
	t.Helper()
	if tag == "" {
		if s.wantTag != "" {
			t.Errorf("%s: no ETag, want one starting %s", s.name, s.wantTag)
		}
		return
	}
	if !strings.HasPrefix(tag, s.wantTag) {
		t.Errorf("%s: ETag = %s, want it to start %s", s.name, tag, s.wantTag)
	}
	if s.newTag && tag == ids.tag {
		t.Errorf("%s: ETag = %s, the one before, want another", s.name, tag)
	}
	ids.tag = tag
}

func TestChatThreadNamesItsReview(t *testing.T) {
	t.Parallel()
	review := uuid.New()
	tests := []struct {
		name   string
		review *uuid.UUID
		want   string
	}{
		{name: "a review's comment", review: &review, want: `"reviewID":"` + review.String() + `"`},
		{name: "a thread started in the chat"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			body, err := json.Marshal(chatThread(chats.Thread{ID: uuid.New(), ReviewID: tt.review}))
			if err != nil {
				t.Fatal(err)
			}
			if got := string(body); tt.want != "" && !strings.Contains(got, tt.want) || tt.want == "" && strings.Contains(got, "reviewID") {
				t.Errorf("chatThread() = %s, want %q", got, tt.want)
			}
		})
	}
}

func TestChatCards(t *testing.T) {
	t.Parallel()
	const chat = "/v1/orgs/acme/repos/website/branches/feature%2Flogin/chat"
	plan := uuid.MustParse("0190f1b2-0000-7000-8000-0000000000d1")
	f := newOrgFixture(t)
	f.chatStore.Artifacts[plan] = chats.ArtifactRef{ID: plan, OrgID: f.acme.ID, Title: "Plan", Kind: "document"}
	f.store.Artifacts[plan] = orgstest.ArtifactScope{OrgID: f.acme.ID, RepoID: f.website.ID, OwnerID: f.olivia.User.ID, RepositoryAccess: "none",
		OrganizationAccess: "none"}
	card := `"artifact":{"id":"` + plan.String() + `","kind":"document","title":"Plan"}`
	steps := []chatStep{
		{name: "a thread whose first message is a card", viewer: olivia, method: "POST", path: "/threads", body: `{"body":"Wrote the plan.","artifactID":"` + plan.String() + `"}`,
			wantStatus: 201, want: []string{card}},
		{name: "a card one may not read", viewer: maxAs(auth.RoleDeveloper), method: "POST", path: "/threads/{thread}/messages",
			body: `{"body":"See this.","artifactID":"` + plan.String() + `"}`, wantStatus: 400, wantCode: "message.artifact_invalid"},
		{name: "the card, read by one it doesn't open for", viewer: maxAs(auth.RoleDeveloper), method: "GET", path: "/threads/{thread}", wantStatus: 200,
			want: []string{card}},
		{name: "a card of nothing", viewer: olivia, method: "POST", path: "/threads/{thread}/messages", body: `{"body":"See this.","artifactID":"` + uuid.NewString() + `"}`,
			wantStatus: 400, wantCode: "message.artifact_invalid"},
	}
	var ids chatIDs
	for _, s := range steps {
		s.run(t, f, chat, &ids)
	}
}

// archivedLogin archives feature/login, as its chat sees it, and answers its ID.
func archivedLogin(t *testing.T, f *orgFixture) uuid.UUID {
	t.Helper()
	subj, err := f.chatStore.Subject(t.Context(), f.website.ID, "feature/login")
	if err != nil {
		t.Fatal(err)
	}
	f.chatStore.Archive(subj.BranchID)
	return subj.BranchID
}

func TestArchivedChats(t *testing.T) {
	t.Parallel()
	const live = "/v1/orgs/acme/repos/website/branches/feature%2Flogin/chat"
	f := newOrgFixture(t)
	var ids chatIDs
	before := chatStep{name: "a thread started while the branch lived", viewer: olivia, method: "POST", path: "/threads", body: `{"body":"Why?"}`, wantStatus: 201}
	before.run(t, f, live, &ids)
	id := archivedLogin(t, f)
	chat := "/v1/orgs/acme/repos/website/archived-branches/" + id.String() + "/chat"
	steps := []chatStep{
		{name: "a Reader reads the chat by the branch's ID", viewer: maxAs(auth.RoleReader), method: "GET", path: "", wantStatus: 200,
			want: []string{`"updatesCursor":"1"`, `"id":"{thread}"`}},
		{name: "a Reader may not post", viewer: maxAs(auth.RoleReader), method: "POST", path: "/threads/{thread}/messages", body: `{"body":"Hi"}`,
			wantStatus: 403, wantCode: "auth.forbidden"},
		{name: "a Developer replies: the chat stays open", viewer: maxAs(auth.RoleDeveloper), method: "POST", path: "/threads/{thread}/messages",
			body: `{"body":"It moved to another branch"}`, wantStatus: 201, want: []string{`"author":{"displayName":"Max"`},
			wantHeader: map[string]string{"Location": chat + "/threads/{thread}/messages/{message}"}},
		{name: "the reply, read", viewer: olivia, method: "GET", path: "/threads/{thread}/messages/{message}", wantStatus: 200,
			want: []string{`"body":"It moved to another branch"`, `"url":"https://cobranch.test/acme/website/archived/` + id.String() + `#message-{message}"`}},
		{name: "its author edits it", viewer: maxAs(auth.RoleDeveloper), method: "PATCH", path: "/threads/{thread}/messages/{message}",
			body: `{"body":"It moved"}`, ifMatch: "*", wantStatus: 200, want: []string{`"body":"It moved"`}},
		{name: "its author deletes it", viewer: maxAs(auth.RoleDeveloper), method: "DELETE", path: "/threads/{thread}/messages/{message}", ifMatch: "*",
			wantStatus: 204},
		{name: "its starter resolves the thread", viewer: olivia, method: "PATCH", path: "/threads/{thread}", body: `{"resolved":true}`, ifMatch: "*",
			wantStatus: 200, want: []string{`"resolvedBy":{"displayName":"Olivia"`}},
		{name: "the thread, read", viewer: olivia, method: "GET", path: "/threads/{thread}", wantStatus: 200, want: []string{`"resolvedBy"`}},
		{name: "the updates, in order", viewer: olivia, method: "GET", path: "/updates?updatesCursor=1", wantStatus: 200,
			want: []string{`"kind":"message.posted"`, `"kind":"message.edited"`, `"kind":"message.deleted"`, `"kind":"thread.resolved"`}},
		{name: "a new thread names the archived branch's chat", viewer: olivia, method: "POST", path: "/threads", body: `{"body":"One more"}`, wantStatus: 201,
			wantHeader: map[string]string{"Location": chat + "/threads/{thread}"}},
		{name: "an outsider finds no repository", viewer: nia, method: "GET", path: "", wantStatus: 404, wantCode: "repository.not_found"},
	}
	for _, s := range steps {
		s.run(t, f, chat, &ids)
	}
	byName := chatStep{name: "its name finds the same chat, and names it by ID", viewer: olivia, method: "POST", path: "/threads", body: `{"body":"By name"}`,
		wantStatus: 201, wantHeader: map[string]string{"Location": chat + "/threads/{thread}"}}
	byName.run(t, f, live, &ids)
}

func TestArchivedChatsOfNoArchivedBranch(t *testing.T) {
	t.Parallel()
	f := newOrgFixture(t)
	subj, err := f.chatStore.Subject(t.Context(), f.website.ID, "feature/login")
	if err != nil {
		t.Fatal(err)
	}
	var ids chatIDs
	for _, s := range []chatStep{
		{name: "a live branch's ID", viewer: olivia, method: "GET", path: subj.BranchID.String() + "/chat", wantStatus: 404, wantCode: "branch.not_found"},
		{name: "an ID no branch has", viewer: olivia, method: "POST", path: uuid.NewString() + "/chat/threads", body: `{"body":"Hi"}`,
			wantStatus: 404, wantCode: "branch.not_found"},
		{name: "an ID that is none", viewer: olivia, method: "GET", path: "login/chat", wantStatus: 400},
	} {
		s.run(t, f, "/v1/orgs/acme/repos/website/archived-branches/", &ids)
	}
}
