package auth_test

import (
	"context"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
)

// TestPreviewing checks that a preview's request reads as a visitor and names what it previews, and that no other
// request previews anything.
func TestPreviewing(t *testing.T) {
	org, repo := uuid.New(), uuid.New()
	tests := []struct {
		name         string
		ctx          context.Context
		wantVisiting bool
		wantPreview  auth.Preview
		wantOK       bool
	}{
		{"a member's request", context.Background(), false, auth.Preview{}, false},
		{"a visitor's request", auth.AsVisitor(context.Background()), true, auth.Preview{}, false},
		{"an organization's preview", auth.Previewing(context.Background(), auth.Preview{OrgID: org}), true, auth.Preview{OrgID: org}, true},
		{"a repository's preview", auth.Previewing(context.Background(), auth.Preview{OrgID: org, RepoID: repo}), true,
			auth.Preview{OrgID: org, RepoID: repo}, true},
		{"a preview of nothing", auth.Previewing(context.Background(), auth.Preview{}), true, auth.Preview{}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := auth.Visiting(tt.ctx); got != tt.wantVisiting {
				t.Errorf("Visiting() = %t, want %t", got, tt.wantVisiting)
			}
			if got, ok := auth.PreviewOf(tt.ctx); got != tt.wantPreview || ok != tt.wantOK {
				t.Errorf("PreviewOf() = %v, %t, want %v, %t", got, ok, tt.wantPreview, tt.wantOK)
			}
		})
	}
}
