package auth

import (
	"context"

	"github.com/google/uuid"
)

type (
	viewerKey  struct{}
	tokenKey   struct{}
	visitorKey struct{}
	previewKey struct{}
)

// AsVisitor returns ctx for a request that reads as a visitor: its caller, signed in or not, holds nothing of their own
// in the organization it reads, and reads there only what Anonymous may. The layers under the services hold it to that
// too: the database's work in an organization then reads public rows alone and writes nothing. Whoever answers the
// request sets it, once it knows the caller holds nothing of their own there; nothing takes it back.
func AsVisitor(ctx context.Context) context.Context {
	return context.WithValue(ctx, visitorKey{}, true)
}

// Visiting reports whether the request ctx belongs to reads as a visitor (AsVisitor).
func Visiting(ctx context.Context) bool {
	visiting, _ := ctx.Value(visitorKey{}).(bool)
	return visiting
}

// Preview is what a preview as a visitor reads as public besides what is: the organization OrgID, or with a non-zero
// RepoID one repository of it, as turning it public would make it, for someone who may.
type Preview struct {
	OrgID, RepoID uuid.UUID
}

// String names the previewed scope, for errors.
func (p Preview) String() string {
	if p.RepoID != uuid.Nil {
		return "repository " + p.RepoID.String()
	}
	return "organization " + p.OrgID.String()
}

// Previewing returns ctx for a request that reads as a visitor (AsVisitor) and reads p's scope as public too: the
// layers under the services read it as they will once it is, the authorizer's checks included, and nothing else
// changes. Whoever answers the request sets it, once it knows the caller may turn that scope public; nothing takes it
// back.
func Previewing(ctx context.Context, p Preview) context.Context {
	return context.WithValue(AsVisitor(ctx), previewKey{}, p)
}

// PreviewOf answers what the request ctx belongs to previews (Previewing), and whether it previews anything.
func PreviewOf(ctx context.Context) (Preview, bool) {
	p, ok := ctx.Value(previewKey{}).(Preview)
	return p, ok && p.OrgID != uuid.Nil
}

// WithViewer returns ctx with who the request's credential resolved to; the servers' middleware sets it.
func WithViewer(ctx context.Context, a Authentication) context.Context {
	return context.WithValue(ctx, viewerKey{}, a)
}

// Viewer returns who the request ctx belongs to resolved to, and whether it resolved to anyone: without a credential,
// the request is Anonymous's.
func Viewer(ctx context.Context) (Authentication, bool) {
	a, ok := ctx.Value(viewerKey{}).(Authentication)
	return a, ok
}

// WithToken returns ctx with the token the request's credential carried, a session's, a personal token or an API
// key's secret; the servers' middleware sets it beside the viewer, so that a call another workload answers for the
// viewer, such as the Git server's internal call, sends it on and that workload decides for itself what the viewer
// may read.
func WithToken(ctx context.Context, token string) context.Context {
	return context.WithValue(ctx, tokenKey{}, token)
}

// Token returns the token the request ctx belongs to carried, and whether it carried one: without a credential, the
// request is Anonymous's.
func Token(ctx context.Context) (string, bool) {
	token, ok := ctx.Value(tokenKey{}).(string)
	return token, ok && token != ""
}

// WorkingTask answers the task the request ctx belongs to works, when its credential is a task token of the principal
// principalID names, an agent's: what the agent does through it, it does for that task. Any other credential answers
// false.
func WorkingTask(ctx context.Context, principalID uuid.UUID) (uuid.UUID, bool) {
	task, ok := TaskOf(ctx, principalID)
	return task.ID, ok
}

// TaskOf answers what the request ctx belongs to acts for, its task and the task's assigner, when its credential is
// a task token of the principal principalID names, an agent's. Any other credential answers false.
func TaskOf(ctx context.Context, principalID uuid.UUID) (TaskGrant, bool) {
	a, ok := Viewer(ctx)
	if !ok || a.Credential.Kind != CredentialTaskToken || a.User.ID != principalID {
		return TaskGrant{}, false
	}
	return a.Credential.Task, true
}

// PrivateFor answers whose private records the request ctx reads for principalID: principalID's own, or, under the
// token of a task asked in its assigner's private conversation, that assigner's, for whom the task works there.
func PrivateFor(ctx context.Context, principalID uuid.UUID) uuid.UUID {
	if g, ok := TaskOf(ctx, principalID); ok && g.Private {
		return g.AssignerID
	}
	return principalID
}
