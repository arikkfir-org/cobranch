package harness_test

import (
	"context"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strings"
	"testing"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/harness"
)

// toolServer offers get_issue, which only reads, create_issue, delete_label, which is safe to repeat, and an admin's
// tool, or fails to with listErr. It keeps the calls it took, and answers each with callErr or "ACME-43".
type toolServer struct {
	listErr, callErr error
	calls            []string
}

func (s *toolServer) ServerTools(context.Context) ([]harness.ServerTool, error) {
	spec := func(name string) harness.Spec {
		return harness.Spec{Name: name, Description: "Does " + name + ".", Parameters: json.RawMessage(`{"of":"` + name + `"}`)}
	}
	return []harness.ServerTool{{Spec: spec("get_issue"), ReadOnly: true}, {Spec: spec("create_issue")}, {Spec: spec("delete_label"), Repeatable: true},
		{Spec: spec("admin_list_users"), ReadOnly: true}}, s.listErr
}

func (s *toolServer) CallTool(_ context.Context, t harness.ServerTool, input json.RawMessage) (string, error) {
	s.calls = append(s.calls, t.Name+" "+string(input))
	if s.callErr != nil {
		return "", s.callErr
	}
	return "ACME-43", nil
}

// under is the transcript of a task whose pod stopped after its model asked for c, before c had a result.
func under(t *testing.T, c harness.Call) []agents.Entry {
	t.Helper()
	c.Key = "0193a8c2-5c1e-7f20-9d4b-3e1f6a2b7c90"
	raw, err := json.Marshal(calling(c))
	if err != nil {
		t.Fatal(err)
	}
	return entry(entry(nil, agents.EntryInput, `{"text":"# Sweep"}`), agents.EntryTurn, string(raw))
}

// resultOf is what a result entry's model reads, and whether its call failed.
func resultOf(t *testing.T, e agents.Entry) (string, bool) {
	t.Helper()
	var r struct {
		Text  string `json:"text"`
		Error bool   `json:"error"`
	}
	if err := json.Unmarshal(e.Body, &r); err != nil {
		t.Fatal(err)
	}
	return r.Text, r.Error
}

func TestToolServer(t *testing.T) {
	const wantDoubt = "It may have happened: read what it would have changed before you call it again."
	create := call("a", "cobranch", `{"tool":"create_issue","input":"{\"org\":\"acme\"}"}`)
	tests := []struct {
		name string
		// call is what the model asks for first, or with interrupted, what it asked for before its pod stopped.
		call        harness.Call
		interrupted bool
		server      toolServer
		wantCalls   []string
		wantResult  string
		wantFailed  bool
	}{
		{name: "describes the tools asked for", call: call("a", "cobranch_tools", `{"tools":["create_issue","sweep"]}`),
			wantResult: "## create_issue\n\nDoes create_issue.\n\nInput: {\"of\":\"create_issue\"}\n\nthere is no Cobranch tool \"sweep\" for this task: cobranch_tools lists those there are"},
		{name: "describes none unless it is asked for some", call: call("a", "cobranch_tools", `{"tools":[]}`), wantFailed: true,
			wantResult: "cobranch_tools failed: it takes tools, a list of the tools' names"},
		{name: "calls a tool", call: create, wantCalls: []string{`create_issue {"org":"acme"}`}, wantResult: "ACME-43"},
		{name: "takes the input as an object too", call: call("a", "cobranch", `{"tool":"create_issue","input":{"org":"acme"}}`),
			wantCalls: []string{`create_issue {"org":"acme"}`}, wantResult: "ACME-43"},
		{name: "calls a tool that takes nothing", call: call("a", "cobranch", `{"tool":"get_issue"}`), wantCalls: []string{"get_issue {}"}, wantResult: "ACME-43"},
		{name: "refuses an input that is no object", call: call("a", "cobranch", `{"tool":"create_issue","input":"acme"}`), wantFailed: true,
			wantResult: "cobranch failed: input isn't a JSON object: invalid character 'a' looking for beginning of value"},
		{name: "calls no tool of the installation's admins", call: call("a", "cobranch", `{"tool":"admin_list_users","input":"{}"}`), wantFailed: true,
			wantResult: `cobranch failed: there is no Cobranch tool "admin_list_users" for this task: cobranch_tools lists those there are`},
		{name: "says why a call failed", call: create, server: toolServer{callErr: errors.New("403 forbidden")}, wantCalls: []string{`create_issue {"org":"acme"}`},
			wantFailed: true, wantResult: "cobranch failed: create_issue: 403 forbidden"},
		{name: "says that a change without an answer may have happened", call: create, server: toolServer{callErr: harness.ErrNoAnswer},
			wantCalls: []string{`create_issue {"org":"acme"}`}, wantFailed: true, wantResult: "cobranch failed: create_issue: cobranch gave no answer. " + wantDoubt},
		{name: "says no such thing of a read", call: call("a", "cobranch", `{"tool":"get_issue"}`), server: toolServer{callErr: harness.ErrNoAnswer},
			wantCalls: []string{"get_issue {}"}, wantFailed: true, wantResult: "cobranch failed: get_issue: cobranch gave no answer"},
		{name: "makes no change again that its pod stopped in", call: create, interrupted: true, wantFailed: true,
			wantResult: "cobranch failed: the task's pod stopped during this call, and it wasn't made again. " + wantDoubt},
		{name: "reads again what its pod stopped in", call: call("a", "cobranch", `{"tool":"get_issue"}`), interrupted: true, wantCalls: []string{"get_issue {}"},
			wantResult: "ACME-43"},
		{name: "repeats what changes nothing more", call: call("a", "cobranch", `{"tool":"delete_label"}`), interrupted: true, wantCalls: []string{"delete_label {}"},
			wantResult: "ACME-43"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, m := &cobranch{work: agents.Work{OrgSlug: "acme", Task: agents.Task{Number: 7, Title: "Sweep", State: agents.TaskRunning}}},
				&model{turns: []harness.Turn{calling(tt.call), done}}
			if tt.interrupted {
				c.entries, m.turns = under(t, tt.call), []harness.Turn{done}
			}
			if err := harness.New(c, m, 0).WithToolServer(&tt.server).Run(t.Context()); err != nil {
				t.Fatalf("Run() = %v", err)
			}
			if !slices.Equal(tt.server.calls, tt.wantCalls) {
				t.Errorf("the server took %q, want %q", tt.server.calls, tt.wantCalls)
			}
			if text, failed := resultOf(t, c.entries[2]); text != tt.wantResult || failed != tt.wantFailed {
				t.Errorf("the model reads %q, failed %t; want %q, %t", text, failed, tt.wantResult, tt.wantFailed)
			}
		})
	}
}

// TestToolServerOnlyDoubtsWhatRan checks that of a turn's calls, only the one its pod stopped in counts as made.
func TestToolServerOnlyDoubtsWhatRan(t *testing.T) {
	c := &cobranch{work: agents.Work{OrgSlug: "acme", Task: agents.Task{Number: 7, Title: "Sweep", State: agents.TaskRunning}}}
	c.entries = entry(entry(nil, agents.EntryInput, `{"text":"# Sweep"}`), agents.EntryTurn, `{"calls":[`+
		`{"id":"a","name":"cobranch","key":"k1","arguments":{"tool":"create_issue","input":"{\"title\":\"One\"}"}},`+
		`{"id":"b","name":"cobranch","key":"k2","arguments":{"tool":"create_issue","input":"{\"title\":\"Two\"}"}},`+
		`{"id":"c","name":"cobranch","key":"k3","arguments":{"tool":"create_issue","input":"{\"title\":\"Three\"}"}}]}`)
	c.entries = entry(c.entries, agents.EntryResult, `{"callId":"a","name":"cobranch","text":"ACME-42"}`)
	s := &toolServer{}
	if err := harness.New(c, &model{turns: []harness.Turn{done}}, 0).WithToolServer(s).Run(t.Context()); err != nil {
		t.Fatalf("Run() = %v", err)
	}
	if want := []string{`create_issue {"title":"Three"}`}; !slices.Equal(s.calls, want) {
		t.Errorf("the server took %q, want %q", s.calls, want)
	}
}

// TestToolServerTools checks which of the server's tools a task's model is told of.
func TestToolServerTools(t *testing.T) {
	tests := []struct {
		name   string
		server harness.ToolServer
		kit    harness.Kit
		// want is how the list of the tools' names ends; empty for no such tools.
		want string
	}{
		{name: "all but the admins'", server: &toolServer{}, want: "The tools: get_issue, create_issue, delete_label."},
		{name: "those its kind lets it call", server: &toolServer{}, kit: harness.Kit{MayCall: func(t harness.ServerTool) bool { return t.ReadOnly }},
			want: "The tools: get_issue."},
		{name: "none when the server lists none", server: &toolServer{listErr: errors.New("401")}},
		{name: "none without a server"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c, m := &cobranch{work: agents.Work{OrgSlug: "acme", Task: agents.Task{Number: 7, Title: "Sweep", State: agents.TaskRunning, Kind: "review"}}},
				&model{turns: []harness.Turn{done}}
			h := harness.New(c, m, 0).Handle("review", &kind{kit: tt.kit})
			if tt.server != nil {
				h.WithToolServer(tt.server)
			}
			if err := h.Run(t.Context()); err != nil {
				t.Fatalf("Run() = %v", err)
			}
			described := map[string]string{}
			for _, s := range m.requests[0].Tools {
				described[s.Name] = s.Description
			}
			_, callable := described["cobranch"]
			if got := described["cobranch_tools"]; !strings.HasSuffix(got, tt.want) || callable != (tt.want != "") || (got != "") != callable {
				t.Errorf("cobranch_tools is described as %q, cobranch offered: %t; want %q", got, callable, tt.want)
			}
		})
	}
}

// TestPromptNamesTools checks what each task's system prompt says of the server's tools, and that every tool it names
// is one the task is offered or one of PromptedTools.
func TestPromptNamesTools(t *testing.T) {
	const describes, history, artifact = "set_branch_description", "get_archived_branch", "create_repository_artifact"
	branch := agents.Task{RepoSlug: "website", Branch: "tidy"}
	tests := []struct {
		name   string
		work   agents.Work
		quiet  bool
		absent bool
		want   []string
		not    []string
	}{
		{name: "a branch's task", work: agents.Work{Task: branch}, want: []string{describes, history, artifact, "after get_artifact, whose etag it takes", "Give its ID to post_message"}, not: []string{"list_tasks"}},
		{name: "an archived branch's task", work: agents.Work{Task: branch, BranchArchived: true}, want: []string{history, artifact}, not: []string{describes}},
		{name: "a task in a conversation with its agent", work: agents.Work{Conversation: &agents.Conversation{AgentID: scout}},
			want: []string{"list_tasks", "create_organization_artifact"}, not: []string{describes, history}},
		{name: "a task in a conversation with a repository", work: agents.Work{Conversation: &agents.Conversation{RepoSlug: "website"}}, want: []string{history, artifact},
			not: []string{"list_tasks", describes}},
		{name: "an issue's task, whose artifacts are the organization's", work: agents.Work{IssueNumber: 42, Task: agents.Task{RepoSlug: "website"}},
			want: []string{"create_organization_artifact", history, "Give its ID to post_message"}, not: []string{artifact, describes}},
		{name: "a task without a chat", want: []string{"create_organization_artifact"}, not: []string{"post_message"}},
		{name: "a review", work: agents.Work{Task: branch}, quiet: true, want: []string{history}, not: []string{describes, artifact, "post_message"}},
		{name: "a task that got no tools of the server", work: agents.Work{Task: branch}, absent: true, not: []string{"cobranch_tools", describes, history, artifact}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			w := tt.work
			w.OrgSlug, w.Task.Number, w.Task.State, w.Task.Kind, w.Task.Agent.ID = "acme", 7, agents.TaskRunning, "review", scout
			m, s := &model{turns: []harness.Turn{done}}, &toolServer{}
			if tt.absent {
				s.listErr = errors.New("401")
			}
			if err := harness.New(&cobranch{work: w}, m, 0).Handle("review", &kind{kit: harness.Kit{Quiet: tt.quiet}}).WithToolServer(s).Run(t.Context()); err != nil {
				t.Fatalf("Run() = %v", err)
			}
			prompts(t, m, tt.want, tt.not)
			offered := toolNames(m.requests[0])
			for _, name := range regexp.MustCompile(`[a-z]+(_[a-z]+)+`).FindAllString(m.requests[0].System, -1) {
				if !slices.Contains(harness.PromptedTools, name) && !slices.Contains(offered, name) {
					t.Errorf("the system prompt names %s, which is neither offered nor one of PromptedTools", name)
				}
			}
		})
	}
}
