package graphql

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
)

// withRoots has production's delivery #1, which withEnvironments adds, be a dry one of two roots that ended: Terraform
// root network, which failed, with its pod's logs kept as its terminal drew them, and Kubernetes root app after it,
// skipped. The preview's delivery #3 has Helm roots: web, which installed its release, and old, which uninstalls its.
func withRoots(next func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return withEnvironments(func(f *orgFixture) *auth.Authentication {
		first := &f.codeStore.DeliveryList[f.website.ID][0]
		first.DryRun = true
		f.codeStore.EnvironmentList[f.website.ID][0].DryRun = true
		started := first.QueuedAt
		network := code.DeliveryRoot{ID: uuid.New(), OrgID: f.acme.ID, Name: "network", Kind: code.RootTerraform, State: code.RootFailed,
			Reason: "Terraform failed: terraform plan exited 1: denied", StartedAt: &started, EndedAt: &started}
		f.codeStore.RootList[first.ID] = []code.DeliveryRoot{network,
			{ID: uuid.New(), OrgID: f.acme.ID, Name: "app", Kind: code.RootKubernetes, DependsOn: []string{"network"}, State: code.RootSkipped,
				Reason: "it depends on root network, which didn't succeed"}}
		f.codeStore.RootList[f.codeStore.DeliveryList[f.website.ID][2].ID] = []code.DeliveryRoot{
			{ID: uuid.New(), OrgID: f.acme.ID, Name: "web", Kind: code.RootHelm, State: code.RootSucceeded, Release: &code.DeliveryRelease{Name: "web",
				Namespace: "shop-feature-login", Revision: 2, Status: "deployed", Chart: "web", ChartVersion: "0.1.0", Notes: "Visit the preview."}},
			{ID: uuid.New(), OrgID: f.acme.ID, Name: "old", Kind: code.RootHelm, State: code.RootWaiting, Reason: jobs.CouldNotCreatePod,
				StartProblem: &jobs.StartProblem{Reason: jobs.CouldNotCreatePod, Since: started, AttemptCount: 2, RetryAt: started.Add(45 * time.Second)},
				Release:      &code.DeliveryRelease{Name: "old", Namespace: "shop-feature-login", Uninstalled: true, Changes: []string{"ConfigMap old"}}}}
		f.code.WithRunLogs(logArchive{network.ID: {"terraform": []byte("Planning\n\x1b[31mError: \x1b[0mdenied \xff"), "cobranch-checkout": []byte("checked out")}}, nil, 0)
		return next(f)
	})
}

func TestDeliveryRootsAndLogs(t *testing.T) {
	repo := func(fields string) func(*orgFixture) string {
		return fixed(`{ organization(slug: "acme") { repository(slug: "website") { ` + fields + ` } } }`)
	}
	reader := withRoots(maxHolding(auth.RoleReader))
	runOrgCases(t, []orgCase{
		{name: "a Reader reads a delivery's roots, in the order planned", viewer: reader,
			document: repo(`deliveryRoots(number: 1) { name kind dependsOn state reason startedAt endedAt }`),
			want: []string{`"deliveryRoots":[{"name":"network","kind":"TERRAFORM","dependsOn":[],"state":"FAILED","reason":"Terraform failed: terraform plan exited 1: denied",` +
				`"startedAt":"2026-11-02T07:00:00Z","endedAt":"2026-11-02T07:00:00Z"},{"name":"app","kind":"KUBERNETES","dependsOn":["network"],"state":"SKIPPED",` +
				`"reason":"it depends on root network, which didn't succeed","startedAt":null,"endedAt":null}]`}},
		{name: "a Helm root's release", viewer: reader,
			document: repo(`deliveryRoots(number: 3) { name release { name namespace uninstalled revision status chart chartVersion notes changes } }`),
			want: []string{`"deliveryRoots":[{"name":"web","release":{"name":"web","namespace":"shop-feature-login","uninstalled":false,"revision":2,` +
				`"status":"deployed","chart":"web","chartVersion":"0.1.0","notes":"Visit the preview.","changes":[]}},{"name":"old","release":{"name":"old",` +
				`"namespace":"shop-feature-login","uninstalled":true,"revision":null,"status":null,"chart":null,"chartVersion":null,"notes":null,` +
				`"changes":["ConfigMap old"]}}]`}},
		{name: "a root that can't start, and one that did", viewer: reader, document: repo(`deliveryRoots(number: 3) { name startProblem { reason attemptCount since retryAt stalled } }`),
			want: []string{`"deliveryRoots":[{"name":"web","startProblem":null},{"name":"old","startProblem":{"reason":"Cobranch couldn't create its pod",` +
				`"attemptCount":2,"since":"2026-11-02T07:00:00Z","retryAt":"2026-11-02T07:00:45Z","stalled":false}}]`}},
		{name: "no release of another root", viewer: reader, document: repo(`deliveryRoots(number: 1) { release { name } }`),
			want: []string{`"deliveryRoots":[{"release":null},{"release":null}]`}},
		{name: "none of a delivery that planned none", viewer: reader, document: repo(`deliveryRoots(number: 2) { name }`), want: []string{`"deliveryRoots":[]`}},
		{name: "null for a delivery that isn't there", viewer: reader, document: repo(`deliveryRoots(number: 9) { name } deliveryLogs(number: 9) { root }`),
			want: []string{`"deliveryRoots":null`, `"deliveryLogs":null`}},
		{name: "a Reader reads its roots' logs, the checkout's first, as written", viewer: reader,
			document: repo(`deliveryLogs(number: 1) { root container text live }`),
			want: []string{`"deliveryLogs":[{"root":"network","container":"cobranch-checkout","text":"checked out","live":false},` +
				`{"root":"network","container":"terraform","text":"Planning\n\u001B[31mError: \u001B[0mdenied �","live":false}]`}},
		{name: "each log's last line", viewer: reader, document: repo(`deliveryLogs(number: 1, lineCount: 1) { container text }`),
			want: []string{`"deliveryLogs":[{"container":"cobranch-checkout","text":"checked out"},{"container":"terraform","text":"\u001B[31mError: \u001B[0mdenied �"}]`}},
		{name: "each log's lines from the first", viewer: reader, document: repo(`deliveryLogs(number: 1, fromLine: 1, lineCount: 1) { container text }`),
			want: []string{`"deliveryLogs":[{"container":"cobranch-checkout","text":"checked out"},{"container":"terraform","text":"Planning\n"}]`}},
		{name: "a line before the first", viewer: reader, document: repo(`deliveryLogs(number: 1, fromLine: 0) { root }`), wantCode: "BAD_USER_INPUT",
			wantReason: "lines.invalid"},
		{name: "no logs of a delivery whose roots haven't started", viewer: reader, document: repo(`deliveryLogs(number: 2) { root }`), want: []string{`"deliveryLogs":[]`}},
		{name: "a dry delivery and its environment say so", viewer: reader,
			document: repo(`dry: delivery(number: 1) { dryRun } applies: delivery(number: 3) { dryRun } environments { dryRun latestDelivery { number } }`),
			want: []string{`"dry":{"dryRun":true}`, `"applies":{"dryRun":false}`,
				`"environments":[{"dryRun":false,"latestDelivery":{"number":3}},{"dryRun":true,"latestDelivery":{"number":2}}]`}},
	})
}

func TestDeliveryLogSubscription(t *testing.T) {
	reader := withRoots(maxHolding(auth.RoleReader))
	tests := []struct {
		name   string
		number int
		after  string
		// noStreams holds every caller to no streams at all.
		noStreams bool
		// want are the messages the server sends, each its type and a part of its payload.
		want []string
	}{
		{name: "an ended delivery's state, then its end", number: 1,
			want: []string{`next {"data":{"deliveryLog":{"kind":"STATE","cursor":null,"delivery":{"number":1,"state":"SUCCEEDED"},"roots":null`,
				`next {"data":{"deliveryLog":{"kind":"END","cursor":null,"delivery":{"number":1,"state":"SUCCEEDED"}`, "complete"}},
		{name: "a queued delivery's state, then its roots", number: 2,
			want: []string{`next {"data":{"deliveryLog":{"kind":"STATE","cursor":null,"delivery":{"number":2,"state":"QUEUED"}`,
				`next {"data":{"deliveryLog":{"kind":"ROOTS","cursor":null,"delivery":null,"roots":[]`}},
		{name: "after the lines a client has", number: 1, after: "network/cobranch-checkout:1,network/terraform:2",
			want: []string{`next {"data":{"deliveryLog":{"kind":"STATE"`, `next {"data":{"deliveryLog":{"kind":"END"`, "complete"}},
		{name: "after a cursor the stream never sends", number: 1, after: "network/terraform", want: []string{`"reason":"cursor.invalid"`}},
		{name: "past the caller's limit of streams", number: 1, noStreams: true, want: []string{`"code":"RATE_LIMITED","reason":"log_stream.limit"`}},
		{name: "a delivery that isn't there", number: 9, want: []string{`"code":"NOT_FOUND"`}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newOrgFixture()
			c := openSubscription(t, f, reader(f), tt.noStreams)
			c.subscribe(`subscription { deliveryLog(repositoryID: "` + f.website.ID.String() + `", number: ` + strconv.Itoa(tt.number) +
				afterCursor(tt.after) + `) { kind cursor delivery { number state } roots { name state } lines { root container fromLine lines } } }`)
			c.expect(tt.want)
		})
	}
}

func TestDeliveryLogEvent(t *testing.T) {
	started := time.Date(2026, 12, 17, 7, 0, 0, 0, time.UTC)
	tests := []struct {
		name  string
		event code.DeliveryLogEvent
		// want is the event as the API shows it, in JSON; empty when it can't show it.
		want string
	}{
		{name: "new lines name their root and container, with the cursor",
			event: code.DeliveryLogEvent{Kind: code.LogEventLines, Sent: code.LineCounts{"network/terraform": 5, "network/cobranch-checkout": 2},
				Lines: code.LogLines{Root: "network", Container: "terraform", FromLine: 4, Lines: []jobs.LogLine{{Text: "Plan: 1 to add"}, {Text: "ok \xff"}}}},
			want: `{"kind":"LINES","lines":{"root":"network","container":"terraform","fromLine":4,"lines":["Plan: 1 to add","ok �"]},` +
				`"cursor":"network/cobranch-checkout:2,network/terraform:5"}`},
		{name: "the roots, as deliveryRoots answers them",
			event: code.DeliveryLogEvent{Kind: code.LogEventRoots, Roots: []code.DeliveryRoot{{Name: "network", Kind: code.RootTerraform, State: code.RootRunning, StartedAt: &started},
				{Name: "app", Kind: code.RootKubernetes, State: code.RootSucceeded, Objects: []code.DeliveryObject{{Version: "v1", Kind: "ConfigMap", Namespace: "shop", Name: "settings", Action: code.ActionConfigured}}}}},
			want: `{"kind":"ROOTS","roots":[{"name":"network","kind":"TERRAFORM","dependsOn":[],"state":"RUNNING","reason":"","startedAt":"2026-12-17T07:00:00Z","objects":[]},` +
				`{"name":"app","kind":"KUBERNETES","dependsOn":[],"state":"SUCCEEDED","reason":"","objects":[{"group":"","version":"v1","kind":"ConfigMap",` +
				`"namespace":"shop","name":"settings","action":"CONFIGURED"}]}]}`},
		{name: "no event a delivery's stream doesn't send", event: code.DeliveryLogEvent{Kind: code.LogEventSteps}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			shown, err := deliveryLogEvent(tt.event)
			if tt.want == "" {
				if err == nil {
					t.Fatalf("deliveryLogEvent() = %+v, want an error", shown)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := json.Marshal(shown)
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != tt.want {
				t.Errorf("deliveryLogEvent() = %s, want %s", got, tt.want)
			}
		})
	}
}
