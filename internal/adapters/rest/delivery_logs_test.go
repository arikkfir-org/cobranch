package rest

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
)

// withRoots has production's delivery #1, which withEnvironments adds, be a dry one of two roots that ended: Terraform
// root network, which failed, with its pod's logs kept as its terminal drew them, and Kubernetes root app after it,
// skipped.
func withRoots(viewer func(*orgFixture) *auth.Authentication) func(*orgFixture) *auth.Authentication {
	return withEnvironments(func(f *orgFixture) *auth.Authentication {
		first := &f.codeStore.DeliveryList[f.website.ID][0]
		first.DryRun = true
		f.codeStore.EnvironmentList[f.website.ID][0].DryRun = true
		started := first.QueuedAt
		network := code.DeliveryRoot{ID: uuid.New(), OrgID: f.acme.ID, Name: "network", Kind: code.RootTerraform, State: code.RootFailed,
			Reason: "Terraform failed: terraform plan exited 1: denied", StartedAt: &started, EndedAt: &started}
		f.codeStore.RootList[first.ID] = []code.DeliveryRoot{network,
			{ID: uuid.New(), OrgID: f.acme.ID, Name: "app", Kind: code.RootKubernetes, DependsOn: []string{"network"}, State: code.RootSkipped,
				Reason: "it depends on root network, which didn't succeed"},
			{ID: uuid.New(), OrgID: f.acme.ID, Name: "web", Kind: code.RootHelm, State: code.RootSucceeded, StartedAt: &started, EndedAt: &started,
				Release: &code.DeliveryRelease{Name: "web", Namespace: "shop", Revision: 2, Status: "deployed", Chart: "web", ChartVersion: "0.1.0",
					Changes: []string{"Deployment shop/web"}}},
			{ID: uuid.New(), OrgID: f.acme.ID, Name: "old", Kind: code.RootHelm, State: code.RootWaiting, Reason: jobs.CouldNotCreatePod,
				StartProblem: &jobs.StartProblem{Reason: jobs.CouldNotCreatePod, Since: started, AttemptCount: 2, RetryAt: started.Add(45 * time.Second)},
				Release:      &code.DeliveryRelease{Name: "old", Namespace: "shop", Uninstalled: true}}}
		f.code.WithRunLogs(logArchive{network.ID: {"terraform": []byte("Planning\n\x1b[31mError: \x1b[0mdenied \xff\n"), "cobranch-checkout": []byte("checked out\n")}}, nil, 0)
		if viewer == nil {
			return nil
		}
		return viewer(f)
	})
}

func TestDeliveryRootsAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a Reader reads a delivery's roots, in the order planned", viewer: withRoots(maxReading), method: http.MethodGet,
			path: fixed(deliveriesPath + "/1/roots"), wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[DeliveryRoots](t, body).Roots
				if len(got) != 4 || got[0].Release != nil || got[1].Release != nil || got[0].Name != "network" || got[0].Kind != "terraform" || got[0].State != "failed" ||
					got[0].Reason != "Terraform failed: terraform plan exited 1: denied" || got[0].DependsOn == nil || len(got[0].DependsOn) != 0 ||
					got[0].StartedAt == nil || got[0].EndedAt == nil || got[1].Name != "app" || got[1].Kind != "kubernetes" || got[1].State != "skipped" ||
					len(got[1].DependsOn) != 1 || got[1].DependsOn[0] != "network" || got[1].StartedAt != nil {
					t.Fatalf("roots = %s", body)
				}
				if w := got[2].Release; w == nil || w.Name != "web" || w.Namespace != "shop" || w.Uninstalled || w.Revision == nil || *w.Revision != 2 ||
					w.Status == nil || *w.Status != "deployed" || w.Chart == nil || *w.Chart != "web" || w.ChartVersion == nil || *w.ChartVersion != "0.1.0" ||
					w.Notes != nil || w.Changes == nil || len(*w.Changes) != 1 {
					t.Errorf("web's release = %+v", w)
				}
				if o := got[3].Release; o == nil || !o.Uninstalled || o.Revision != nil || o.Status != nil || o.Chart != nil || o.Changes != nil {
					t.Errorf("old's release = %+v, want uninstalled and nothing reported", o)
				}
				if p := got[3].StartProblem; p == nil || p.Reason != jobs.CouldNotCreatePod || p.AttemptCount != 2 || p.Stalled || p.RetryAt.Sub(p.Since) != 45*time.Second ||
					got[2].StartProblem != nil {
					t.Errorf("old's failed start = %+v and web's %+v, want only old's, not yet stalled", p, got[2].StartProblem)
				}
			}},
		{name: "none of a delivery that planned none", viewer: withRoots(maxReading), method: http.MethodGet, path: fixed(deliveriesPath + "/2/roots"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[DeliveryRoots](t, body); got.Roots == nil || len(got.Roots) != 0 {
					t.Errorf("roots = %s, want an empty list", body)
				}
			}},
		{name: "the roots of a delivery that isn't there", viewer: withRoots(maxReading), method: http.MethodGet, path: fixed(deliveriesPath + "/9/roots"),
			wantStatus: 404, wantCode: "delivery.not_found"},
		{name: "someone who can't read it", viewer: withRoots(nia), method: http.MethodGet, path: fixed(deliveriesPath + "/1/roots"), wantStatus: 404},
	})
}

func TestDeliveryLogsAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a Reader reads its roots' logs, the checkout's first, as written", viewer: withRoots(maxReading), method: http.MethodGet,
			path: fixed(deliveriesPath + "/1/logs"), wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[DeliveryLogs](t, body).Logs
				if len(got) != 2 || got[0] != (DeliveryLog{Root: "network", Container: "cobranch-checkout", Text: "checked out\n"}) ||
					got[1] != (DeliveryLog{Root: "network", Container: "terraform", Text: "Planning\n\x1b[31mError: \x1b[0mdenied �\n"}) {
					t.Errorf("logs = %s", body)
				}
			}},
		{name: "none of a delivery whose roots haven't started", viewer: withRoots(maxReading), method: http.MethodGet, path: fixed(deliveriesPath + "/2/logs"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if got := decode[DeliveryLogs](t, body); got.Logs == nil || len(got.Logs) != 0 {
					t.Errorf("logs = %s, want an empty list", body)
				}
			}},
		{name: "the logs of a delivery that isn't there", viewer: withRoots(maxReading), method: http.MethodGet, path: fixed(deliveriesPath + "/9/logs"),
			wantStatus: 404, wantCode: "delivery.not_found"},
		{name: "someone who can't read it", viewer: withRoots(nia), method: http.MethodGet, path: fixed(deliveriesPath + "/1/logs"), wantStatus: 404},
		{name: "a root's container's, as UTF-8", viewer: withRoots(maxReading), method: http.MethodGet, path: fixed(deliveriesPath + "/1/logs/network/terraform"),
			wantStatus: 200, wantHeader: http.Header{"Content-Type": {"text/plain; charset=utf-8"}, "X-Content-Type-Options": {"nosniff"}},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if string(body) != "Planning\n\x1b[31mError: \x1b[0mdenied �\n" {
					t.Errorf("log = %q", body)
				}
			}},
		{name: "a root's container's last line", viewer: withRoots(maxReading), method: http.MethodGet,
			path: fixed(deliveriesPath + "/1/logs/network/terraform?lineCount=1"), wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if string(body) != "\x1b[31mError: \x1b[0mdenied �\n" {
					t.Errorf("log = %q, want its last line", body)
				}
			}},
		{name: "a root's container's lines from the first", viewer: withRoots(maxReading), method: http.MethodGet,
			path: fixed(deliveriesPath + "/1/logs/network/terraform?fromLine=1&lineCount=1"), wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				if string(body) != "Planning\n" {
					t.Errorf("log = %q, want its first line", body)
				}
			}},
		{name: "every log's last line", viewer: withRoots(maxReading), method: http.MethodGet, path: fixed(deliveriesPath + "/1/logs?lineCount=1"),
			wantStatus: 200, check: func(t *testing.T, _ *orgFixture, body []byte) {
				got := decode[DeliveryLogs](t, body).Logs
				if len(got) != 2 || got[0].Text != "checked out\n" || got[1].Text != "\x1b[31mError: \x1b[0mdenied �\n" {
					t.Errorf("logs = %s, want each one's last line", body)
				}
			}},
		{name: "no lines", viewer: withRoots(maxReading), method: http.MethodGet, path: fixed(deliveriesPath + "/1/logs?lineCount=0"), wantStatus: 400,
			wantCode: "lines.invalid"},
		{name: "a container that hasn't logged", viewer: withRoots(maxReading), method: http.MethodGet, path: fixed(deliveriesPath + "/1/logs/network/render"),
			wantStatus: 404, wantCode: "log.not_found"},
		{name: "a root that didn't run", viewer: withRoots(maxReading), method: http.MethodGet, path: fixed(deliveriesPath + "/1/logs/app/render"),
			wantStatus: 404, wantCode: "log.not_found"},
		{name: "anonymous, who visits a private repository", viewer: withRoots(nil), method: http.MethodGet, path: fixed(deliveriesPath + "/1/logs/network/terraform"),
			wantStatus: 404, wantCode: "repository.not_found"},
	})
}

func TestDryRunAPI(t *testing.T) {
	t.Parallel()
	runOrgCases(t, []orgCase{
		{name: "a dry delivery says so", viewer: withRoots(maxReading), method: http.MethodGet, path: fixed(deliveriesPath + "/1"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if d := decode[Delivery](t, body); !d.DryRun {
					t.Errorf("delivery = %s, want it dry", body)
				}
			}},
		{name: "one that applies doesn't", viewer: withRoots(maxReading), method: http.MethodGet, path: fixed(deliveriesPath + "/3"), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if d := decode[Delivery](t, body); d.DryRun {
					t.Errorf("delivery = %s, want it to apply", body)
				}
			}},
		{name: "an environment in dry mode says so", viewer: withRoots(maxReading), method: http.MethodGet, path: fixed(productionPath), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if e := decode[Environment](t, body); !e.DryRun {
					t.Errorf("environment = %s, want it in dry mode", body)
				}
			}},
		{name: "one that applies doesn't", viewer: withRoots(maxReading), method: http.MethodGet, path: fixed(previewPath), wantStatus: 200,
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				if e := decode[Environment](t, body); e.DryRun {
					t.Errorf("environment = %s, want it to apply", body)
				}
			}},
	})
}

func TestDeliveryLogStreamAPI(t *testing.T) {
	t.Parallel()
	stream := deliveriesPath + "/1/log-stream"
	runOrgCases(t, []orgCase{
		{name: "an ended delivery's state, then its end", viewer: withRoots(maxReading), method: http.MethodGet, path: fixed(stream), wantStatus: 200,
			wantHeader: http.Header{"Content-Type": {"text/event-stream"}, "Cache-Control": {"no-store"}, "X-Accel-Buffering": {"no"}},
			check: func(t *testing.T, _ *orgFixture, body []byte) {
				events := strings.Split(strings.TrimSuffix(string(body), "\n\n"), "\n\n")
				if len(events) != 2 || !strings.HasPrefix(events[0], "event: state\ndata: {") || !strings.HasPrefix(events[1], "event: end\ndata: {") ||
					!strings.Contains(events[1], `"number":1,`) || !strings.Contains(events[1], `"state":"succeeded"`) {
					t.Errorf("stream = %q, want the delivery's state, then its end", body)
				}
			}},
		{name: "after the lines a client has", viewer: withRoots(maxReading), method: http.MethodGet, path: fixed(stream),
			header: http.Header{"Last-Event-Id": {"network/cobranch-checkout:1,network/terraform:2"}}, wantStatus: 200},
		{name: "after an ID the stream never sends", viewer: withRoots(maxReading), method: http.MethodGet, path: fixed(stream),
			header: http.Header{"Last-Event-Id": {"network/terraform"}}, wantStatus: 400, wantCode: "cursor.invalid"},
		{name: "past the caller's limit of streams", viewer: withRoots(maxReading), method: http.MethodGet, path: fixed(stream),
			before: func(f *orgFixture) { f.streamLimits = server.NewStreamLimits(0) }, wantStatus: 429, wantCode: "log_stream.limit"},
		{name: "a delivery that isn't there", viewer: withRoots(maxReading), method: http.MethodGet, path: fixed(deliveriesPath + "/9/log-stream"),
			wantStatus: 404, wantCode: "delivery.not_found"},
		{name: "someone who can't read it", viewer: withRoots(nia), method: http.MethodGet, path: fixed(stream), wantStatus: 404},
		{name: "anonymous, who visits a private repository", viewer: withRoots(nil), method: http.MethodGet, path: fixed(stream), wantStatus: 404,
			wantCode: "repository.not_found"},
	})
}

func TestDeliveryLogEvent(t *testing.T) {
	t.Parallel()
	tests := []struct {
		name      string
		event     code.DeliveryLogEvent
		wantFrame string
		wantErr   bool
	}{
		{name: "a root's log's new lines, with the counts sent as its ID", event: code.DeliveryLogEvent{Kind: code.LogEventLines,
			Lines: code.LogLines{Root: "network", Container: "terraform", FromLine: 4, Lines: []jobs.LogLine{{Text: "Plan: 1 to add"}, {Text: "ok \xff"}}},
			Sent:  code.LineCounts{"network/terraform": 5, "network/cobranch-checkout": 2}},
			wantFrame: "event: lines\nid: network/cobranch-checkout:2,network/terraform:5\n" +
				`data: {"container":"terraform","fromLine":4,"lines":["Plan: 1 to add","ok �"],"root":"network"}` + "\n\n"},
		{name: "the delivery's roots", event: code.DeliveryLogEvent{Kind: code.LogEventRoots,
			Roots: []code.DeliveryRoot{{Name: "network", Kind: code.RootTerraform, State: code.RootRunning}, {Name: "app", Kind: code.RootKubernetes,
				State: code.RootSucceeded, Objects: []code.DeliveryObject{{Version: "v1", Kind: "ConfigMap", Namespace: "shop", Name: "settings", Action: code.ActionConfigured}}}}},
			wantFrame: "event: roots\n" + `data: {"roots":[{"dependsOn":[],"kind":"terraform","name":"network","objects":[],"reason":"","state":"running"},` +
				`{"dependsOn":[],"kind":"kubernetes","name":"app","objects":[{"action":"configured","group":"","kind":"ConfigMap","name":"settings",` +
				`"namespace":"shop","version":"v1"}],"reason":"","state":"succeeded"}]}` + "\n\n"},
		{name: "an event a delivery's stream doesn't have", event: code.DeliveryLogEvent{Kind: code.LogEventSteps}, wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			frame, err := frameOf(tt.event, deliveryLogEvent)
			if (err != nil) != tt.wantErr || string(frame) != tt.wantFrame {
				t.Errorf("frame = %q, %v, want %q, error %t", frame, err, tt.wantFrame, tt.wantErr)
			}
		})
	}
}
