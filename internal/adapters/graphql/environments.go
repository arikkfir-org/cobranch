package graphql

import (
	"fmt"
	"strconv"
	"strings"

	"cobranch.dev/internal/services/code"
)

// environment is e, of the repository repositoryID names, as the API shows it.
func environment(repositoryID string, e code.Environment) *Environment {
	out := &Environment{ID: e.ID.String(), Target: commitPrincipal(&e.Target), Branch: nonEmpty(e.Branch), Tag: nonEmpty(e.Tag), Namespace: e.Namespace,
		Revision: nonEmpty(e.Revision), SyncedAt: utc(e.SyncedAt), Sync: EnvironmentSync(strings.ToUpper(string(e.Sync))),
		Health: EnvironmentHealth(strings.ToUpper(string(e.Health))), Paused: e.Paused, DryRun: e.DryRun, CreatedAt: e.CreatedAt.UTC(),
		Version: int(e.Version), RepositoryID: repositoryID}
	if e.ClusterSecretID != nil {
		cluster := e.ClusterSecretID.String()
		out.ClusterSecretID = &cluster
	}
	out.ClusterName, out.URL = nonEmpty(e.ClusterName), nonEmpty(e.URL)
	out.State, out.FailureReason = EnvironmentState(strings.ToUpper(string(e.State))), nonEmpty(e.FailureReason)
	out.RetryAt, out.ObservedAt = utc(e.RetryAt), utc(e.ObservedAt)
	out.Renders = mapAll(e.Renders, func(r code.Render) *Render {
		render := &Render{Kind: RenderKind(strings.ToUpper(r.Kind)), Path: r.Path}
		if r.Chart != nil {
			render.Chart = &RenderChart{Name: r.Chart.Name, Repository: nonEmpty(r.Chart.Repository), Version: r.Chart.Version}
		}
		return render
	})
	if c := e.Candidate; c != nil {
		out.Candidate = &CandidateRef{Number: int(c.Number), Branch: c.Branch}
	}
	if e.Latest != nil {
		out.LatestDelivery = delivery(*e.Latest)
	}
	return out
}

// environmentObject is o as the API shows it.
func environmentObject(o code.EnvironmentObject) *EnvironmentObject {
	out := &EnvironmentObject{Group: o.Group, Version: o.Version, Kind: o.Kind, Namespace: o.Namespace, Name: o.Name,
		Health: EnvironmentHealth(strings.ToUpper(string(o.Health))), Message: o.Message, Readiness: nonEmpty(o.Ready),
		CreatedAt: utc(o.CreatedAt), Root: nonEmpty(o.Root)}
	if o.DeliveryNumber != 0 {
		number := int(o.DeliveryNumber)
		out.Delivery = &number
	}
	return out
}

// deliveryTarget is t as the API shows it.
func deliveryTarget(t code.DeliveryTarget) *DeliveryTarget {
	out := &DeliveryTarget{Name: t.Name, Branches: nonNil(t.Branches), Tags: nonNil(t.Tags), ReachableFrom: nonEmpty(t.ReachableFrom),
		ClusterName: nonEmpty(t.ClusterName), Namespace: t.Namespace, URL: nonEmpty(t.URL)}
	if t.ClusterSecretID != nil {
		cluster := t.ClusterSecretID.String()
		out.ClusterSecretID = &cluster
	}
	return out
}

// deliveryKinds are kinds as the domain names them.
func deliveryKinds(kinds []DeliveryKind) []code.DeliveryKind {
	out := make([]code.DeliveryKind, 0, len(kinds))
	for _, k := range kinds {
		out = append(out, code.DeliveryKind(strings.ToLower(string(k))))
	}
	return out
}

// environments are list, of the repository repositoryID names, as the API shows them.
func environments(repositoryID string, list []code.Environment) []*Environment {
	return mapAll(list, func(e code.Environment) *Environment { return environment(repositoryID, e) })
}

// delivery is d as the API shows it.
func delivery(d code.Delivery) *Delivery {
	out := &Delivery{ID: d.ID.String(), Number: int(d.Number), EnvironmentID: d.EnvironmentID.String(), Target: d.Target,
		Branch: nonEmpty(d.Branch), Tag: nonEmpty(d.Tag), Kind: DeliveryKind(strings.ToUpper(string(d.Kind))), Sha: nonEmpty(d.SHA), Subject: d.Subject,
		Trigger: DeliveryTrigger(strings.ToUpper(string(d.Trigger))), State: DeliveryState(strings.ToUpper(string(d.State))),
		Reason: d.Reason, StartProblem: startProblem(d.StartProblem), DryRun: d.DryRun, StartedBy: commitPrincipal(d.StartedBy), QueuedAt: d.QueuedAt.UTC(), StartedAt: utc(d.StartedAt),
		EndedAt: utc(d.EndedAt), Version: int(d.Version)}
	if d.PushID != nil {
		out.Push = idOf(*d.PushID)
	}
	out.Estimate, out.Performance = estimate(d.Estimate), performances(d.Performance)
	return out
}

// deliveryPage is page as the API shows it.
func deliveryPage(page code.DeliveryPage) *DeliveryPage {
	out := &DeliveryPage{Deliveries: mapAll(page.Deliveries, delivery)}
	if page.Next != 0 {
		next := strconv.FormatInt(page.Next, 10)
		out.NextCursor = &next
	}
	return out
}

// deliveryRoot is one of a delivery's roots as the API shows it.
func deliveryRoot(r code.DeliveryRoot) *DeliveryRoot {
	dependsOn := r.DependsOn
	if dependsOn == nil {
		dependsOn = []string{}
	}
	objects := make([]*DeliveryRootObject, 0, len(r.Objects))
	for _, o := range r.Objects {
		objects = append(objects, &DeliveryRootObject{Group: o.Group, Version: o.Version, Kind: o.Kind, Namespace: o.Namespace, Name: o.Name,
			Action: DeliveryObjectAction(strings.ToUpper(string(o.Action)))})
	}
	return &DeliveryRoot{Name: r.Name, Kind: DeliveryRootKind(strings.ToUpper(string(r.Kind))), DependsOn: dependsOn,
		State: DeliveryRootState(strings.ToUpper(string(r.State))), Reason: r.Reason, StartedAt: utc(r.StartedAt), EndedAt: utc(r.EndedAt),
		StartProblem: startProblem(r.StartProblem), Release: deliveryRootRelease(r.Release), Objects: objects}
}

// deliveryRootRelease is a Helm root's release as the API shows it, nil for another root's.
func deliveryRootRelease(r *code.DeliveryRelease) *DeliveryRootRelease {
	if r == nil {
		return nil
	}
	changes := r.Changes
	if changes == nil {
		changes = []string{}
	}
	out := &DeliveryRootRelease{Name: r.Name, Namespace: r.Namespace, Uninstalled: r.Uninstalled, Status: nonEmpty(r.Status),
		Chart: nonEmpty(r.Chart), ChartVersion: nonEmpty(r.ChartVersion), Notes: nonEmpty(r.Notes), Changes: changes}
	if r.Revision > 0 {
		out.Revision = &r.Revision
	}
	return out
}

// environmentRelease is a release an environment holds as the API shows it.
func environmentRelease(r code.EnvironmentRelease) *EnvironmentRelease {
	out := &EnvironmentRelease{Name: r.Name, Namespace: r.Namespace, Root: r.Root, Revision: r.Revision, Status: r.Status,
		Chart: nonEmpty(r.Chart), ChartVersion: nonEmpty(r.ChartVersion), Notes: nonEmpty(r.Notes)}
	if r.DeliveryNumber != 0 {
		number := int(r.DeliveryNumber)
		out.Delivery = &number
	}
	return out
}

// deliveryLog is the log of one container of a delivery's root as the API shows it, as UTF-8 text.
func deliveryLog(l code.DeliveryLog) *DeliveryLog {
	return &DeliveryLog{Root: l.Root, Container: l.Container, Text: strings.ToValidUTF8(string(l.Text), "\uFFFD"), Live: l.Live}
}

// deliveryLogEvent is one event of a delivery's stream as the API shows it.
func deliveryLogEvent(e code.DeliveryLogEvent) (*DeliveryLogEvent, error) {
	out := &DeliveryLogEvent{Kind: DeliveryLogEventKind(strings.ToUpper(string(e.Kind)))}
	switch e.Kind {
	case code.LogEventState, code.LogEventEnd:
		out.Delivery = delivery(e.Delivery)
	case code.LogEventRoots:
		out.Roots = mapAll(e.Roots, deliveryRoot)
	case code.LogEventLines:
		cursor := e.Sent.String()
		out.Lines, out.Cursor = deliveryLogLines(e.Lines), &cursor
	default:
		return nil, fmt.Errorf("a delivery's stream has no event %q", e.Kind)
	}
	return out, nil
}

// deliveryLogLines are a root's log's new lines as the API shows them, their text as UTF-8.
func deliveryLogLines(l code.LogLines) *DeliveryLogLines {
	out := &DeliveryLogLines{Root: l.Root, Container: l.Container, FromLine: l.FromLine, Lines: make([]string, 0, len(l.Lines))}
	for _, line := range l.Lines {
		out.Lines = append(out.Lines, strings.ToValidUTF8(line.Text, "\uFFFD"))
	}
	return out
}
