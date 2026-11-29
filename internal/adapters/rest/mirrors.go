package rest

import (
	"context"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/services/mirrors"
)

// Mirrors is what the API needs of the mirrors' service.
type Mirrors interface {
	List(ctx context.Context, v mirrors.Viewer, orgID, repoID uuid.UUID) ([]mirrors.Mirror, error)
	FollowList(ctx context.Context, v mirrors.Viewer, orgID, repoID uuid.UUID) (<-chan []mirrors.Mirror, error)
	Get(ctx context.Context, v mirrors.Viewer, orgID, repoID, id uuid.UUID) (mirrors.Mirror, error)
	Create(ctx context.Context, v mirrors.Viewer, orgID, repoID uuid.UUID, in mirrors.Input) (mirrors.Mirror, error)
	Connect(ctx context.Context, v mirrors.Viewer, orgID, repoID uuid.UUID, rawURL, state string) (mirrors.Connection, error)
	Change(ctx context.Context, v mirrors.Viewer, orgID, repoID, id uuid.UUID, version int64, p mirrors.Patch) (mirrors.Mirror, error)
	Delete(ctx context.Context, v mirrors.Viewer, orgID, repoID, id uuid.UUID, version int64) error
	Plan(ctx context.Context, v mirrors.Viewer, orgID, repoID, id uuid.UUID) (mirrors.AwaitedPlan, error)
	Sync(ctx context.Context, v mirrors.Viewer, orgID, repoID, id uuid.UUID, planID string) (mirrors.Mirror, error)
	Syncs(ctx context.Context, v mirrors.Viewer, orgID, repoID, id uuid.UUID, before mirrors.SyncCursor, limit int) (mirrors.SyncPage, error)
}

// mirror is m as the API shows it.
func mirror(m mirrors.Mirror) Mirror {
	out := Mirror{Id: m.ID, OrgID: m.OrgID, RepositoryID: m.RepoID, PrincipalID: m.PrincipalID, Url: m.URL, Host: MirrorHost(m.Host),
		Username: m.Username, CredentialGranted: m.CredentialGranted, Visibility: MirrorVisibility(m.Visibility), OnDrift: MirrorOnDrift(m.OnDrift),
		PublicationCleared: m.PublicationCleared, State: MirrorState(m.State), Sync: MirrorSync(m.Sync), Protection: MirrorProtection(m.Protection), Version: m.Version,
		CreatedAt: m.CreatedAt.UTC(), UpdatedAt: m.UpdatedAt.UTC()}
	for to, from := range map[**uuid.UUID]uuid.UUID{&out.SecretID: m.SecretID, &out.CreatedByID: m.CreatedBy, &out.UpdatedByID: m.UpdatedBy} {
		if from != uuid.Nil {
			*to = &from
		}
	}
	for to, from := range map[**string]string{&out.SshHostKey: m.SSHHostKey, &out.CaCertificate: m.CACertificate, &out.SyncReason: m.SyncReason,
		&out.ProtectionReason: m.ProtectionReason} {
		if from != "" {
			*to = &from
		}
	}
	for to, from := range map[**time.Time]time.Time{&out.SyncedAt: m.SyncedAt, &out.CheckedAt: m.CheckedAt} {
		if !from.IsZero() {
			at := from.UTC()
			*to = &at
		}
	}
	return out
}

// mirrorTag is m's ETag: its version, quoted.
func mirrorTag(m mirrors.Mirror) string {
	return `"` + strconv.FormatInt(m.Version, 10) + `"`
}

// mirrorLocation is the URL of m, in the organization and the repository the path names.
func mirrorLocation(orgSlug, repoSlug string, m mirrors.Mirror) string {
	return BaseURL + "/orgs/" + url.PathEscape(orgSlug) + "/repos/" + url.PathEscape(repoSlug) + "/mirrors/" + m.ID.String()
}

// mirrorFail maps the mirrors' errors to problems, and leaves the rest to fail.
func mirrorFail(err error, kind string) error {
	switch {
	case errors.Is(err, mirrors.ErrNotFound):
		return refuse(http.StatusNotFound, kind+".not_found", "There is no such "+kind+", or you may not see it.")
	case errors.Is(err, mirrors.ErrChanged):
		return refuse(http.StatusPreconditionFailed, "precondition.failed", "The mirror changed since you read it: read it again.")
	case errors.Is(err, mirrors.ErrURLTaken):
		return refuse(http.StatusConflict, "mirror.url_taken", "The repository already has a mirror on this remote.")
	case errors.Is(err, mirrors.ErrPaused):
		return refuse(http.StatusConflict, "mirror.paused", "The mirror is paused: resume it, and it syncs.")
	case errors.Is(err, mirrors.ErrDeleting):
		return refuse(http.StatusConflict, "mirror.deleting", "The mirror is being deleted: it syncs and changes no more.")
	case errors.Is(err, mirrors.ErrUnconfirmed):
		return refuse(http.StatusConflict, "mirror.plan_unconfirmed", "The mirror waits for its plan to be confirmed: read the plan and name its ID.")
	case errors.Is(err, mirrors.ErrPlanChanged):
		return refuse(http.StatusConflict, "mirror.plan_changed", "The mirror's plan changed since you read it: read it again.")
	case errors.Is(err, mirrors.ErrTooMany):
		return refuse(http.StatusConflict, "mirror.too_many", "The repository keeps as many mirrors as this installation lets it.")
	case errors.Is(err, mirrors.ErrForbidden):
		return refuse(http.StatusForbidden, "mirror.forbidden", "This installation forbids mirrors: its administrator allows them in the Back-office.")
	case errors.Is(err, mirrors.ErrHostRefused):
		return refuse(http.StatusBadRequest, "mirror.host_refused", "This installation doesn't allow mirrors on this host: its administrator lists the hosts it allows.")
	}
	if problem := gitHubFail(err); problem != nil {
		return problem
	}
	return fail(err, kind)
}

// gitHubFail maps the refusals of a GitHub mirror to problems, and answers nil for any other error.
func gitHubFail(err error) error {
	var refused *mirrors.GitHubError
	switch {
	case errors.Is(err, mirrors.ErrNoGitHubApp):
		return refuse(http.StatusBadRequest, "mirror.github_unavailable", "This installation has no GitHub App: add the remote as any Git host's, with a secret.")
	case errors.Is(err, mirrors.ErrGitHubUnauthorized):
		return refuse(http.StatusForbidden, "mirror.github_unauthorized", "GitHub hasn't said who you are there, or its code was used or expired: connect the repository through GitHub again.")
	case errors.Is(err, mirrors.ErrGitHubNotInstalled):
		return refuse(http.StatusBadRequest, "mirror.github_not_installed", "The installation's GitHub App isn't installed on this repository: install it through GitHub.")
	case errors.Is(err, mirrors.ErrGitHubNotAdmin):
		return refuse(http.StatusForbidden, "mirror.github_not_admin", "Your GitHub account doesn't administer this repository: someone who does adds its mirror.")
	case errors.Is(err, mirrors.ErrGitHubInstallationTaken):
		return refuse(http.StatusConflict, "mirror.github_installation_taken", "Another organization mirrors through this installation of the GitHub App.")
	case errors.Is(err, mirrors.ErrGitHubRepositoryTaken):
		return refuse(http.StatusConflict, "mirror.github_repository_taken", "Another repository mirrors to this GitHub repository.")
	case errors.Is(err, mirrors.ErrGitHubFixed):
		return refuse(http.StatusBadRequest, "mirror.github_fixed", "A GitHub mirror's remote and credential are its installation's: delete the mirror and add another.")
	case errors.As(err, &refused):
		return refuse(http.StatusBadGateway, "mirror.github_refused", refused.Message)
	}
	return nil
}

// mirrorMatch is the version of a mirror that If-Match names, mirrors.AnyVersion for *, refusing with 428 a change
// that names none.
func mirrorMatch(header *IfMatchMirror) (int64, error) {
	match, err := ifMatch(header)
	switch {
	case err != nil:
		return 0, err
	case match == 0:
		return 0, refuse(http.StatusPreconditionRequired, "precondition.required", "Name the mirror's ETag in If-Match.")
	case match == code.AnyVersion:
		return mirrors.AnyVersion, nil
	}
	return match, nil
}

// ListMirrors lists the repository's mirrors, or 304 while the caller holds them, after waiting for them to change as
// wait asks.
func (a api) ListMirrors(ctx context.Context, req ListMirrorsRequestObject) (ListMirrorsResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	waits, err := listWait(req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) ([]mirrors.Mirror, error) {
		list, err := a.mirrors.List(ctx, v, repo.OrgID, repo.ID)
		return list, mirrorFail(err, "repository")
	}, func(ctx context.Context) (<-chan []mirrors.Mirror, error) {
		lists, err := a.mirrors.FollowList(ctx, v, repo.OrgID, repo.ID)
		return lists, mirrorFail(err, "repository")
	}, func(list []mirrors.Mirror) (ListMirrorsResponseObject, bool, error) {
		out := ListMirrors200JSONResponse{Body: MirrorList{Mirrors: nonNil(mapAll(list, mirror))}}
		return listAnswer("mirrors", out.Body, req.Params.IfNoneMatch,
			func(etag string) ListMirrorsResponseObject { out.Headers.ETag = etag; return out },
			func(etag string) ListMirrorsResponseObject {
				return ListMirrors304Response{Headers: ListMirrors304ResponseHeaders{ETag: etag}}
			})
	})
}

// CreateMirror adds a mirror to the repository.
func (a api) CreateMirror(ctx context.Context, req CreateMirrorRequestObject) (CreateMirrorResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	in := mirrors.Input{URL: req.Body.Url, GitHubCode: orEmpty(req.Body.GithubCode), Username: orEmpty(req.Body.Username),
		SSHHostKey: orEmpty(req.Body.SshHostKey), CACertificate: orEmpty(req.Body.CaCertificate)}
	if req.Body.Host != nil {
		in.Host = mirrors.Host(*req.Body.Host)
	}
	if req.Body.SecretID != nil {
		in.SecretID = *req.Body.SecretID
	}
	if req.Body.Visibility != nil {
		in.Visibility = mirrors.Visibility(*req.Body.Visibility)
	}
	if req.Body.OnDrift != nil {
		in.OnDrift = mirrors.OnDrift(*req.Body.OnDrift)
	}
	m, err := a.mirrors.Create(ctx, v, repo.OrgID, repo.ID, in)
	if err != nil {
		return nil, mirrorFail(err, "repository")
	}
	return CreateMirror201JSONResponse{Body: mirror(m), Headers: CreateMirror201ResponseHeaders{ETag: mirrorTag(m), Location: mirrorLocation(req.Org, req.Repo, m)}}, nil
}

// GetMirrorConnection answers how the repository would mirror to a remote, with GitHub's page that connects a GitHub
// one, or 304 while the caller holds the answer.
func (a api) GetMirrorConnection(ctx context.Context, req GetMirrorConnectionRequestObject) (GetMirrorConnectionResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	c, err := a.mirrors.Connect(ctx, v, repo.OrgID, repo.ID, req.Params.Url, orEmpty(req.Params.State))
	if err != nil {
		return nil, mirrorFail(err, "repository")
	}
	body := MirrorConnection{Host: MirrorConnectionHost(c.Host), Installed: c.Installed, Repository: optional(c.Repository), ConnectURL: optional(c.ConnectURL)}
	tag, err := bodyTag("mirror connection", body, nil)
	if err != nil {
		return nil, err
	}
	if matches(req.Params.IfNoneMatch, tag) {
		return GetMirrorConnection304Response{Headers: GetMirrorConnection304ResponseHeaders{ETag: tag}}, nil
	}
	return GetMirrorConnection200JSONResponse{Body: body, Headers: GetMirrorConnection200ResponseHeaders{ETag: tag}}, nil
}

// GetMirror answers one of the repository's mirrors, or 304 while the caller holds its version.
func (a api) GetMirror(ctx context.Context, req GetMirrorRequestObject) (GetMirrorResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	m, err := a.mirrors.Get(ctx, v, repo.OrgID, repo.ID, req.Id)
	if err != nil {
		return nil, mirrorFail(err, "mirror")
	}
	tag := mirrorTag(m)
	if matches(req.Params.IfNoneMatch, tag) {
		return GetMirror304Response{Headers: GetMirror304ResponseHeaders{ETag: tag}}, nil
	}
	return GetMirror200JSONResponse{Body: mirror(m), Headers: GetMirror200ResponseHeaders{ETag: tag}}, nil
}

// mirrorPatch is what a merge patch sets of a mirror.
func mirrorPatch(body MirrorPatch) mirrors.Patch {
	return mirrors.Patch{URL: body.Url, Username: body.Username, SecretID: body.SecretID, SSHHostKey: body.SshHostKey, CACertificate: body.CaCertificate,
		Visibility: (*mirrors.Visibility)(body.Visibility), OnDrift: (*mirrors.OnDrift)(body.OnDrift), State: (*mirrors.State)(body.State)}
}

// ChangeMirror changes what the body sets of a mirror.
func (a api) ChangeMirror(ctx context.Context, req ChangeMirrorRequestObject) (ChangeMirrorResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	match, err := mirrorMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	m, err := a.mirrors.Change(ctx, v, repo.OrgID, repo.ID, req.Id, match, mirrorPatch(*req.Body))
	if err != nil {
		return nil, mirrorFail(err, "mirror")
	}
	return ChangeMirror200JSONResponse{Body: mirror(m), Headers: ChangeMirror200ResponseHeaders{ETag: mirrorTag(m)}}, nil
}

// DeleteMirror deletes a mirror, its principal and the grants it holds.
func (a api) DeleteMirror(ctx context.Context, req DeleteMirrorRequestObject) (DeleteMirrorResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	match, err := mirrorMatch(req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	if err := a.mirrors.Delete(ctx, v, repo.OrgID, repo.ID, req.Id, match); err != nil {
		return nil, mirrorFail(err, "mirror")
	}
	return DeleteMirror204Response{}, nil
}

// mirrorPlan is plan as the API shows it.
func mirrorPlan(plan mirrors.AwaitedPlan) MirrorPlan {
	out := MirrorPlan{Changes: make([]MirrorPlanChange, 0, len(plan.Commands))}
	if plan.ID != "" {
		checkedAt := plan.CheckedAt.UTC()
		out.Id, out.CheckedAt = &plan.ID, &checkedAt
	}
	for _, c := range plan.Commands {
		change := MirrorPlanChange{Ref: c.Ref, Action: Move, FromSHA: &c.Old, ToSHA: &c.New}
		switch git.ZeroSHA {
		case c.Old:
			change.Action, change.FromSHA = Create, nil
		case c.New:
			change.Action, change.ToSHA = Delete, nil
		}
		out.Changes = append(out.Changes, change)
	}
	return out
}

// GetMirrorPlan answers what a waiting mirror's first sync would do on its remote, or 304 while the caller holds it.
func (a api) GetMirrorPlan(ctx context.Context, req GetMirrorPlanRequestObject) (GetMirrorPlanResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	plan, err := a.mirrors.Plan(ctx, v, repo.OrgID, repo.ID, req.Id)
	if err != nil {
		return nil, mirrorFail(err, "mirror")
	}
	tag := `"none"`
	if plan.ID != "" {
		tag = `"` + plan.ID + "-" + strconv.FormatInt(plan.CheckedAt.UnixMicro(), 10) + `"`
	}
	if matches(req.Params.IfNoneMatch, tag) {
		return GetMirrorPlan304Response{Headers: GetMirrorPlan304ResponseHeaders{ETag: tag}}, nil
	}
	return GetMirrorPlan200JSONResponse{Body: mirrorPlan(plan), Headers: GetMirrorPlan200ResponseHeaders{ETag: tag}}, nil
}

// SyncMirror makes a mirror due a sync at once, confirming the plan a waiting one waits on.
func (a api) SyncMirror(ctx context.Context, req SyncMirrorRequestObject) (SyncMirrorResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	planID := ""
	if req.Body != nil {
		planID = orEmpty(req.Body.PlanID)
	}
	m, err := a.mirrors.Sync(ctx, v, repo.OrgID, repo.ID, req.Id, planID)
	if err != nil {
		return nil, mirrorFail(err, "mirror")
	}
	return SyncMirror202JSONResponse{Body: mirror(m), Headers: SyncMirror202ResponseHeaders{ETag: mirrorTag(m), Location: mirrorLocation(req.Org, req.Repo, m)}}, nil
}

// mirrorPastSync is p as the API shows it.
func mirrorPastSync(p mirrors.PastSync) MirrorPastSync {
	out := MirrorPastSync{Id: p.ID, Trigger: MirrorPastSyncTrigger(p.Trigger), StartedAt: p.StartedAt.UTC(), FinishedAt: p.FinishedAt.UTC(),
		Result: MirrorPastSyncResult(p.Result), CreatedCount: p.CreatedCount, MovedCount: p.MovedCount, DeletedCount: p.DeletedCount}
	if p.Reason != "" {
		out.Reason = &p.Reason
	}
	out.Drift = mapAll(p.Drift, func(d mirrors.Drift) MirrorDrift {
		drift := MirrorDrift{Ref: d.Ref}
		if d.Expected != git.ZeroSHA {
			drift.ExpectedSHA = &d.Expected
		}
		if d.Found != git.ZeroSHA {
			drift.FoundSHA = &d.Found
		}
		return drift
	})
	return out
}

// ListMirrorSyncs lists a page of a mirror's history, and links the next; 304 while the caller holds it.
func (a api) ListMirrorSyncs(ctx context.Context, req ListMirrorSyncsRequestObject) (ListMirrorSyncsResponseObject, error) {
	v, err := viewer(ctx)
	if err != nil {
		return nil, err
	}
	repo, _, err := a.repo(ctx, v, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	var before mirrors.SyncCursor
	if req.Params.Cursor != nil {
		if before.FinishedAt, before.ID, err = pageCursor(*req.Params.Cursor); err != nil {
			return nil, err
		}
	}
	limit := 0
	if req.Params.Limit != nil {
		limit = *req.Params.Limit
	}
	page, err := a.mirrors.Syncs(ctx, v, repo.OrgID, repo.ID, req.Id, before, limit)
	if err != nil {
		return nil, mirrorFail(err, "mirror")
	}
	out := ListMirrorSyncs200JSONResponse{}
	out.Body.Syncs = mapAll(page.Syncs, mirrorPastSync)
	if page.Next != (mirrors.SyncCursor{}) {
		next := url.Values{"cursor": {strconv.FormatInt(page.Next.FinishedAt.UnixMicro(), 10) + "." + page.Next.ID.String()}}
		if req.Params.Limit != nil {
			next.Set("limit", strconv.Itoa(*req.Params.Limit))
		}
		link := `<?` + next.Encode() + `>; rel="next"`
		out.Headers.Link = &link
	}
	answer, _, err := listAnswer("mirror-syncs", out.Body, req.Params.IfNoneMatch,
		func(etag string) ListMirrorSyncsResponseObject { out.Headers.ETag = etag; return out },
		func(etag string) ListMirrorSyncsResponseObject {
			return ListMirrorSyncs304Response{Headers: ListMirrorSyncs304ResponseHeaders{ETag: etag}}
		})
	return answer, err
}
