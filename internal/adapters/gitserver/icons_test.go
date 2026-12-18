package gitserver_test

import (
	"context"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"cobranch.dev/internal/adapters/gitserver"
	"cobranch.dev/internal/adapters/markdown"
	"cobranch.dev/internal/adapters/postgres"
	"cobranch.dev/internal/services/code"
)

// TestRepositoryIcons checks that a Git server works out a repository's icon from its README as main moves: the first
// image of the repository's own that the README shows, then none once the README shows none.
func TestRepositoryIcons(t *testing.T) {
	t.Parallel()
	s := newStack(t)
	srv := s.server(t.TempDir())
	smart := httptest.NewServer(srv.Handler())
	t.Cleanup(smart.Close)
	images := markdown.New(nil, nil)
	icons := code.NewService(postgres.NewCodeStore(s.pool), nil, images, nil).WithIcons(srv, images)
	dir := clone(t, s.websiteURL(smart.URL, olivia))
	steps := []struct {
		name     string
		files    map[string]string
		wantPath string
	}{
		{name: "an image of its own after a badge", files: map[string]string{
			"README.md":       "# Website\n\n![CI](https://ci.example.com/badge.svg)\n![missing](gone.png)\n![logo](assets/logo.png)\n",
			"assets/logo.png": "\x89PNG\r\n\x1a\n\x00\x01"}, wantPath: "assets/logo.png"},
		{name: "a README that shows no image", files: map[string]string{"README.md": "# Website\n"}},
	}
	for _, step := range steps {
		for name, content := range step.files {
			write(t, dir, name, content)
		}
		mustGit(t, dir, "add", "-A")
		mustGit(t, dir, "commit", "-q", "-m", step.name)
		mustGit(t, dir, "push", "-q", "origin", "HEAD:refs/heads/main")
		if err := icons.RefreshIcons(t.Context()); err != nil {
			t.Fatalf("%s: RefreshIcons() = %v", step.name, err)
		}
		head := strings.TrimSpace(mustGit(t, dir, "rev-parse", "HEAD"))
		got := query[string](t, s.pool, "SELECT sha || ' ' || path FROM repository_icons WHERE repo_id = $1", website)
		if want := head + " " + step.wantPath; got != want {
			t.Errorf("%s: the icon = %q, want %q", step.name, got, want)
		}
	}
}

// TestRunIcons checks that RunIcons works out the icons at once and again on each wake, until its context ends.
func TestRunIcons(t *testing.T) {
	t.Parallel()
	ctx, cancel := context.WithCancel(t.Context())
	refreshes := &countedIcons{}
	wake := make(chan struct{})
	done := make(chan struct{})
	go func() {
		defer close(done)
		gitserver.RunIcons(ctx, refreshes, wake, time.Hour)
	}()
	wake <- struct{}{}
	wake <- struct{}{} // taken only once the first wake's pass started
	cancel()
	<-done
	if got := refreshes.count(); got != 3 {
		t.Errorf("RunIcons made %d passes, want 3: one at once and one for each wake", got)
	}
}

// countedIcons counts the passes asked of it.
type countedIcons struct {
	mu     sync.Mutex
	passes int
}

func (c *countedIcons) RefreshIcons(context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.passes++
	return nil
}

func (c *countedIcons) count() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.passes
}
