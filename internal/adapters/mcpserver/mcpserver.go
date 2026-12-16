// Package mcpserver serves Cobranch to Model Context Protocol clients, such as Claude: tools that do what the REST API
// does, and the Back-office's tools what the Admin API does, for the caller whose credential each request carries. It
// is a client of those APIs and holds nothing of its own: every tool call becomes requests to its API with the
// caller's own credential, so that API's checks decide what a caller may do, and a tool's result is its answer.
package mcpserver

import (
	_ "embed"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/url"
	"sync"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"cobranch.dev/internal/adapters/adminapi"
	"cobranch.dev/internal/adapters/rest"
)

// name is what the server calls itself to its clients.
const name = "cobranch"

// iconPNG is Cobranch's small mark, the favicon, at 128 pixels square in its light colours: the icon clients such as
// Claude show for the server. Claude takes only an inline PNG or JPEG of 64 to 128 pixels and under 10 KB, and fetches
// no URL.
//
//go:embed icon.png
var iconPNG []byte

// icons are the icons the server shows its clients: iconPNG, as a data: URL.
var icons = []mcp.Icon{{
	Source:   "data:image/png;base64," + base64.StdEncoding.EncodeToString(iconPNG),
	MIMEType: "image/png",
	Sizes:    []string{"128x128"},
}}

// NewHandler serves the Model Context Protocol over HTTP for a server built as version: every tool of Tools, each
// calling the REST API at restURL through client with the request's own bearer credential, which it checks first,
// and the events extension's methods, which poll its events read the same way (serveEvents),
// and with adminURL, where the server reaches the Admin server, the Back-office's tools, which call the Admin API
// with it; nil without one. gitURL is where Git clients reach the Git server, which the server's instructions name;
// nil without one. With oauth, the server publishes its protected resource metadata and its 401 points there. The
// handler keeps no session: any replica answers any request.
func NewHandler(version string, restURL, adminURL, gitURL *url.URL, oauth OAuth, client *http.Client) (http.Handler, error) {
	tools, err := restTools()
	if err != nil {
		return nil, err
	}
	api := caller{baseURL: restURL.JoinPath("v1"), client: client}
	// The server sends no log messages, so beside the tools, which the SDK declares, it declares the events extension
	// alone, not the logging the SDK declares by default, which the protocol has deprecated.
	capabilities := &mcp.ServerCapabilities{}
	capabilities.AddExtension(eventsExtension, nil)
	server := mcp.NewServer(&mcp.Implementation{Name: name, Title: "Cobranch", Version: version, Icons: icons},
		&mcp.ServerOptions{Instructions: instructions(gitURL), Capabilities: capabilities})
	for _, bound := range tools {
		server.AddTool(bound.describe(), bound.handler(api))
	}
	spec, err := contract()
	if err != nil {
		return nil, fmt.Errorf("reading the REST API's contract: %w", err)
	}
	if err := serveEvents(server, spec, api); err != nil {
		return nil, err
	}
	if adminURL != nil {
		admin, err := boundAdminTools()
		if err != nil {
			return nil, err
		}
		adminAPI := caller{baseURL: adminURL.JoinPath(adminapi.BaseURL), client: client}
		for _, bound := range admin {
			server.AddTool(bound.describe(), bound.handler(adminAPI))
		}
	}
	served := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true, JSONResponse: true})
	mux := http.NewServeMux()
	if oauth.offered() {
		mux.HandleFunc("GET "+metadataPath, oauth.serveMetadata)
	}
	mux.Handle("/", authenticate(api, oauth, checkEventNames(served)))
	return mux, nil
}

// contract is the REST API's contract, read once: reading it takes a moment, and two readers at a time get in each
// other's way.
var contract = sync.OnceValues(rest.GetSpec)

// adminContract is the Admin API's contract, read once, as contract is.
var adminContract = sync.OnceValues(adminapi.GetSpec)

// restTools are Tools bound to the REST API's contract, bound once: binding reads every operation's schemas out of
// the contract, which takes a moment and much memory, and every handler serves the same tools.
var restTools = sync.OnceValues(func() ([]boundTool, error) {
	return bindAll(contract, Tools())
})

// boundAdminTools are adminTools bound to the Admin API's contract, bound once, as restTools are.
var boundAdminTools = sync.OnceValues(func() ([]boundTool, error) {
	return bindAll(adminContract, adminTools)
})

// bindAll binds each of tools to the contract that spec reads.
func bindAll(spec func() (*openapi3.T, error), tools []Tool) ([]boundTool, error) {
	read, err := spec()
	if err != nil {
		return nil, fmt.Errorf("reading the contract: %w", err)
	}
	bound := make([]boundTool, 0, len(tools))
	for _, t := range tools {
		b, err := bind(read, t)
		if err != nil {
			return nil, fmt.Errorf("building tool %s: %w", t.Name, err)
		}
		bound = append(bound, b)
	}
	return bound, nil
}

// instructions tell a client how to work in Cobranch with the server's tools: above all, that code is written with
// Git, at gitURL when the installation has a Git server, and never through a tool.
func instructions(gitURL *url.URL) string {
	text := "Cobranch is a development platform: organizations hold Git repositories, and work happens on branches that merge into main. " +
		"These tools do what Cobranch's REST API does, and the admin_* tools what its Admin API does, as the credential you connected with, and answer what the API answers. " +
		"Most tools take org and repo, an organization's and a repository's slugs: list_organizations and list_repositories find them. " +
		"A refused call answers the API's problem, whose code names what went wrong. " +
		"Write code with Git, not with these tools: no tool changes a file or makes a commit. Clone the repository, commit, and push a branch."
	if gitURL != nil {
		text += fmt.Sprintf(" To clone, fetch or push, call create_git_credential for the repository, with access write to push: it answers the repository's Git URL, under %s, "+
			"with a username and a password for Git over HTTPS that work for an hour at most. Ask for another once Git refuses it.", gitURL)
	}
	return text
}
