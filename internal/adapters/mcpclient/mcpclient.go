// Package mcpclient calls Cobranch's MCP server as an agent's harness does, as its task's own token. It implements the
// harness's ToolServer port.
package mcpclient

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"cobranch.dev/internal/adapters/restclient"
	"cobranch.dev/internal/services/harness"
)

// Server is the MCP server at an address, which keeps no session: each use of it connects anew, so that none outlives
// the token it began with or a server that went.
type Server struct {
	client    *mcp.Client
	transport *mcp.StreamableClientTransport
}

var _ harness.ToolServer = (*Server)(nil)

// New returns the Server at url, called as version of an agent with the token in tokenFile through client, which
// retries what a retry may get past.
func New(url, tokenFile, version string, client *http.Client) *Server {
	return &Server{
		client: mcp.NewClient(&mcp.Implementation{Name: "cobranch-agent", Version: version}, &mcp.ClientOptions{Capabilities: &mcp.ClientCapabilities{}}),
		transport: &mcp.StreamableClientTransport{Endpoint: url, HTTPClient: restclient.TaskClient(tokenFile, client), MaxRetries: -1,
			DisableStandaloneSSE: true},
	}
}

// ServerTools lists the tools the server offers, every page of them (harness.ToolServer).
func (s *Server) ServerTools(ctx context.Context) ([]harness.ServerTool, error) {
	session, err := s.connect(ctx)
	if err != nil {
		return nil, err
	}
	defer func() { _ = session.Close() }() // the server keeps nothing to end
	var out []harness.ServerTool
	for t, err := range session.Tools(ctx, nil) {
		if err != nil {
			return nil, fmt.Errorf("listing the MCP server's tools: %w", err)
		}
		described, err := serverTool(t)
		if err != nil {
			return nil, err
		}
		out = append(out, described)
	}
	return out, nil
}

// serverTool is t as the harness reads it.
func serverTool(t *mcp.Tool) (harness.ServerTool, error) {
	parameters, err := json.Marshal(t.InputSchema)
	if err != nil {
		return harness.ServerTool{}, fmt.Errorf("reading what tool %s takes: %w", t.Name, err)
	}
	out := harness.ServerTool{Spec: harness.Spec{Name: t.Name, Description: t.Description, Parameters: parameters}}
	if a := t.Annotations; a != nil {
		out.ReadOnly, out.Repeatable = a.ReadOnlyHint, a.IdempotentHint
	}
	return out, nil
}

// CallTool calls t with input and answers what the server answers, as text (harness.ToolServer). A call that would act
// twice is sent once.
func (s *Server) CallTool(ctx context.Context, t harness.ServerTool, input json.RawMessage) (string, error) {
	session, err := s.connect(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = session.Close() }() // the server keeps nothing to end
	if !t.ReadOnly && !t.Repeatable {
		ctx = restclient.Once(ctx)
	}
	res, err := session.CallTool(ctx, &mcp.CallToolParams{Name: t.Name, Arguments: input})
	if err != nil {
		return "", fmt.Errorf("%w: %w", harness.ErrNoAnswer, err)
	}
	answer := text(res)
	if res.IsError {
		return "", errors.New(answer)
	}
	return answer, nil
}

// connect opens a session with the server.
func (s *Server) connect(ctx context.Context) (*mcp.ClientSession, error) {
	session, err := s.client.Connect(ctx, s.transport, nil)
	if err != nil {
		return nil, fmt.Errorf("connecting to the MCP server at %s: %w", s.transport.Endpoint, err)
	}
	return session, nil
}

// text is what res holds that a model reads as text. An image's bytes, which the server writes as text beside it, are
// left out: nothing in the task shows them to the model.
func text(res *mcp.CallToolResult) string {
	parts := make([]string, 0, len(res.Content))
	for _, c := range res.Content {
		switch c := c.(type) {
		case *mcp.ImageContent:
			return fmt.Sprintf("An image, %s, of %d bytes, which this tool can't show you.", c.MIMEType, len(c.Data))
		case *mcp.TextContent:
			parts = append(parts, c.Text)
		}
	}
	return strings.Join(parts, "\n\n")
}
