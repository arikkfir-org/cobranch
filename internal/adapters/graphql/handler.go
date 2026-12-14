// Package graphql serves Cobranch's GraphQL API, the Console's surface, through the executor gqlgen generates from
// api/graphql/ (generated.go).
package graphql

import (
	"context"
	"net/http"
	"time"

	"github.com/99designs/gqlgen/graphql/handler"
	"github.com/99designs/gqlgen/graphql/handler/extension"
	"github.com/99designs/gqlgen/graphql/handler/transport"
	"github.com/coder/websocket"

	"cobranch.dev/internal/adapters/server"
)

// maxSubscription is how long a WebSocket stays open: its client connects again, and its credential is checked again
// then, so a revoked session follows nothing for longer.
const maxSubscription = time.Hour

// NewHandler serves queries over GET and POST, for a server built as version, with sessions for the viewer's,
// organizations and repositories for theirs, code for the repositories' branches and commits, issues for the
// organizations' issues, chats for the branches' chats, agents for the organizations' agents and tasks, secrets for
// their secrets, mirrors for the repositories' mirrors, publication for their publication checks, artifacts for the repositories' artifacts, and overview for the organizations' figures. Subscriptions
// run over WebSocket (graphql-transport-ws), for the API's own pages, from origin pages, and for clients that send no
// Origin; each closes after an hour. A mutation runs over POST and WebSocket alone: GET's
// transport refuses it, so a cross-site navigation changes nothing, and a page from another origin opens no WebSocket.
// It times each root field of a query or a mutation. A caller with no credential reads the fields marked for visitors
// alone, as a visitor, and so does a signed-in caller who holds nothing of their own where they read (admit), and one
// who asks for a preview (server.PreviewHeader), as its preview's; every answer varies by it.
func NewHandler(version, pages string, sessions Sessions, organizations Organizations, repositories Repositories, code Code, issues Issues, chats Chats,
	agents Agents, secrets Secrets, mirrors Mirrors, publication Publication, artifacts Artifacts, overview Overview, opts ...Option,
) http.Handler {
	var o options
	for _, opt := range opts {
		opt(&o)
	}
	resolver := &Resolver{Version: version, Sessions: sessions, Orgs: organizations, Repos: repositories,
		Code: code, IssueService: issues, Chats: chats, Agents: agents, Secrets: secrets, Mirrors: mirrors, Publication: publication, Artifacts: artifacts, Overview: overview, Webhooks: o.webhooks,
		Reviewers: o.reviewers}
	srv := handler.New(NewExecutableSchema(Config{Resolvers: resolver}))
	srv.AddTransport(transport.GET{})
	srv.AddTransport(transport.POST{})
	var origins []string
	if pages != "" {
		origins = []string{pages}
	}
	srv.AddTransport(transport.Websocket{
		Implementation:        transport.CoderWebsocketImplementation{AcceptOptions: websocket.AcceptOptions{OriginPatterns: origins}},
		KeepAlivePingInterval: 30 * time.Second,
		PingPongInterval:      30 * time.Second,
		MissingPongOk:         true,
	})
	srv.Use(extension.Introspection{})
	srv.Use(newFieldTimer(o.meter))
	srv.AroundOperations(withDecisions)
	srv.AroundFields(resolver.admit)
	preview := previewOf(organizations, repositories)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Add("Vary", server.PreviewHeader)
		ctx := asksPreview(r.Context(), r.Header.Get(server.PreviewHeader), preview)
		if r.Header.Get("Upgrade") != "" {
			var cancel context.CancelFunc
			ctx, cancel = context.WithTimeout(ctx, maxSubscription)
			defer cancel()
		}
		srv.ServeHTTP(w, r.WithContext(ctx))
	})
}
