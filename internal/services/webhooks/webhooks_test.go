package webhooks_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"reflect"
	"slices"
	"strings"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/webhooks"
)

// validInput is a receiver of reviews, which each case of TestValidate and TestValidateRefuses changes.
var validInput = webhooks.Input{URL: "https://api.anthropic.com/v1/claude_code/routines/trig_1/fire", Events: []webhooks.Kind{webhooks.KindReviewSubmitted}}

// validInputWith is validInput as change leaves it.
func validInputWith(change func(*webhooks.Input)) webhooks.Input {
	in := validInput
	in.Events = slices.Clone(validInput.Events)
	change(&in)
	return in
}

func TestValidate(t *testing.T) {
	t.Parallel()
	with := validInputWith
	tests := []struct {
		name string
		in   webhooks.Input
		kept []string
		want webhooks.Input
	}{
		{name: "a receiver of reviews, as events", in: with(func(in *webhooks.Input) { in.URL = "  " + in.URL + " " }),
			want: with(func(in *webhooks.Input) { in.BodyFormat, in.Headers = webhooks.BodyEvent, []webhooks.Header{} })},
		{name: "events in their order, each once", in: with(func(in *webhooks.Input) {
			in.Events = []webhooks.Kind{webhooks.KindRunEnded, webhooks.KindPush, webhooks.KindRunEnded}
			in.BodyFormat = webhooks.BodyText
		}), want: with(func(in *webhooks.Input) {
			in.Events, in.BodyFormat, in.Headers = []webhooks.Kind{webhooks.KindPush, webhooks.KindRunEnded}, webhooks.BodyText, []webhooks.Header{}
		})},
		{name: "a routine's token and version", in: with(func(in *webhooks.Input) {
			in.Headers = []webhooks.Header{{Name: " Authorization ", Value: "Bearer sk-ant-oat01-x"}, {Name: "anthropic-version", Value: "2023-06-01"}}
		}), want: with(func(in *webhooks.Input) {
			in.BodyFormat = webhooks.BodyEvent
			in.Headers = []webhooks.Header{{Name: "Authorization", Value: "Bearer sk-ant-oat01-x"}, {Name: "anthropic-version", Value: "2023-06-01"}}
		})},
		{name: "a change keeps a header's value", in: with(func(in *webhooks.Input) { in.Headers = []webhooks.Header{{Name: "authorization"}} }),
			kept: []string{"Authorization"},
			want: with(func(in *webhooks.Input) {
				in.BodyFormat, in.Headers = webhooks.BodyEvent, []webhooks.Header{{Name: "authorization"}}
			})},
		{name: "a header copied from another webhook", in: with(func(in *webhooks.Input) {
			in.Headers = []webhooks.Header{{Name: "Authorization", FromWebhookID: copiedFrom}}
		}), want: with(func(in *webhooks.Input) {
			in.BodyFormat, in.Headers = webhooks.BodyEvent, []webhooks.Header{{Name: "Authorization", FromWebhookID: copiedFrom}}
		})},
		{name: "branches and issues in order, each once", in: with(func(in *webhooks.Input) {
			in.Branches, in.Issues = []string{" live-3 ", "feature/x", "live-3"}, []int{9, 7, 9}
		}), want: with(func(in *webhooks.Input) {
			in.BodyFormat, in.Headers = webhooks.BodyEvent, []webhooks.Header{}
			in.Branches, in.Issues = []string{"feature/x", "live-3"}, []int{7, 9}
		})},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got, err := webhooks.Validate(tt.in, tt.kept)
			if err != nil {
				t.Fatalf("Validate() = %v", err)
			}
			if got.URL != tt.want.URL || !slices.Equal(got.Events, tt.want.Events) || got.BodyFormat != tt.want.BodyFormat || !slices.Equal(got.Headers, tt.want.Headers) ||
				!slices.Equal(got.Branches, tt.want.Branches) || !slices.Equal(got.Issues, tt.want.Issues) || got.Branches == nil || got.Issues == nil {
				t.Errorf("Validate() = %+v, want %+v", got, tt.want)
			}
		})
	}
}

func TestValidateRefuses(t *testing.T) {
	t.Parallel()
	with := validInputWith
	tests := []struct {
		name     string
		in       webhooks.Input
		wantCode string
	}{
		{name: "plain HTTP", in: with(func(in *webhooks.Input) { in.URL = "http://hooks.example.com" }), wantCode: "webhook.url_invalid"},
		{name: "no host", in: with(func(in *webhooks.Input) { in.URL = "https:///fire" }), wantCode: "webhook.url_invalid"},
		{name: "credentials in the URL", in: with(func(in *webhooks.Input) { in.URL = "https://me:pw@hooks.example.com" }), wantCode: "webhook.url_invalid"},
		{name: "a fragment", in: with(func(in *webhooks.Input) { in.URL = "https://hooks.example.com/#x" }), wantCode: "webhook.url_invalid"},
		{name: "a URL too long", in: with(func(in *webhooks.Input) { in.URL = "https://hooks.example.com/" + strings.Repeat("x", 2048) }),
			wantCode: "webhook.url_invalid"},
		{name: "no events", in: with(func(in *webhooks.Input) { in.Events = nil }), wantCode: "webhook.events_invalid"},
		{name: "an unknown event", in: with(func(in *webhooks.Input) { in.Events = []webhooks.Kind{"branch.created"} }), wantCode: "webhook.events_invalid"},
		{name: "an unknown body format", in: with(func(in *webhooks.Input) { in.BodyFormat = "xml" }), wantCode: "webhook.body_format_invalid"},
		{name: "five headers", in: with(func(in *webhooks.Input) {
			for _, name := range []string{"A", "B", "C", "D", "E"} {
				in.Headers = append(in.Headers, webhooks.Header{Name: name, Value: "x"})
			}
		}), wantCode: "webhook.headers_invalid"},
		{name: "a header Cobranch sets", in: with(func(in *webhooks.Input) { in.Headers = []webhooks.Header{{Name: "Content-Type", Value: "x"}} }),
			wantCode: "webhook.header_invalid"},
		{name: "one of Cobranch's own", in: with(func(in *webhooks.Input) { in.Headers = []webhooks.Header{{Name: "X-Cobranch-Signature", Value: "x"}} }),
			wantCode: "webhook.header_invalid"},
		{name: "a name that is no token", in: with(func(in *webhooks.Input) { in.Headers = []webhooks.Header{{Name: "My Header", Value: "x"}} }),
			wantCode: "webhook.header_invalid"},
		{name: "a header twice", in: with(func(in *webhooks.Input) {
			in.Headers = []webhooks.Header{{Name: "X-Token", Value: "a"}, {Name: "x-token", Value: "b"}}
		}), wantCode: "webhook.header_invalid"},
		{name: "a new header without a value", in: with(func(in *webhooks.Input) { in.Headers = []webhooks.Header{{Name: "X-Token"}} }),
			wantCode: "webhook.header_invalid"},
		{name: "a value of two lines", in: with(func(in *webhooks.Input) { in.Headers = []webhooks.Header{{Name: "X-Token", Value: "a\r\nHost: evil"}} }),
			wantCode: "webhook.header_invalid"},
		{name: "a value and a webhook to copy it from", in: with(func(in *webhooks.Input) {
			in.Headers = []webhooks.Header{{Name: "Authorization", Value: "Bearer x", FromWebhookID: copiedFrom}}
		}), wantCode: "webhook.header_invalid"},
		{name: "101 branches", in: with(func(in *webhooks.Input) {
			for i := range webhooks.MaxBranches + 1 {
				in.Branches = append(in.Branches, fmt.Sprintf("branch-%d", i))
			}
		}), wantCode: "webhook.branches_invalid"},
		{name: "101 issues", in: with(func(in *webhooks.Input) {
			for i := range webhooks.MaxIssues + 1 {
				in.Issues = append(in.Issues, i+1)
			}
		}), wantCode: "webhook.issues_invalid"},
		{name: "issue 0", in: with(func(in *webhooks.Input) { in.Issues = []int{0} }), wantCode: "webhook.issues_invalid"},
		{name: "a number past an issue's", in: with(func(in *webhooks.Input) { in.Issues = []int{math.MaxInt32 + 1} }), wantCode: "webhook.issues_invalid"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			_, err := webhooks.Validate(tt.in, nil)
			if verr := (*auth.ValidationError)(nil); !errors.As(err, &verr) || verr.Code != tt.wantCode {
				t.Errorf("Validate() = %v, want %s", err, tt.wantCode)
			}
		})
	}
}

// copiedFrom is a webhook that a header copies its value from.
var copiedFrom = uuid.New()

func TestValidateRefusesBranchNames(t *testing.T) {
	t.Parallel()
	for _, name := range []string{"", " ", "a b", "a..b", "a@{1}", "a//b", "/a", "a/", "-a", "a.", "a.lock", "@", "a~1", "a^", "a:b", "a?", "a*", "a[b", "a\\b",
		"a\tb", strings.Repeat("x", webhooks.MaxBranchNameLength+1)} {
		_, err := webhooks.Validate(validInputWith(func(in *webhooks.Input) { in.Branches = []string{"main", name} }), nil)
		if verr := (*auth.ValidationError)(nil); !errors.As(err, &verr) || verr.Code != "webhook.branches_invalid" {
			t.Errorf("Validate(branch %q) = %v, want webhook.branches_invalid", name, err)
		}
	}
}

func TestWithURLs(t *testing.T) {
	t.Parallel()
	const base = "https://api.example.com"
	tests := []struct {
		name  string
		event string
		want  map[string]string
	}{
		{name: "a push", event: `{"kind": "push", "organization": {"slug": "acme"}, "repository": {"slug": "website"}, "push": {"id": "0193c3a0-0000-7000-8000-000000000001"}}`,
			want: map[string]string{"organization": base + "/v1/orgs/acme", "repository": base + "/v1/orgs/acme/repos/website"}},
		{name: "a review on a branch", event: `{"kind": "review.submitted", "organization": {"slug": "acme"}, "repository": {"slug": "website"},
			"review": {"id": "0193c3a0-0000-7000-8000-000000000002", "branches": [{"id": "0193c3a0-0000-7000-8000-000000000003", "name": "feature/login"}]}}`,
			want: map[string]string{"review": base + "/v1/orgs/acme/repos/website/reviews/0193c3a0-0000-7000-8000-000000000002"}},
		{name: "a message in a branch's chat", event: `{"kind": "message.posted", "organization": {"slug": "acme"}, "repository": {"slug": "website"},
			"branch": {"name": "feature/login"}, "thread": {"id": "0193c3a0-0000-7000-8000-000000000004"}, "message": {"id": "0193c3a0-0000-7000-8000-000000000005"}}`,
			want: map[string]string{
				"branch":  base + "/v1/orgs/acme/repos/website/branches/feature%2Flogin",
				"thread":  base + "/v1/orgs/acme/repos/website/branches/feature%2Flogin/chat/threads/0193c3a0-0000-7000-8000-000000000004",
				"message": base + "/v1/orgs/acme/repos/website/branches/feature%2Flogin/chat/threads/0193c3a0-0000-7000-8000-000000000004/messages/0193c3a0-0000-7000-8000-000000000005",
			}},
		{name: "an issue's deletion names no issue", event: `{"kind": "issue.changed", "action": "deleted", "organization": {"slug": "acme"}, "issue": {"number": 7}}`,
			want: map[string]string{"issue": ""}},
		{name: "a run", event: `{"kind": "run.ended", "organization": {"slug": "acme"}, "repository": {"slug": "website"}, "run": {"number": 4}}`,
			want: map[string]string{"run": base + "/v1/orgs/acme/repos/website/runs/4"}},
		{name: "a task", event: `{"kind": "task.stalled", "action": "stalled", "organization": {"slug": "acme"}, "repository": {"slug": "website"},
			"task": {"number": 9}}`, want: map[string]string{"task": base + "/v1/orgs/acme/tasks/9"}},
		{name: "an auto-merge", event: `{"kind": "auto_merge.changed", "action": "off", "organization": {"slug": "acme"}, "repository": {"slug": "website"},
			"branch": {"name": "feature/login"}, "autoMerge": {"holder": {"id": "0193c3a0-0000-7000-8000-000000000006"}, "reason": "pushed"}}`,
			want: map[string]string{
				"branch":    base + "/v1/orgs/acme/repos/website/branches/feature%2Flogin",
				"autoMerge": base + "/v1/orgs/acme/repos/website/branches/feature%2Flogin/auto-merge",
			}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			out, err := webhooks.WithURLs(json.RawMessage(tt.event), base)
			if err != nil {
				t.Fatal(err)
			}
			var event map[string]any
			if err := json.Unmarshal(out, &event); err != nil {
				t.Fatal(err)
			}
			for field, want := range tt.want {
				thing, _ := event[field].(map[string]any)
				if got, _ := thing["url"].(string); got != want {
					t.Errorf("%s's url = %q, want %q", field, got, want)
				}
			}
		})
	}
	if out, err := webhooks.WithURLs(json.RawMessage(`{"kind": "push"}`), ""); err != nil || string(out) != `{"kind": "push"}` {
		t.Errorf("WithURLs() without a URL = %s, %v; want the event as it was", out, err)
	}
}

func TestBody(t *testing.T) {
	t.Parallel()
	event := json.RawMessage(`{"kind":"review.submitted"}`)
	if body, err := webhooks.Body(event, webhooks.BodyEvent); err != nil || string(body) != string(event) {
		t.Errorf("Body(event) = %s, %v", body, err)
	}
	body, err := webhooks.Body(event, webhooks.BodyText)
	var text struct{ Text string }
	if err != nil || json.Unmarshal(body, &text) != nil || text.Text != string(event) {
		t.Errorf("Body(text) = %s, %v; want the event as text", body, err)
	}
}

// TestWithURLsOfDelivery checks that a delivery's end keeps what the transaction that recorded it wrote, the branches
// whose merges it carries and that it ran dry, and gains the delivery's URL and each of those branches'.
func TestWithURLsOfDelivery(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name, delivery string
		want           webhooks.EventDelivery
	}{
		{name: "main's delivery of two merges", delivery: `{"number": 7, "kind": "deliver", "state": "succeeded", "sha": "abc", "environment": {"branch": "main"},
			"branches": [{"name": "feature/login", "head": "def"}, {"name": "topic", "head": "abc"}]}`,
			want: webhooks.EventDelivery{Number: 7, Kind: "deliver", State: "succeeded", SHA: "abc", Environment: webhooks.Environment{Branch: "main"},
				URL: "https://api.example.com/v1/orgs/acme/repos/website/deliveries/7",
				Branches: []webhooks.Branch{
					{Name: "feature/login", Head: "def", URL: "https://api.example.com/v1/orgs/acme/repos/website/branches/feature%2Flogin"},
					{Name: "topic", Head: "abc", URL: "https://api.example.com/v1/orgs/acme/repos/website/branches/topic"},
				}}},
		{name: "a dry delivery that carries none", delivery: `{"number": 8, "kind": "deliver", "state": "succeeded", "dryRun": true, "environment": {"branch": "main"}}`,
			want: webhooks.EventDelivery{Number: 8, Kind: "deliver", State: "succeeded", DryRun: true, Environment: webhooks.Environment{Branch: "main"},
				URL: "https://api.example.com/v1/orgs/acme/repos/website/deliveries/8"}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			event := `{"kind": "delivery.ended", "organization": {"slug": "acme"}, "repository": {"slug": "website"}, "delivery": ` + tt.delivery + `}`
			out, err := webhooks.WithURLs(json.RawMessage(event), "https://api.example.com")
			if err != nil {
				t.Fatal(err)
			}
			var got webhooks.Event
			if err := json.Unmarshal(out, &got); err != nil {
				t.Fatal(err)
			}
			if got.Delivery == nil || !reflect.DeepEqual(*got.Delivery, tt.want) {
				t.Errorf("WithURLs() = %s, want delivery %+v", out, tt.want)
			}
		})
	}
}
