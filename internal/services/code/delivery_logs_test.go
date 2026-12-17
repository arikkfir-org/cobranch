package code_test

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/repos"
)

// rootPods is code.LiveRootLogs over a map of running roots' logs, by root ID. It follows and watches nothing.
type rootPods struct {
	logs map[uuid.UUID]map[string][]byte
	fail error
	org  uuid.UUID
}

func (p rootPods) RenderMasked(context.Context, uuid.UUID, uuid.UUID) ([]string, error) {
	return nil, nil
}

func (p rootPods) FollowRenderLog(context.Context, uuid.UUID, uuid.UUID, string, []string, int, int64) (<-chan jobs.LogLine, error) {
	return nil, errors.New("rootPods follows no log")
}

func (p rootPods) WatchRenderPod(context.Context, uuid.UUID, uuid.UUID) (<-chan []jobs.Step, error) {
	return nil, errors.New("rootPods watches no pod")
}

func (p rootPods) RenderLogs(_ context.Context, orgID, id uuid.UUID, _ int64) (map[string][]byte, error) {
	if orgID != p.org {
		return nil, fmt.Errorf("read organization %s's pods, want %s's", orgID, p.org)
	}
	return p.logs[id], p.fail
}

// rootLogLines are logs as "root/container: text", with " (live)" after a live one's.
func rootLogLines(logs []code.DeliveryLog) []string {
	var out []string
	for _, l := range logs {
		line := l.Root + "/" + l.Container + ": " + string(l.Text)
		if l.Live {
			line += " (live)"
		}
		out = append(out, line)
	}
	return out
}

// deliveryLogsCase is a delivery's roots, the logs kept and running of each, who reads them, and what they read.
type deliveryLogsCase struct {
	name string
	// viewer is who reads, by name: max, who reads the repository, or anyone, who visits it.
	viewer string
	roots  []code.DeliveryRoot
	// kept and running are the logs the archive and the pods hold of each root, by its place among roots.
	kept, running map[int]map[string][]byte
	noPods        bool
	failArchive   error
	failPods      error
	want          []string
	wantRoots     []string
	wantErr       error
}

// run reads the case's roots and logs as its viewer, in organization org, and holds them to what it wants.
func (tt deliveryLogsCase) run(t *testing.T, org uuid.UUID) {
	f := publicFixture()
	e := f.store.AddEnvironment(f.repo, code.Environment{Branch: "main"})
	d := f.store.AddDelivery(f.repo, code.Delivery{EnvironmentID: e.ID, Kind: code.DeliverCommit, State: code.DeliveryRendering})
	f.store.RootList[d.ID] = tt.roots
	kept, running := map[uuid.UUID]map[string][]byte{}, map[uuid.UUID]map[string][]byte{}
	for i, logs := range tt.kept {
		kept[tt.roots[i].ID] = logs
	}
	for i, logs := range tt.running {
		running[tt.roots[i].ID] = logs
	}
	f.service.WithRunLogs(archived{repo: f.repo, logs: kept, fail: tt.failArchive}, nil, 1<<20)
	if !tt.noPods {
		f.service.WithRootLogs(rootPods{org: org, logs: running, fail: tt.failPods})
	}
	v := map[string]code.Viewer{"max": f.max, "anyone": anonymous}[tt.viewer]
	roots, err := f.service.DeliveryRoots(t.Context(), v, f.repo, d.Number)
	if err != nil {
		t.Fatalf("DeliveryRoots() error = %v", err)
	}
	var gotRoots []string
	for _, r := range roots {
		gotRoots = append(gotRoots, r.Name+" "+string(r.State))
	}
	if !slices.Equal(gotRoots, tt.wantRoots) {
		t.Errorf("DeliveryRoots() = %q, want %q", gotRoots, tt.wantRoots)
	}
	logs, err := f.service.DeliveryLogs(t.Context(), v, f.repo, d.Number, code.LineRange{})
	if !sameError(err, tt.wantErr) {
		t.Fatalf("DeliveryLogs() error = %v, want %v", err, tt.wantErr)
	}
	if got := rootLogLines(logs); !slices.Equal(got, tt.want) {
		t.Errorf("DeliveryLogs() = %q, want %q", got, tt.want)
	}
}

func TestDeliveryLogs(t *testing.T) {
	started := now
	org := uuid.New()
	root := func(name string, kind code.DeliveryRootKind, state code.DeliveryRootState, ran bool) code.DeliveryRoot {
		r := code.DeliveryRoot{ID: uuid.New(), OrgID: org, Name: name, Kind: kind, State: state}
		if ran {
			r.StartedAt = &started
		}
		return r
	}
	tests := []deliveryLogsCase{
		{name: "an ended root's logs come from the archive, its preparation first, with a terminal's escapes as written", viewer: "max",
			roots: []code.DeliveryRoot{root("network", code.RootTerraform, code.RootFailed, true)},
			kept: map[int]map[string][]byte{0: {"terraform": []byte("\x1b[31mError: \x1b[0mdenied\n"), "cobranch-tools": []byte("Installed.\n"),
				"cobranch-checkout": []byte("checked out\n")}},
			want:      []string{"network/cobranch-checkout: checked out\n", "network/cobranch-tools: Installed.\n", "network/terraform: \x1b[31mError: \x1b[0mdenied\n"},
			wantRoots: []string{"network failed"}},
		{name: "a running root's come from its pod, and roots stay in the order planned", viewer: "max",
			roots: []code.DeliveryRoot{root("network", code.RootTerraform, code.RootSucceeded, true), root("app", code.RootKubernetes, code.RootRunning, true),
				root("crds", code.RootKubernetes, code.RootWaiting, false)},
			kept:      map[int]map[string][]byte{0: {"terraform": []byte("No changes.\n")}, 1: {"render": []byte("stale\n")}},
			running:   map[int]map[string][]byte{1: {"render": []byte("rendering\n")}, 2: {"render": []byte("never read\n")}},
			want:      []string{"network/terraform: No changes.\n", "app/render: rendering\n (live)"},
			wantRoots: []string{"network succeeded", "app running", "crds waiting"}},
		{name: "an applying root whose pod is gone reads the archive", viewer: "max",
			roots: []code.DeliveryRoot{root("app", code.RootKubernetes, code.RootApplying, true)},
			kept:  map[int]map[string][]byte{0: {"render": []byte("rendered\n")}}, want: []string{"app/render: rendered\n"}, wantRoots: []string{"app applying"}},
		{name: "a service that reads no pods shows a running root's log once it is kept", viewer: "max", noPods: true,
			roots:   []code.DeliveryRoot{root("app", code.RootKubernetes, code.RootRunning, true)},
			running: map[int]map[string][]byte{0: {"render": []byte("rendering\n")}}, wantRoots: []string{"app running"}},
		{name: "a root that never started has none", viewer: "max",
			roots: []code.DeliveryRoot{root("crds", code.RootKubernetes, code.RootSkipped, false)},
			kept:  map[int]map[string][]byte{0: {"render": []byte("never read\n")}}, wantRoots: []string{"crds skipped"}},
		{name: "a visitor reads no roots and no logs", viewer: "anyone",
			roots: []code.DeliveryRoot{root("network", code.RootTerraform, code.RootFailed, true)},
			kept:  map[int]map[string][]byte{0: {"terraform": []byte("Error: denied\n")}}},
		{name: "an archive that fails", viewer: "max", failArchive: errors.New("no bucket"),
			roots: []code.DeliveryRoot{root("network", code.RootTerraform, code.RootFailed, true)}, wantRoots: []string{"network failed"},
			wantErr: errors.New("no bucket")},
		{name: "pods that can't be read", viewer: "max", failPods: errors.New("no cluster"),
			roots: []code.DeliveryRoot{root("app", code.RootKubernetes, code.RootRunning, true)}, wantRoots: []string{"app running"},
			wantErr: errors.New("no cluster")},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) { tt.run(t, org) })
	}
}

func TestDeliveryLog(t *testing.T) {
	f := newFixture()
	started := now
	e := f.store.AddEnvironment(f.repo, code.Environment{Branch: "main"})
	d := f.store.AddDelivery(f.repo, code.Delivery{EnvironmentID: e.ID, Kind: code.DeliverCommit, State: code.DeliverySucceeded})
	root := code.DeliveryRoot{ID: uuid.New(), Name: "network", Kind: code.RootTerraform, State: code.RootSucceeded, StartedAt: &started}
	f.store.RootList[d.ID] = []code.DeliveryRoot{root}
	f.service.WithRunLogs(archived{repo: f.repo, logs: map[uuid.UUID]map[string][]byte{root.ID: {"terraform": []byte("No changes.\n")}}}, nil, 0)
	if l, err := f.service.DeliveryLog(t.Context(), f.max, f.repo, d.Number, "network", "terraform", code.LineRange{}); err != nil || string(l.Text) != "No changes.\n" || l.Live {
		t.Errorf("DeliveryLog(network, terraform) = %+v, %v, want its archived log", l, err)
	}
	for name, at := range map[string]struct {
		number          int64
		root, container string
	}{
		"a container that kept none":      {d.Number, "network", "cobranch-checkout"},
		"a root the delivery doesn't run": {d.Number, "app", "terraform"},
		"a delivery that isn't there":     {d.Number + 1, "network", "terraform"},
	} {
		if _, err := f.service.DeliveryLog(t.Context(), f.max, f.repo, at.number, at.root, at.container, code.LineRange{}); !errors.Is(err, repos.ErrNotFound) {
			t.Errorf("reading %s: error = %v, want not found", name, err)
		}
	}
	if _, err := f.service.DeliveryRoots(t.Context(), f.max, f.repo, d.Number+1); !errors.Is(err, repos.ErrNotFound) {
		t.Errorf("reading the roots of a delivery that isn't there: error = %v, want not found", err)
	}
}
