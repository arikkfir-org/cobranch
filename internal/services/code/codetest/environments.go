package codetest

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/idtokens"
	"cobranch.dev/internal/services/repos"
)

// AddEnvironment records an environment in the repository.
func (s *Store) AddEnvironment(repoID uuid.UUID, e code.Environment) code.Environment {
	if e.ID == uuid.Nil {
		e.ID = uuid.New()
	}
	if e.Version == 0 {
		e.Version = 1
	}
	s.EnvironmentList[repoID] = append(s.EnvironmentList[repoID], e)
	return e
}

// AddDelivery records a delivery of one of the repository's environments, numbered after its last.
func (s *Store) AddDelivery(repoID uuid.UUID, d code.Delivery) code.Delivery {
	d.Number = int64(len(s.DeliveryList[repoID]) + 1)
	if d.ID == uuid.Nil {
		d.ID = uuid.New()
	}
	if d.Version == 0 {
		d.Version = 1
	}
	if i := slices.IndexFunc(s.EnvironmentList[repoID], func(e code.Environment) bool { return e.ID == d.EnvironmentID }); i >= 0 {
		d.Target, d.Branch = s.EnvironmentList[repoID][i].Target.DisplayName, s.EnvironmentList[repoID][i].Branch
	}
	s.DeliveryList[repoID] = append(s.DeliveryList[repoID], d)
	return d
}

// Environments lists the repository's environments by target and branch, of branch unless it is empty, as code.Store
// does.
func (s *Store) Environments(_ context.Context, repoID uuid.UUID, branch string) ([]code.Environment, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	var out []code.Environment
	for _, e := range s.EnvironmentList[repoID] {
		if branch == "" || e.Branch == branch {
			out = append(out, s.withLatest(repoID, e))
		}
	}
	slices.SortFunc(out, func(a, b code.Environment) int {
		if c := strings.Compare(a.Target.DisplayName, b.Target.DisplayName); c != 0 {
			return c
		}
		return strings.Compare(a.Branch, b.Branch)
	})
	return out, nil
}

// Environment finds one of the repository's environments, as code.Store does.
func (s *Store) Environment(_ context.Context, repoID, id uuid.UUID) (code.Environment, error) {
	if s.Fail != nil {
		return code.Environment{}, s.Fail
	}
	for _, e := range s.EnvironmentList[repoID] {
		if e.ID == id {
			return s.withLatest(repoID, e), nil
		}
	}
	return code.Environment{}, repos.ErrNotFound
}

// withLatest is e with its newest delivery.
func (s *Store) withLatest(repoID uuid.UUID, e code.Environment) code.Environment {
	for _, d := range slices.Backward(s.DeliveryList[repoID]) {
		if d.EnvironmentID == e.ID {
			e.Latest = &d
			break
		}
	}
	return e
}

// Deliveries lists an environment's deliveries of kinds, newest first, as code.Store does.
func (s *Store) Deliveries(ctx context.Context, repoID, environmentID uuid.UUID, kinds []code.DeliveryKind, before int64,
	limit int) ([]code.Delivery, error) {
	if _, err := s.Environment(ctx, repoID, environmentID); err != nil {
		return nil, err
	}
	var out []code.Delivery
	for _, d := range slices.Backward(s.DeliveryList[repoID]) {
		if d.EnvironmentID == environmentID && (before == 0 || d.Number < before) && len(out) < limit &&
			(len(kinds) == 0 || slices.Contains(kinds, d.Kind)) {
			out = append(out, d)
		}
	}
	return out, nil
}

// ArchivedBranchDeliveries lists an archived branch's deliveries of kinds, newest first, as code.Store does: those
// under its name queued in its life, before another branch took the name.
func (s *Store) ArchivedBranchDeliveries(ctx context.Context, repoID, branchID uuid.UUID, kinds []code.DeliveryKind, before int64,
	limit int) ([]code.Delivery, error) {
	b, err := s.ArchivedBranch(ctx, repoID, branchID)
	if err != nil {
		return nil, err
	}
	var out []code.Delivery
	for _, d := range slices.Backward(s.DeliveryList[repoID]) {
		if d.Branch == b.Name && s.inLife(repoID, b.Name, b.CreatedAt, d.QueuedAt) && (before == 0 || d.Number < before) && len(out) < limit &&
			(len(kinds) == 0 || slices.Contains(kinds, d.Kind)) {
			out = append(out, d)
		}
	}
	return out, nil
}

// EnvironmentObjects lists what an environment holds, as code.Store does.
func (s *Store) EnvironmentObjects(ctx context.Context, repoID, environmentID uuid.UUID) ([]code.EnvironmentObject, error) {
	if _, err := s.Environment(ctx, repoID, environmentID); err != nil {
		return nil, err
	}
	return s.Objects[environmentID], nil
}

// EnvironmentReleases lists the Helm releases an environment holds, as code.Store does, and refuses a visitor, as
// PostgreSQL refuses their role the table, which is closed to visitors.
func (s *Store) EnvironmentReleases(ctx context.Context, repoID, environmentID uuid.UUID) ([]code.EnvironmentRelease, error) {
	if auth.Visiting(ctx) {
		return nil, errors.New("permission denied for table environment_releases")
	}
	if _, err := s.Environment(ctx, repoID, environmentID); err != nil {
		return nil, err
	}
	return s.Releases[environmentID], nil
}

// DeliveryTargets lists the repository's default branch's targets, as code.Store does.
func (s *Store) DeliveryTargets(_ context.Context, repoID uuid.UUID) ([]code.Target, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	return s.Targets[repoID], nil
}

// ClusterSecrets finds those of ids among Clusters, as code.Store does; it doesn't tell organizations apart.
func (s *Store) ClusterSecrets(_ context.Context, _ uuid.UUID, ids []uuid.UUID) ([]code.ClusterSecret, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	var out []code.ClusterSecret
	for _, c := range s.Clusters {
		if slices.Contains(ids, c.ID) {
			out = append(out, c)
		}
	}
	return out, nil
}

// Delivery finds one of the repository's deliveries by number, as code.Store does.
func (s *Store) Delivery(_ context.Context, repoID uuid.UUID, number int64) (code.Delivery, error) {
	if s.Fail != nil {
		return code.Delivery{}, s.Fail
	}
	if number < 1 || number > int64(len(s.DeliveryList[repoID])) {
		return code.Delivery{}, repos.ErrNotFound
	}
	return s.DeliveryList[repoID][number-1], nil
}

// DeliveryRoots lists the roots RootList holds for the repository's delivery with the number, as code.Store does.
func (s *Store) DeliveryRoots(_ context.Context, repoID uuid.UUID, number int64) ([]code.DeliveryRoot, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	if number < 1 || number > int64(len(s.DeliveryList[repoID])) {
		return nil, nil
	}
	return s.RootList[s.DeliveryList[repoID][number-1].ID], nil
}

// Redeliver queues a delivery of the environment's branch's head for actor, superseding the others that haven't
// started applying, as code.Store does.
func (s *Store) Redeliver(ctx context.Context, actor uuid.UUID, repoID, environmentID uuid.UUID) (code.Delivery, error) {
	e, err := s.Environment(ctx, repoID, environmentID)
	if err != nil {
		return code.Delivery{}, err
	}
	if e.Paused {
		return code.Delivery{}, code.ErrEnvironmentPaused
	}
	return s.deliverHead(repoID, e, actor, code.TriggeredByRedeliver)
}

// PauseEnvironment pauses an environment for actor, cancelling its deliveries that haven't started applying, as
// code.Store does.
func (s *Store) PauseEnvironment(ctx context.Context, actor uuid.UUID, repoID, environmentID uuid.UUID) (code.Environment, error) {
	return s.changeEnvironment(ctx, repoID, environmentID, func(e *code.Environment) error {
		if e.Paused {
			return code.ErrEnvironmentPaused
		}
		e.Paused = true
		s.cancelDeliveries(repoID, e.ID, "paused by "+s.Names[actor])
		return nil
	})
}

// ResumeEnvironment resumes a paused environment for actor and queues a delivery of its branch's head, as code.Store
// does.
func (s *Store) ResumeEnvironment(ctx context.Context, actor uuid.UUID, repoID, environmentID uuid.UUID) (code.Environment, error) {
	e, err := s.changeEnvironment(ctx, repoID, environmentID, func(e *code.Environment) error {
		if !e.Paused {
			return code.ErrEnvironmentNotPaused
		}
		e.Paused = false
		return nil
	})
	if err != nil {
		return code.Environment{}, err
	}
	if _, err := s.deliverHead(repoID, e, actor, code.TriggeredByResume); err != nil {
		return code.Environment{}, err
	}
	return s.Environment(ctx, repoID, environmentID)
}

// StartDelivery queues a waiting delivery for actor, as code.Store does.
func (s *Store) StartDelivery(ctx context.Context, actor uuid.UUID, repoID uuid.UUID, number int64) (code.Delivery, error) {
	d, err := s.Delivery(ctx, repoID, number)
	if err != nil {
		return code.Delivery{}, err
	}
	if d.State != code.DeliveryWaiting {
		return code.Delivery{}, code.ErrDeliveryNotWaiting
	}
	d.State, d.Reason, d.Version = code.DeliveryQueued, "", d.Version+1
	d.StartedBy = &code.Principal{ID: actor, DisplayName: s.Names[actor]}
	s.DeliveryList[repoID][number-1] = d
	return d, nil
}

// Render is the render kept for a delivery, or with root for that one of its roots, and whether one is kept.
func (s *Store) Render(deliveryID uuid.UUID, root string) ([]byte, bool) {
	if root != "" {
		manifests, kept := s.RootRenders[deliveryID][root]
		return manifests, kept
	}
	manifests, kept := s.Renders[deliveryID]
	return manifests, kept
}

// KeepRender keeps a rendering delivery's render, once, or with root that of the one of its roots root names, as
// code.Store does: a delivery here runs the roots RootNames names for it.
func (s *Store) KeepRender(_ context.Context, deliveryID uuid.UUID, root string, manifests []byte) error {
	if root != "" {
		_, kept := s.RootRenders[deliveryID][root]
		if kept || !slices.Contains(s.RootNames[deliveryID], root) {
			return code.ErrDeliveryNotRendering
		}
		if s.RootRenders[deliveryID] == nil {
			s.RootRenders[deliveryID] = map[string][]byte{}
		}
		s.RootRenders[deliveryID][root] = manifests
		return nil
	}
	for _, list := range s.DeliveryList {
		for _, d := range list {
			if d.ID != deliveryID {
				continue
			}
			if _, kept := s.Renders[deliveryID]; kept || d.State != code.DeliveryRendering {
				return code.ErrDeliveryNotRendering
			}
			s.Renders[deliveryID] = manifests
			return nil
		}
	}
	return code.ErrDeliveryNotRendering
}

// ReportTerraformRoot keeps a report of one of a delivery's Terraform roots over the one before, as code.Store does.
func (s *Store) ReportTerraformRoot(_ context.Context, deliveryID uuid.UUID, report code.TerraformRootReport) error {
	if !slices.Contains(s.TerraformRootNames[deliveryID], report.Name) {
		return code.ErrNotRunningTerraform
	}
	reports := slices.DeleteFunc(s.TerraformReports[deliveryID], func(r code.TerraformRootReport) bool { return r.Name == report.Name })
	s.TerraformReports[deliveryID] = append(reports, report)
	return nil
}

// ReportImageRoot keeps a report of one of a delivery's image roots over the one before, as code.Store does.
func (s *Store) ReportImageRoot(_ context.Context, deliveryID uuid.UUID, report code.ImageRootReport) error {
	if !slices.Contains(s.ImageRootNames[deliveryID], report.Name) {
		return code.ErrNotCopyingImage
	}
	reports := slices.DeleteFunc(s.ImageReports[deliveryID], func(r code.ImageRootReport) bool { return r.Name == report.Name })
	s.ImageReports[deliveryID] = append(reports, report)
	return nil
}

// ImageRoots lists what a delivery's pods reported of its image roots, as code.Store does.
func (s *Store) ImageRoots(_ context.Context, deliveryID uuid.UUID) ([]code.ImageRootReport, error) {
	return s.ImageReports[deliveryID], nil
}

// ReportBucketRoot keeps a report of one of a delivery's bucket roots over the one before, as code.Store does.
func (s *Store) ReportBucketRoot(_ context.Context, deliveryID uuid.UUID, report code.BucketRootReport) error {
	if !slices.Contains(s.BucketRootNames[deliveryID], report.Name) {
		return code.ErrNotPublishingBucket
	}
	reports := slices.DeleteFunc(s.BucketReports[deliveryID], func(r code.BucketRootReport) bool { return r.Name == report.Name })
	s.BucketReports[deliveryID] = append(reports, report)
	return nil
}

// BucketRoots lists what a delivery's pods reported of its bucket roots, as code.Store does.
func (s *Store) BucketRoots(_ context.Context, deliveryID uuid.UUID) ([]code.BucketRootReport, error) {
	return s.BucketReports[deliveryID], nil
}

// ReportRelease keeps a report of one of a delivery's Helm roots' releases over the one before, as code.Store does.
func (s *Store) ReportRelease(_ context.Context, deliveryID uuid.UUID, report code.ReleaseReport) error {
	if !slices.Contains(s.HelmRootNames[deliveryID], report.Root) {
		return code.ErrNotRunningRelease
	}
	reports := slices.DeleteFunc(s.ReleaseReports[deliveryID], func(r code.ReleaseReport) bool { return r.Root == report.Root })
	s.ReleaseReports[deliveryID] = append(reports, report)
	return nil
}

// TerraformRoots lists what a delivery's pod reported of its Terraform roots, as code.Store does.
func (s *Store) TerraformRoots(_ context.Context, deliveryID uuid.UUID) ([]code.TerraformRootReport, error) {
	return s.TerraformReports[deliveryID], nil
}

// IssueDeliveryIDToken issues a delivery an ID token as code.Store does: one that hasn't ended and whose Terraform
// roots TerraformRootNames lists, in workspace default, or whose image roots ImageRootNames lists or bucket roots BucketRootNames lists, in no workspace.
func (s *Store) IssueDeliveryIDToken(ctx context.Context, repoID uuid.UUID, number int64, audience string, limit int, since time.Time,
	sign func(d idtokens.Delivery) (uuid.UUID, error)) error {
	d, err := s.Delivery(ctx, repoID, number)
	if err != nil {
		return err
	}
	workspace := "default"
	switch {
	case d.EndedAt != nil, len(s.TerraformRootNames[d.ID]) == 0 && len(s.ImageRootNames[d.ID]) == 0 && len(s.BucketRootNames[d.ID]) == 0:
		return repos.ErrNotFound
	case len(s.TerraformRootNames[d.ID]) == 0:
		workspace = ""
	}
	issuedCount := 0
	for _, t := range s.IDTokens[d.ID] {
		if t.At.After(since) {
			issuedCount++
		}
	}
	if issuedCount >= limit {
		return code.ErrIDTokenLimit
	}
	tokenID, err := sign(idtokens.Delivery{ID: d.ID, RepoID: repoID, EnvironmentID: d.EnvironmentID, OrgSlug: s.SlugList[repoID][0],
		RepoSlug: s.SlugList[repoID][1], Environment: d.Target, Ref: "refs/heads/" + d.Branch, SHA: d.SHA, Workspace: workspace,
		Action: code.IDTokenAction(d.Kind, false), Number: d.Number})
	if err != nil {
		return err
	}
	if s.IDTokens == nil {
		s.IDTokens = map[uuid.UUID][]IssuedIDToken{}
	}
	s.IDTokens[d.ID] = append(s.IDTokens[d.ID], IssuedIDToken{Audience: audience, ID: tokenID, At: s.Now})
	return nil
}

// deliverHead queues a delivery of the head of e's branch for actor, superseding e's others.
func (s *Store) deliverHead(repoID uuid.UUID, e code.Environment, actor uuid.UUID, trigger code.DeliveryTrigger) (code.Delivery, error) {
	i := slices.IndexFunc(s.BranchList[repoID], func(b code.Branch) bool { return b.Name == e.Branch })
	if i < 0 {
		return code.Delivery{}, repos.ErrNotFound
	}
	number := int64(len(s.DeliveryList[repoID]) + 1)
	s.cancelDeliveries(repoID, e.ID, "superseded by #"+strconv.FormatInt(number, 10))
	return s.AddDelivery(repoID, code.Delivery{EnvironmentID: e.ID, Kind: code.DeliverCommit, SHA: s.BranchList[repoID][i].Head,
		Trigger: trigger, State: code.DeliveryQueued, StartedBy: &code.Principal{ID: actor, DisplayName: s.Names[actor]},
		QueuedAt: s.Now}), nil
}

// cancelDeliveries cancels an environment's deliveries that haven't started applying, for reason.
func (s *Store) cancelDeliveries(repoID, environmentID uuid.UUID, reason string) {
	for i, d := range s.DeliveryList[repoID] {
		if d.EnvironmentID == environmentID && (d.State == code.DeliveryWaiting || d.State == code.DeliveryQueued || d.State == code.DeliveryRendering) {
			now := s.Now
			d.State, d.Reason, d.EndedAt, d.Version = code.DeliveryCancelled, reason, &now, d.Version+1
			s.DeliveryList[repoID][i] = d
		}
	}
}

// changeEnvironment applies fn to an environment and bumps its version, unless fn refuses.
func (s *Store) changeEnvironment(ctx context.Context, repoID, id uuid.UUID, fn func(e *code.Environment) error) (code.Environment, error) {
	if _, err := s.Environment(ctx, repoID, id); err != nil {
		return code.Environment{}, err
	}
	i := slices.IndexFunc(s.EnvironmentList[repoID], func(e code.Environment) bool { return e.ID == id })
	e := s.EnvironmentList[repoID][i]
	if err := fn(&e); err != nil {
		return code.Environment{}, err
	}
	e.Version++
	s.EnvironmentList[repoID][i] = e
	return s.withLatest(repoID, e), nil
}
