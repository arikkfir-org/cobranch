package main

import (
	"context"
	"fmt"
	"io"
	"log/slog"
	"net/http"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"cobranch.dev/internal/adapters/mcpserver"
	"cobranch.dev/internal/adapters/server"
	"cobranch.dev/internal/system/buildinfo"
	"cobranch.dev/internal/system/config"
	"cobranch.dev/internal/system/telemetry"
)

// runMCPServer serves Cobranch to Model Context Protocol clients until ctx ends, at every path but the health
// endpoints. It is a client of the REST API and the Admin API, which it calls with each caller's own credential, and
// holds no database and no secret: it is ready as soon as it listens.
func runMCPServer(ctx context.Context, lookup config.Lookup, logs io.Writer) error {
	version := buildinfo.Version()
	flush, err := telemetry.Setup(ctx, lookup, logs, "mcp-server", version)
	if err != nil {
		return fmt.Errorf("setting up telemetry: %w", err)
	}
	defer flushTelemetry(ctx, flush)
	cfg, err := config.LoadMCPServer(lookup)
	if err != nil {
		return fmt.Errorf("configuring: %w", err)
	}
	client := &http.Client{Timeout: restTimeout, Transport: otelhttp.NewTransport(http.DefaultTransport)}
	api, err := mcpserver.NewHandler(version, cfg.REST.URL, cfg.Admin.URL, cfg.Git.URL, mcpserver.OAuth{Resource: cfg.Public.URL, AuthServer: cfg.Auth.URL}, client)
	if err != nil {
		return fmt.Errorf("building the tools: %w", err)
	}
	ln, err := server.Listen(ctx, cfg.HTTPAddr)
	if err != nil {
		return fmt.Errorf("listening: %w", err)
	}
	slog.InfoContext(ctx, "Starting the MCP server", "restURL", cfg.REST.String(), "oauth", cfg.Public.URL != nil && cfg.Auth.URL != nil, "adminTools", cfg.Admin.URL != nil)
	if err := server.Serve(ctx, ln, server.Handler("/", api, nil), cfg.ShutdownTimeout); err != nil {
		return fmt.Errorf("serving: %w", err)
	}
	return nil
}
