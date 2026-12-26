package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"

	"go.opentelemetry.io/contrib/instrumentation/net/http/otelhttp"

	"cobranch.dev/internal/adapters/mcpclient"
	"cobranch.dev/internal/adapters/models"
	"cobranch.dev/internal/adapters/restclient"
	"cobranch.dev/internal/adapters/workspace"
	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/harness"
	"cobranch.dev/internal/services/reviewer"
	"cobranch.dev/internal/system/buildinfo"
	"cobranch.dev/internal/system/config"
	"cobranch.dev/internal/system/telemetry"
)

// restTimeout bounds a call of the REST API or the MCP server; a model's turn may take minutes, so a provider's calls end
// only with ctx.
const restTimeout = time.Minute

// runAgent works the task its token names until the task ends: the harness in the task's pod, which the controller
// starts, fitted to review tasks. It exits cleanly once the task ends or Cobranch refuses its token, and fails on what a restart may get past,
// for the controller to start the pod again.
func runAgent(ctx context.Context, lookup config.Lookup, logs io.Writer) error {
	flush, err := telemetry.Setup(ctx, lookup, logs, "agent", buildinfo.Version())
	if err != nil {
		return fmt.Errorf("setting up telemetry: %w", err)
	}
	defer flushTelemetry(ctx, flush)
	cfg, err := config.LoadAgent(lookup)
	if err != nil {
		return fmt.Errorf("configuring: %w", err)
	}
	model, err := agentModel(cfg)
	if err != nil {
		return err
	}
	client := &http.Client{Timeout: restTimeout, Transport: otelhttp.NewTransport(http.DefaultTransport)}
	api, err := restclient.New(cfg.REST.String(), cfg.TokenFile, client)
	if err != nil {
		return fmt.Errorf("configuring: %w", err)
	}
	ws, err := workspace.New(cfg.Workspace, cfg.ShellTimeout)
	if err != nil {
		return fmt.Errorf("preparing the workspace: %w", err)
	}
	defer func() { _ = ws.Close() }() // only reads the directory's handle
	ws.WithGit(workspace.Git{URL: cfg.GitURL, TokenFile: cfg.TokenFile})
	h := harness.New(api, model, cfg.MaxTurns, ws.Tools()...).WithCheckout(ws).Handle(agents.KindReview, reviewer.New(api)).
		Handle(agents.KindJob, harness.JobRun{})
	if cfg.MCPURL != "" {
		h.WithToolServer(mcpclient.New(cfg.MCPURL, cfg.TokenFile, buildinfo.Version(), client))
	}
	if err := h.Run(ctx); err != nil {
		return fmt.Errorf("working the task: %w", err)
	}
	return nil
}

// agentModel is the agent's model, with its provider's key from its file, or through the proxy at its URL, which adds
// the key, without one.
func agentModel(cfg config.Agent) (harness.Model, error) {
	var key []byte
	if cfg.ModelKeyFile != "" {
		var err error
		if key, err = os.ReadFile(cfg.ModelKeyFile); err != nil {
			return nil, fmt.Errorf("reading the provider's key: %w", err)
		}
	}
	var url string
	if cfg.ModelURL.URL != nil {
		url = cfg.ModelURL.String()
	}
	model, err := models.New(models.Settings{Provider: cfg.ModelProvider, Model: cfg.Model, Key: strings.TrimSpace(string(key)), URL: url,
		MaxTokens: cfg.ModelMaxTokens})
	if err != nil {
		return nil, fmt.Errorf("configuring the model: %w", err)
	}
	return model, nil
}
