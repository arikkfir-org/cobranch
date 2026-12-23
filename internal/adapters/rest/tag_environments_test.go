package rest

import (
	"encoding/json"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
)

// releaseID is website's environment of tags, release.
var (
	releaseID   = uuid.MustParse("0195d3c4-0000-7000-8000-000000000003")
	releasePath = environmentsPath + "/" + releaseID.String()
)

// withRelease adds, beside withEnvironments' environments of branches, release, which delivers tags: its delivery #4
// of tag v1.0.0 succeeded, and its teardown #5 is queued.
func withRelease(viewer func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return withEnvironments(func(f *orgFixture) *auth.Authentication {
		at := f.codeStore.Now
		f.codeStore.AddEnvironment(f.website.ID, code.Environment{ID: releaseID, Target: code.Principal{ID: uuid.New(), DisplayName: "release"},
			Tag: "v1.0.0", Namespace: "shop-release", Revision: shaOf("b"), SyncedAt: &at, Sync: code.Synced, State: code.InSync, Health: code.Healthy, CreatedAt: at})
		f.codeStore.AddDelivery(f.website.ID, code.Delivery{EnvironmentID: releaseID, Tag: "v1.0.0", Kind: code.DeliverCommit, SHA: shaOf("b"),
			Trigger: code.TriggeredByPush, State: code.DeliverySucceeded, QueuedAt: at, EndedAt: &at})
		f.codeStore.AddDelivery(f.website.ID, code.Delivery{EnvironmentID: releaseID, Tag: "v1.0.0", Kind: code.Teardown,
			Trigger: code.TriggeredBySchedule, State: code.DeliveryQueued, QueuedAt: at.Add(time.Hour)})
		return viewer(f)
	})
}

func TestTagEnvironmentAnswersHoldToTheContract(t *testing.T) {
	runOrgCases(t, []orgCase{
		{name: "the environments, of branches and of tags", viewer: withRelease(maxReading), method: http.MethodGet, path: fixed(environmentsPath),
			wantStatus: 200, check: answersRefs("ListEnvironments", 200,
				"branch feature/login", "branch feature/login", "branch main", "branch main", "tag v1.0.0", "tag v1.0.0")},
		{name: "the environment of tags", viewer: withRelease(maxReading), method: http.MethodGet, path: fixed(releasePath),
			wantStatus: 200, check: answersRefs("GetEnvironment", 200, "tag v1.0.0", "tag v1.0.0")},
		{name: "its deliveries, a teardown among them", viewer: withRelease(maxReading), method: http.MethodGet, path: fixed(releasePath + "/deliveries"),
			wantStatus: 200, check: answersRefs("ListDeliveries", 200, "tag v1.0.0", "tag v1.0.0")},
		{name: "a delivery of the tag", viewer: withRelease(maxReading), method: http.MethodGet, path: fixed(deliveriesPath + "/4"),
			wantStatus: 200, check: answersRefs("GetDelivery", 200, "tag v1.0.0")},
		{name: "a delivery of a branch", viewer: withRelease(maxReading), method: http.MethodGet, path: fixed(deliveriesPath + "/1"),
			wantStatus: 200, check: answersRefs("GetDelivery", 200, "branch main")},
		{name: "the environment of tags paused", viewer: withRelease(maxDeveloping), method: http.MethodPost, path: fixed(releasePath + "/pause"),
			wantStatus: 200, check: answersRefs("PauseEnvironment", 200, "tag v1.0.0", "tag v1.0.0")},
	})
}

// answersRefs checks that an answer of operation with status holds to the schema the contract gives it, and names
// what each environment and delivery in it delivers, in the order the answer holds them: exactly one of a branch and
// a tag, as want says them.
func answersRefs(operation string, status int, want ...string) func(*testing.T, *orgFixture, []byte) {
	return func(t *testing.T, _ *orgFixture, body []byte) {
		t.Helper()
		var answer any
		if err := json.Unmarshal(body, &answer); err != nil {
			t.Fatalf("body %s is not JSON: %v", body, err)
		}
		if err := answerSchema(t, operation, status).VisitJSON(answer); err != nil {
			t.Errorf("%s's answer %s breaks the contract: %v", operation, body, err)
		}
		if got := refsIn(answer); !slices.Equal(got, want) {
			t.Errorf("%s's answer names %q, want %q", operation, got, want)
		}
	}
}

// contract is the REST API's contract, read once.
var contract = sync.OnceValues(GetSpec)

// answerSchema is the schema of the JSON that operation answers with status, as the contract the adapter embeds gives
// it, which names each operation as the code generated from it does, such as ListEnvironments.
func answerSchema(t *testing.T, operation string, status int) *openapi3.Schema {
	t.Helper()
	spec, err := contract()
	if err != nil {
		t.Fatalf("GetSpec() = %v", err)
	}
	for _, item := range spec.Paths.Map() {
		for _, op := range item.Operations() {
			if op.OperationID != operation {
				continue
			}
			response := op.Responses.Status(status)
			if response == nil || response.Value.Content.Get("application/json") == nil {
				t.Fatalf("%s answers no JSON with %d", operation, status)
			}
			return response.Value.Content.Get("application/json").Schema.Value
		}
	}
	t.Fatalf("the contract has no operation %s", operation)
	return nil
}

// refsIn says what each environment and delivery in answer delivers, in order: "branch <name>", "tag <name>", or
// "branch and tag" and "neither" for one that names both or none. An environment is an object with renders, a delivery
// one with an environmentID.
func refsIn(answer any) []string {
	var refs []string
	switch value := answer.(type) {
	case map[string]any:
		_, environment := value["renders"]
		_, delivery := value["environmentID"]
		if environment || delivery {
			branch, hasBranch := value["branch"]
			tag, hasTag := value["tag"]
			switch {
			case hasBranch && hasTag:
				refs = append(refs, "branch and tag")
			case hasBranch:
				refs = append(refs, "branch "+fmt.Sprint(branch))
			case hasTag:
				refs = append(refs, "tag "+fmt.Sprint(tag))
			default:
				refs = append(refs, "neither")
			}
		}
		for _, key := range []string{"environments", "deliveries", "latestDelivery"} {
			refs = append(refs, refsIn(value[key])...)
		}
	case []any:
		for _, each := range value {
			refs = append(refs, refsIn(each)...)
		}
	}
	return refs
}
