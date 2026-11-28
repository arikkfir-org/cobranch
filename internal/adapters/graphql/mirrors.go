package graphql

import (
	"context"
	"errors"
	"strings"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/mirrors"
)

// Mirrors is what the API needs of the mirrors' service.
type Mirrors interface {
	List(ctx context.Context, v mirrors.Viewer, orgID, repoID uuid.UUID) ([]mirrors.Mirror, error)
	Get(ctx context.Context, v mirrors.Viewer, orgID, repoID, id uuid.UUID) (mirrors.Mirror, error)
	Create(ctx context.Context, v mirrors.Viewer, orgID, repoID uuid.UUID, in mirrors.Input) (mirrors.Mirror, error)
	Change(ctx context.Context, v mirrors.Viewer, orgID, repoID, id uuid.UUID, version int64, p mirrors.Patch) (mirrors.Mirror, error)
	Delete(ctx context.Context, v mirrors.Viewer, orgID, repoID, id uuid.UUID, version int64) error
	Plan(ctx context.Context, v mirrors.Viewer, orgID, repoID, id uuid.UUID) (mirrors.AwaitedPlan, error)
	Sync(ctx context.Context, v mirrors.Viewer, orgID, repoID, id uuid.UUID, planID string) (mirrors.Mirror, error)
	Syncs(ctx context.Context, v mirrors.Viewer, orgID, repoID, id uuid.UUID, before mirrors.SyncCursor, limit int) (mirrors.SyncPage, error)
}

// mirrorSyncPage is page as the API shows it.
func mirrorSyncPage(page mirrors.SyncPage) *MirrorSyncPage {
	out := &MirrorSyncPage{Syncs: mapAll(page.Syncs, mirrorPastSync)}
	if page.Next != (mirrors.SyncCursor{}) {
		out.NextCursor = nextCursor(page.Next.FinishedAt, page.Next.ID)
	}
	return out
}

// mirrorPastSync is p as the API shows it.
func mirrorPastSync(p mirrors.PastSync) *MirrorPastSync {
	out := &MirrorPastSync{ID: p.ID.String(), Trigger: MirrorSyncTrigger(strings.ToUpper(string(p.Trigger))), StartedAt: p.StartedAt.UTC(),
		FinishedAt: p.FinishedAt.UTC(), Result: MirrorSyncResult(strings.ToUpper(string(p.Result))), CreatedCount: p.CreatedCount,
		MovedCount: p.MovedCount, DeletedCount: p.DeletedCount}
	if p.Reason != "" {
		out.Reason = &p.Reason
	}
	out.Drift = mapAll(p.Drift, func(d mirrors.Drift) *MirrorDrift {
		drift := &MirrorDrift{Ref: d.Ref}
		if d.Expected != git.ZeroSHA {
			drift.ExpectedSha = &d.Expected
		}
		if d.Found != git.ZeroSHA {
			drift.FoundSha = &d.Found
		}
		return drift
	})
	return out
}

// mirrorPlan is plan as the API shows it.
func mirrorPlan(plan mirrors.AwaitedPlan) *MirrorPlan {
	out := &MirrorPlan{Changes: make([]*MirrorPlanChange, 0, len(plan.Commands))}
	if plan.ID != "" {
		checkedAt := plan.CheckedAt.UTC()
		out.ID, out.CheckedAt = &plan.ID, &checkedAt
	}
	for _, c := range plan.Commands {
		change := &MirrorPlanChange{Ref: c.Ref, Action: MirrorPlanActionMove, FromSha: &c.Old, ToSha: &c.New}
		switch git.ZeroSHA {
		case c.Old:
			change.Action, change.FromSha = MirrorPlanActionCreate, nil
		case c.New:
			change.Action, change.ToSha = MirrorPlanActionDelete, nil
		}
		out.Changes = append(out.Changes, change)
	}
	return out
}

// mirror is m as the API shows it.
func mirror(m mirrors.Mirror) *Mirror {
	return &Mirror{ID: m.ID.String(), OrganizationID: m.OrgID.String(), RepositoryID: m.RepoID.String(), PrincipalID: m.PrincipalID.String(),
		URL: m.URL, Host: MirrorHost(strings.ToUpper(string(m.Host))), Username: m.Username, SecretID: idOrNil(m.SecretID),
		CredentialGranted: m.CredentialGranted, SSHHostKey: text(m.SSHHostKey), CaCertificate: text(m.CACertificate),
		Visibility: MirrorVisibility(strings.ToUpper(string(m.Visibility))), OnDrift: MirrorOnDrift(strings.ToUpper(string(m.OnDrift))),
		State: MirrorState(strings.ToUpper(string(m.State))), Sync: MirrorSync(strings.ToUpper(string(m.Sync))), SyncReason: text(m.SyncReason),
		SyncedAt: timeOrNil(m.SyncedAt.UTC()), Protection: MirrorProtection(strings.ToUpper(string(m.Protection))),
		ProtectionReason: text(m.ProtectionReason), CheckedAt: timeOrNil(m.CheckedAt.UTC()), Version: int(m.Version), CreatedByID: idOrNil(m.CreatedBy),
		CreatedAt: m.CreatedAt.UTC(), UpdatedByID: idOrNil(m.UpdatedBy), UpdatedAt: m.UpdatedAt.UTC()}
}

// lowered is the domain's word for an enum's value, which the API writes in capitals, or nil for none.
func lowered[Enum ~string, Word ~string](value *Enum) *Word {
	if value == nil {
		return nil
	}
	word := Word(strings.ToLower(string(*value)))
	return &word
}

// newMirror is the mirror an input makes, with the secret it names.
func newMirror(input NewMirror, secretID uuid.UUID) mirrors.Input {
	in := mirrors.Input{URL: input.URL, Username: orEmpty(input.Username), SecretID: secretID, SSHHostKey: orEmpty(input.SSHHostKey),
		CACertificate: orEmpty(input.CaCertificate)}
	if visibility := lowered[MirrorVisibility, mirrors.Visibility](input.Visibility); visibility != nil {
		in.Visibility = *visibility
	}
	if onDrift := lowered[MirrorOnDrift, mirrors.OnDrift](input.OnDrift); onDrift != nil {
		in.OnDrift = *onDrift
	}
	return in
}

// mirrorPatch is what an input sets of a mirror; it refuses a secret that is no ID.
func mirrorPatch(ctx context.Context, input MirrorChange) (mirrors.Patch, error) {
	p := mirrors.Patch{URL: input.URL, Username: input.Username, SSHHostKey: input.SSHHostKey, CACertificate: input.CaCertificate,
		Visibility: lowered[MirrorVisibility, mirrors.Visibility](input.Visibility), OnDrift: lowered[MirrorOnDrift, mirrors.OnDrift](input.OnDrift),
		State: lowered[MirrorState, mirrors.State](input.State)}
	if input.SecretID != nil {
		secretID, err := uuid.Parse(*input.SecretID)
		if err != nil {
			return mirrors.Patch{}, refuse(ctx, badUserInput, "mirror.secret_invalid", "a mirror's secret is one of the organization's own or of the repository's")
		}
		p.SecretID = &secretID
	}
	return p, nil
}

// mirrorFail maps the mirrors' errors to a field's, and leaves the rest to fail.
func mirrorFail(ctx context.Context, err error, kind, what string) error {
	switch {
	case errors.Is(err, mirrors.ErrNotFound):
		return refuse(ctx, notFound, kind+".not_found", "there is no such "+kind+", or you may not see it")
	case errors.Is(err, mirrors.ErrChanged):
		return refuse(ctx, conflict, "precondition.failed", "the mirror changed since you read it: read it again")
	case errors.Is(err, mirrors.ErrURLTaken):
		return refuse(ctx, conflict, "mirror.url_taken", "the repository already has a mirror on this remote")
	case errors.Is(err, mirrors.ErrPaused):
		return refuse(ctx, conflict, "mirror.paused", "the mirror is paused: resume it, and it syncs")
	case errors.Is(err, mirrors.ErrUnconfirmed):
		return refuse(ctx, conflict, "mirror.plan_unconfirmed", "the mirror waits for its plan to be confirmed: read the plan and name its ID")
	case errors.Is(err, mirrors.ErrPlanChanged):
		return refuse(ctx, conflict, "mirror.plan_changed", "the mirror's plan changed since you read it: read it again")
	case errors.Is(err, mirrors.ErrTooMany):
		return refuse(ctx, conflict, "mirror.too_many", "the repository keeps as many mirrors as this installation lets it")
	case errors.Is(err, mirrors.ErrForbidden):
		return refuse(ctx, forbidden, "mirror.forbidden", "this installation forbids mirrors: its administrator allows them in the Back-office")
	case errors.Is(err, mirrors.ErrHostRefused):
		return refuse(ctx, badUserInput, "mirror.host_refused", "this installation doesn't allow mirrors on this host: its administrator lists the hosts it allows")
	}
	return fail(ctx, err, kind, what)
}

// mirrorVersion is the version of a mirror that expectedVersion names, from 1: mirrors.AnyVersion without one.
func mirrorVersion(ctx context.Context, expectedVersion *int) (int64, error) {
	if expectedVersion == nil {
		return mirrors.AnyVersion, nil
	}
	if *expectedVersion < 1 {
		return 0, refuse(ctx, badUserInput, "version.invalid", "a version of the mirror, from 1")
	}
	return int64(*expectedVersion), nil
}

// mirrorTarget names what a mutation acts on: the viewer, and the organization, the repository and the mirror.
type mirrorTarget struct {
	viewer                  mirrors.Viewer
	orgID, repoID, mirrorID uuid.UUID
}

// mirrorsOf is the viewer and the organization and repository a mutation names, by ID.
func mirrorsOf(ctx context.Context, organizationID, repositoryID string) (mirrorTarget, error) {
	v, err := viewer(ctx)
	if err != nil {
		return mirrorTarget{}, err
	}
	orgID, err := parseID(ctx, organizationID, "organization")
	if err != nil {
		return mirrorTarget{}, err
	}
	repoID, err := parseID(ctx, repositoryID, "repository")
	if err != nil {
		return mirrorTarget{}, err
	}
	return mirrorTarget{viewer: v.User, orgID: orgID, repoID: repoID}, nil
}

// mirrorOf is mirrorsOf, and the mirror a mutation names.
func mirrorOf(ctx context.Context, organizationID, repositoryID, id string) (mirrorTarget, error) {
	target, err := mirrorsOf(ctx, organizationID, repositoryID)
	if err != nil {
		return mirrorTarget{}, err
	}
	if target.mirrorID, err = parseID(ctx, id, "mirror"); err != nil {
		return mirrorTarget{}, err
	}
	return target, nil
}
