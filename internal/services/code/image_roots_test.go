package code_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
	"cobranch.dev/internal/services/repos"
)

// TestImageRoots lists what a delivery's pods reported of its image roots for whoever reads the repository as its
// own, and none for a visitor of a public one, whose role may not read them.
func TestImageRoots(t *testing.T) {
	tests := []struct {
		name    string
		viewer  func(*fixture) code.Viewer
		public  bool
		number  int64
		want    []string
		wantErr error
	}{
		{name: "a reader lists them", viewer: func(f *fixture) code.Viewer { return f.max }, want: []string{"api published", "worker copying"}},
		{name: "no such delivery", viewer: func(f *fixture) code.Viewer { return f.max }, number: 99, wantErr: repos.ErrNotFound},
		{name: "someone who reads nothing of the repository", viewer: func(f *fixture) code.Viewer { return f.nia }, wantErr: repos.ErrNotFound},
		{name: "a visitor of a public repository reads none", viewer: func(*fixture) code.Viewer { return anonymous }, public: true},
		{name: "a visitor of a delivery that isn't there", viewer: func(*fixture) code.Viewer { return anonymous }, public: true, number: 99,
			wantErr: repos.ErrNotFound},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture()
			ctx := context.Background()
			if tt.public {
				f = publicFixture()
				ctx = auth.AsVisitor(ctx) // as the APIs serve a visitor, whose role reads no image roots
			}
			env := f.store.AddEnvironment(f.repo, code.Environment{Target: code.Principal{ID: uuid.New(), DisplayName: "production"}, Branch: "main"})
			d := f.store.AddDelivery(f.repo, code.Delivery{EnvironmentID: env.ID, Kind: code.DeliverCommit, SHA: sha(6), State: code.DeliveryRendering})
			f.store.ImageReports[d.ID] = []code.ImageRootReport{{Name: "api", State: code.ImagePublished}, {Name: "worker", State: code.ImageCopying}}
			number := d.Number
			if tt.number != 0 {
				number = tt.number
			}
			got, err := f.service.ImageRoots(ctx, tt.viewer(f), f.repo, number)
			var roots []string
			for _, r := range got {
				roots = append(roots, r.Name+" "+string(r.State))
			}
			if !errors.Is(err, tt.wantErr) || !slices.Equal(roots, tt.want) {
				t.Errorf("ImageRoots() = %q, %v, want %q, %v", roots, err, tt.want, tt.wantErr)
			}
		})
	}
}
