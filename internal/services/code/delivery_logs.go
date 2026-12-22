package code

import (
	"cmp"
	"context"
	"fmt"
	"slices"
	"time"

	"github.com/google/uuid"
	"go.opentelemetry.io/otel/attribute"

	"cobranch.dev/internal/services/jobs"
	"cobranch.dev/internal/services/repos"
)

// DeliveryRootKind is what runs one of a delivery's roots.
type DeliveryRootKind string

// What runs a root: Terraform, in the root's directory, a render of Kubernetes manifests, Helm, which installs
// the root's chart as a release, a copy of an image to the environment's registry, or an upload of an artifact's files to its bucket.
const (
	RootTerraform  DeliveryRootKind = "terraform"
	RootKubernetes DeliveryRootKind = "kubernetes"
	RootHelm       DeliveryRootKind = "helm"
	RootImage      DeliveryRootKind = "image"
	RootBucket     DeliveryRootKind = "bucket"
)

// DeliveryRootState is where one of a delivery's roots stands.
type DeliveryRootState string

// Where a root stands: waiting for the roots it depends on, or for room; running in its pod; applying, for a
// Kubernetes root whose render is in; and how it ended, skipped when a root it depends on didn't succeed.
const (
	RootWaiting   DeliveryRootState = "waiting"
	RootRunning   DeliveryRootState = "running"
	RootApplying  DeliveryRootState = "applying"
	RootSucceeded DeliveryRootState = "succeeded"
	RootFailed    DeliveryRootState = "failed"
	RootSkipped   DeliveryRootState = "skipped"
)

// DeliveryRoot is one of the roots a delivery runs, each in a pod of its own: a root of its commit's /cobranch.yaml.
type DeliveryRoot struct {
	// ID is its pod's key, which its logs are kept under, and OrgID its organization.
	ID    uuid.UUID
	OrgID uuid.UUID
	// Name is its name in /cobranch.yaml; "*" for the one root of a delivery whose file names none.
	Name string
	Kind DeliveryRootKind
	// DependsOn names the roots that must succeed before it starts.
	DependsOn []string
	State     DeliveryRootState
	// Reason is why it waits, failed or was skipped; empty otherwise.
	Reason string
	// StartProblem is its start, which the controller tried and failed and tries again, while it waits; nil without
	// one.
	StartProblem *jobs.StartProblem
	StartedAt    *time.Time
	EndedAt      *time.Time
	// Release is a Helm root's release, nil for another kind of root.
	Release *DeliveryRelease
	// Objects are the objects a Kubernetes or Helm root's apply touched, each with what it did to it, those it pruned
	// last.
	Objects []DeliveryObject
}

// DeliveryObject is an object one of a delivery's roots touched, and what its apply did to it.
type DeliveryObject struct {
	Group     string       `json:"group"`
	Version   string       `json:"version"`
	Kind      string       `json:"kind"`
	Namespace string       `json:"namespace"`
	Name      string       `json:"name"`
	Action    ObjectAction `json:"action"`
}

// DeliveryLog is the log of one of the containers of a delivery's root's pod, with the values the delivery masks
// hidden and the escape sequences a terminal reads as the command wrote them: as the controller kept it once the root
// ended, or so far while the root runs.
type DeliveryLog struct {
	// Root is the root's name.
	Root      string
	Container string
	Text      []byte
	// Live reports it was read from the running pod: it grows until the root ends.
	Live bool
}

// LiveRootLogs reads running roots' logs from their pods: Kubernetes.
type LiveRootLogs interface {
	// RenderLogs reads each of the containers' logs of the pod with key id so far, at most limit bytes each, the
	// delivery's masked values hidden, by container; none once its pod is gone.
	RenderLogs(ctx context.Context, orgID, id uuid.UUID, limit int64) (map[string][]byte, error)
	// RenderMasked reads the values the logs of the pod with key id hide. It answers none once the pod is gone.
	RenderMasked(ctx context.Context, orgID, id uuid.UUID) ([]string, error)
	// FollowRenderLog sends the lines of one container of the pod with key id as the container writes them, each whole
	// and without a time, after the first skip lines. It hides the values in masked, and reads at most limit bytes of
	// the log. The channel closes once the container ends or ctx ends. A container that hasn't started, or whose pod is
	// gone, sends none.
	FollowRenderLog(ctx context.Context, orgID, id uuid.UUID, container string, masked []string, skip int, limit int64) (<-chan jobs.LogLine, error)
	// WatchRenderPod sends the containers of the pod with key id as steps, at once and again each time one starts or
	// ends. It sends none while the pod isn't there yet. The channel closes once the pod is deleted or ctx ends.
	WatchRenderPod(ctx context.Context, orgID, id uuid.UUID) (<-chan []jobs.Step, error)
}

// WithRootLogs has the Service read running roots' logs from live, and answers it; ended roots' logs it reads where
// WithRunLogs has it read ended runs'. Without it, a root shows no log until it ends.
func (s *Service) WithRootLogs(live LiveRootLogs) *Service {
	s.rootLogs = live
	return s
}

// DeliveryRoots lists the roots one of the repository's deliveries runs, in the order it planned them; it takes
// repo.read. A delivery that isn't there is repos.ErrNotFound; one that hasn't planned its roots yet has none, and a
// visitor reads none: a root's reason says what its command, or the target's cluster, answered.
func (s *Service) DeliveryRoots(ctx context.Context, v Viewer, repoID uuid.UUID, number int64) ([]DeliveryRoot, error) {
	ctx, span := tracer.Start(ctx, "code.Service.DeliveryRoots")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.delivery.number", number))
	roots, err := s.deliveryRoots(ctx, v, repoID, number)
	if err != nil {
		return nil, recordFailure(span, "reading the delivery's roots", err)
	}
	return roots, nil
}

// deliveryRoots reads a delivery's roots, as DeliveryRoots answers them.
func (s *Service) deliveryRoots(ctx context.Context, v Viewer, repoID uuid.UUID, number int64) ([]DeliveryRoot, error) {
	visiting, err := s.reads(ctx, v, repoID)
	if err != nil {
		return nil, err
	}
	if _, err := s.store.Delivery(ctx, repoID, number); err != nil {
		return nil, fmt.Errorf("finding delivery #%d: %w", number, err)
	}
	if visiting {
		return nil, nil
	}
	roots, err := s.store.DeliveryRoots(ctx, repoID, number)
	if err != nil {
		return nil, fmt.Errorf("listing delivery #%d's roots: %w", number, err)
	}
	return roots, nil
}

// DeliveryLogs reads the logs of one of the repository's deliveries' roots, by root in the order the delivery planned
// them, each root's preparation first and its own container last: as the controller kept them once the root ended,
// from its pod while it runs, each held to lines; it takes repo.read. A delivery that isn't there is repos.ErrNotFound;
// a root that never started a pod has none, and a visitor reads none.
func (s *Service) DeliveryLogs(ctx context.Context, v Viewer, repoID uuid.UUID, number int64, lines LineRange) ([]DeliveryLog, error) {
	ctx, span := tracer.Start(ctx, "code.Service.DeliveryLogs")
	defer span.End()
	span.SetAttributes(attribute.String("cobranch.repository.id", repoID.String()), attribute.Int64("cobranch.delivery.number", number))
	roots, err := s.deliveryRoots(ctx, v, repoID, number)
	if err != nil {
		return nil, recordFailure(span, "reading the delivery's roots", err)
	}
	var out []DeliveryLog
	for _, root := range roots {
		logs, live, err := s.readRootLogs(ctx, repoID, root)
		if err != nil {
			return nil, recordFailure(span, "reading the delivery's logs", err)
		}
		of := make([]DeliveryLog, 0, len(logs))
		for container, log := range logs {
			text, _ := lines.cut(log, nil)
			of = append(of, DeliveryLog{Root: root.Name, Container: container, Text: text, Live: live})
		}
		slices.SortFunc(of, func(a, b DeliveryLog) int {
			return cmp.Or(cmp.Compare(rootLogRank(a.Container), rootLogRank(b.Container)), cmp.Compare(a.Container, b.Container))
		})
		out = append(out, of...)
	}
	return out, nil
}

// DeliveryLog reads the log of one container of one of a delivery's roots, as DeliveryLogs does; it takes repo.read.
// A delivery, a root or a container of its that isn't there, or hasn't logged yet, is repos.ErrNotFound.
func (s *Service) DeliveryLog(ctx context.Context, v Viewer, repoID uuid.UUID, number int64, root, container string, lines LineRange) (DeliveryLog, error) {
	logs, err := s.DeliveryLogs(ctx, v, repoID, number, lines)
	if err != nil {
		return DeliveryLog{}, err
	}
	for _, l := range logs {
		if l.Root == root && l.Container == container {
			return l, nil
		}
	}
	return DeliveryLog{}, fmt.Errorf("container %q of root %q of delivery #%d: %w", container, root, number, repos.ErrNotFound)
}

// readRootLogs reads root's logs where they are: its pod's while it runs or applies, the archive's once its pod is
// gone, none before it started. live reports they came from its pod.
func (s *Service) readRootLogs(ctx context.Context, repoID uuid.UUID, root DeliveryRoot) (_ map[string][]byte, live bool, _ error) {
	if root.StartedAt == nil {
		return nil, false, nil
	}
	if (root.State == RootRunning || root.State == RootApplying) && s.rootLogs != nil {
		logs, err := s.rootLogs.RenderLogs(ctx, root.OrgID, root.ID, s.logs.limit)
		if err != nil {
			return nil, false, fmt.Errorf("reading root %s's pod's logs: %w", root.Name, err)
		}
		if len(logs) > 0 {
			return logs, true, nil
		}
	}
	if s.logs.archived == nil {
		return nil, false, nil
	}
	logs, err := s.logs.archived.Read(ctx, repoID, root.ID)
	if err != nil {
		return nil, false, fmt.Errorf("reading root %s's archived logs: %w", root.Name, err)
	}
	return logs, false, nil
}

// rootLogRank orders a root's logs as its pod runs its containers: the checkout's, then those of the tools it
// installs, then its own.
func rootLogRank(container string) int {
	switch container {
	case CheckoutContainer:
		return 0
	case ToolsContainer:
		return 1
	}
	return 2
}

// ToolsContainer is the init container that installs Cobranch's own tools beside a root's command.
const ToolsContainer = "cobranch-tools"
