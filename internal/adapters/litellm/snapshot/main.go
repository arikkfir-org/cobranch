// Command snapshot writes the model catalog snapshot a release carries to its standard output: LiteLLM's file at the
// commit its argument names, trimmed to what the catalog reads, with that commit and the time it ran. refresh.sh runs
// it at main's newest commit and writes the snapshot to ../bundled.json.
package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"time"

	"cobranch.dev/internal/adapters/litellm"
)

// fileURL is LiteLLM's file at a commit.
const fileURL = "https://raw.githubusercontent.com/BerriAI/litellm/%s/model_prices_and_context_window.json"

// commitSHA is a full commit SHA.
var commitSHA = regexp.MustCompile(`^[0-9a-f]{40}$`)

func main() {
	if len(os.Args) != 2 || !commitSHA.MatchString(os.Args[1]) {
		_, _ = fmt.Fprintln(os.Stderr, "usage: snapshot <LiteLLM commit SHA>") // stderr is all there is to tell
		os.Exit(2)
	}
	if err := write(context.Background(), os.Args[1], os.Stdout); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, err) // stderr is all there is to tell
		os.Exit(1)
	}
}

// write writes the snapshot of LiteLLM's file at commit to out.
func write(ctx context.Context, commit string, out io.Writer) error {
	takenAt := time.Now().UTC().Truncate(time.Second)
	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, fmt.Sprintf(fileURL, commit), nil)
	if err != nil {
		return fmt.Errorf("asking for LiteLLM's file at %s: %w", commit, err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("fetching LiteLLM's file at %s: %w", commit, err)
	}
	defer func() { _ = resp.Body.Close() }() // read whole: nothing to tell
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("fetching LiteLLM's file at %s: %s", commit, resp.Status)
	}
	file, err := io.ReadAll(io.LimitReader(resp.Body, litellm.MaxFileSize))
	if err != nil {
		return fmt.Errorf("reading LiteLLM's file at %s: %w", commit, err)
	}
	trimmed, err := litellm.Trim(file)
	if err != nil {
		return fmt.Errorf("trimming LiteLLM's file at %s: %w", commit, err)
	}
	snapshot, err := json.MarshalIndent(litellm.SnapshotFile{LiteLLMCommit: commit, TakenAt: takenAt, Models: trimmed}, "", "  ")
	if err != nil {
		return fmt.Errorf("writing the snapshot: %w", err)
	}
	if _, err := fmt.Fprintf(out, "%s\n", snapshot); err != nil {
		return fmt.Errorf("writing the snapshot: %w", err)
	}
	return nil
}
