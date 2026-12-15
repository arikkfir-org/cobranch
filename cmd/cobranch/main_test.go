package main

import (
	"bytes"
	"context"
	"testing"

	"cobranch.dev/internal/services/git"
	"cobranch.dev/internal/system/buildinfo"
)

func TestRun(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		wantCode   int
		wantStdout string
		env        map[string]string
		wantStderr string
	}{
		{name: "version", args: []string{"version"}, wantCode: 0, wantStdout: buildinfo.Version() + "\n"},
		{name: "no subcommand", args: nil, wantCode: 2, wantStderr: usage + "\n"},
		{name: "unknown subcommand", args: []string{"serve"}, wantCode: 2, wantStderr: usage + "\n"},
		{name: "REST server stopping in no time", args: []string{"rest-server"}, env: map[string]string{"COBRANCH_SHUTDOWN_TIMEOUT": "soon"}, wantCode: 1,
			wantStderr: "cobranch rest-server: configuring: reading the server's configuration from the COBRANCH_ variables: envconfig.Process: assigning COBRANCH_SHUTDOWN_TIMEOUT to ShutdownTimeout: converting 'soon' to type time.Duration. details: time: invalid duration \"soon\"\n"},
		{name: "GraphQL server stopping in no time", args: []string{"graphql-server"}, env: map[string]string{"COBRANCH_SHUTDOWN_TIMEOUT": "soon"}, wantCode: 1,
			wantStderr: "cobranch graphql-server: configuring: reading the server's configuration from the COBRANCH_ variables: envconfig.Process: assigning COBRANCH_SHUTDOWN_TIMEOUT to ShutdownTimeout: converting 'soon' to type time.Duration. details: time: invalid duration \"soon\"\n"},
		{name: "Admin server stopping in no time", args: []string{"admin-server"}, env: map[string]string{"COBRANCH_SHUTDOWN_TIMEOUT": "soon"}, wantCode: 1,
			wantStderr: "cobranch admin-server: configuring: reading the server's configuration from the COBRANCH_ variables: envconfig.Process: assigning COBRANCH_SHUTDOWN_TIMEOUT to ShutdownTimeout: converting 'soon' to type time.Duration. details: time: invalid duration \"soon\"\n"},
		{
			name:       "migrate with a database URL that isn't one",
			args:       []string{"migrate"},
			env:        map[string]string{"COBRANCH_DATABASE_URL": "postgres://cobranch:secret@db:port/cobranch"},
			wantCode:   1,
			wantStderr: "cobranch migrate: connecting to the database: parsing the database's connection settings: they are not a valid URL or keyword list\n",
		},
		{name: "Git server stopping in no time", args: []string{"git-server"}, env: map[string]string{"COBRANCH_SHUTDOWN_TIMEOUT": "soon"}, wantCode: 1,
			wantStderr: "cobranch git-server: configuring: reading git-server's configuration from the COBRANCH_ variables: envconfig.Process: assigning COBRANCH_SHUTDOWN_TIMEOUT to ShutdownTimeout: converting 'soon' to type time.Duration. details: time: invalid duration \"soon\"\n"},
		{name: "agent without its task", args: []string{"agent"}, env: map[string]string{"COBRANCH_MODEL": "test-model"}, wantCode: 1,
			wantStderr: "cobranch agent: configuring: the agent takes COBRANCH_MODEL_KEY_FILE, COBRANCH_MODEL_PROVIDER, COBRANCH_REST_URL, COBRANCH_TOKEN_FILE\n"},
		{name: "model proxy without a key", args: []string{"model-proxy"}, env: map[string]string{"COBRANCH_MODEL_PROVIDER": "anthropic",
			"COBRANCH_MODEL": "test-model", "COBRANCH_MODEL_KEY_FILE": "/nonexistent/key", "COBRANCH_REST_URL": "http://127.0.0.1:1",
			"COBRANCH_TOKEN_FILE": "/nonexistent/token"}, wantCode: 1,
			wantStderr: "cobranch model-proxy: reading the provider's key: open /nonexistent/key: no such file or directory\n"},
		{name: "MCP server with no REST API to call", args: []string{"mcp-server"}, wantCode: 1,
			wantStderr: "cobranch mcp-server: configuring: reading the MCP server's configuration from the COBRANCH_ variables: required key REST_URL missing value\n"},
		{name: "push worker polling at no interval", args: []string{"push-worker"}, env: map[string]string{"COBRANCH_PUSH_POLL_INTERVAL": "often"}, wantCode: 1,
			wantStderr: "cobranch push-worker: configuring: reading push-worker's configuration from the COBRANCH_ variables: envconfig.Process: assigning COBRANCH_PUSH_POLL_INTERVAL to PollInterval: converting 'often' to type time.Duration. details: time: invalid duration \"often\"\n"},
		{name: "backup with nowhere to go", args: []string{"backup"}, wantCode: 1,
			wantStderr: "cobranch backup: configuring: reading the backup job's configuration from the COBRANCH_ variables: required key BACKUP_URL missing value\n"},
		{name: "a hook outside a push", args: []string{"git-hook"}, wantCode: 1, wantStderr: git.MessageNotRecorded + "\n"},
		{name: "extra arguments", args: []string{"version", "now"}, wantCode: 2, wantStderr: usage + "\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			var stdout, stderr bytes.Buffer
			if got := run(context.Background(), tt.args, &stdout, &stderr); got != tt.wantCode {
				t.Errorf("run(%q) = %d, want %d", tt.args, got, tt.wantCode)
			}
			if stdout.String() != tt.wantStdout {
				t.Errorf("run(%q) stdout = %q, want %q", tt.args, stdout.String(), tt.wantStdout)
			}
			if stderr.String() != tt.wantStderr {
				t.Errorf("run(%q) stderr = %q, want %q", tt.args, stderr.String(), tt.wantStderr)
			}
		})
	}
}

// TestRunInDeliveryPods runs the subcommands of a delivery's pod without what they need, which each says.
func TestRunInDeliveryPods(t *testing.T) {
	tests := []struct {
		name       string
		args       []string
		env        map[string]string
		wantCode   int
		wantStderr string
	}{
		{name: "terraform without its run", args: []string{"terraform"}, wantCode: 1,
			wantStderr: "cobranch terraform: configuring: reading terraform's configuration from the COBRANCH_ variables: required key TERRAFORM missing value\n"},
		{name: "terraform with a run that isn't one", args: []string{"terraform"}, env: map[string]string{"COBRANCH_TERRAFORM": "plan it",
			"COBRANCH_TERRAFORM_REPORT_URL": "http://127.0.0.1:1", "COBRANCH_TOKEN": "cbd_token"}, wantCode: 1,
			wantStderr: "cobranch terraform: configuring: reading COBRANCH_TERRAFORM, the run: invalid character 'p' looking for beginning of value\n"},
		{name: "terraform with nothing to do", args: []string{"terraform"}, env: map[string]string{"COBRANCH_TERRAFORM": `{"action":"import","command":"terraform","workspace":"default"}`,
			"COBRANCH_TERRAFORM_REPORT_URL": "http://127.0.0.1:1", "COBRANCH_TOKEN": "cbd_token"}, wantCode: 1,
			wantStderr: "cobranch terraform: running: \"import\" is not something a Terraform run does\n"},
		{name: "install into a directory that isn't there", args: []string{"install"}, env: map[string]string{"COBRANCH_TOOLS_DIR": "/nonexistent/tools"},
			wantCode: 1, wantStderr: "cobranch install: creating /nonexistent/tools/cobranch: open /nonexistent/tools/cobranch: no such file or directory\n"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			for k, v := range tt.env {
				t.Setenv(k, v)
			}
			var stdout, stderr bytes.Buffer
			if got := run(context.Background(), tt.args, &stdout, &stderr); got != tt.wantCode {
				t.Errorf("run(%q) = %d, want %d", tt.args, got, tt.wantCode)
			}
			if stderr.String() != tt.wantStderr {
				t.Errorf("run(%q) stderr = %q, want %q", tt.args, stderr.String(), tt.wantStderr)
			}
		})
	}
}
