package artifactstest

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"sync"

	"cobranch.dev/internal/services/artifacts"
)

// Files keeps files' bytes in memory: artifacts.FileStore. It is safe for concurrent use.
type Files struct {
	mu   sync.Mutex
	kept map[string][]byte
	// Fail, when set, is what Write answers.
	Fail error
}

var _ artifacts.FileStore = (*Files)(nil)

// Write keeps body at key.
func (f *Files) Write(_ context.Context, key string, body io.Reader, size int64) error {
	if f.Fail != nil {
		return f.Fail
	}
	content, err := io.ReadAll(body)
	if err != nil {
		return fmt.Errorf("reading %s: %w", key, err)
	}
	if int64(len(content)) != size {
		return fmt.Errorf("%s is %d bytes, not %d", key, len(content), size)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.kept == nil {
		f.kept = map[string][]byte{}
	}
	f.kept[key] = content
	return nil
}

// Open reads the bytes at key.
func (f *Files) Open(_ context.Context, key string) (io.ReadCloser, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	content, ok := f.kept[key]
	if !ok {
		return nil, errors.New("no file at " + key)
	}
	return io.NopCloser(bytes.NewReader(content)), nil
}

// Count is how many files it keeps.
func (f *Files) Count() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.kept)
}
