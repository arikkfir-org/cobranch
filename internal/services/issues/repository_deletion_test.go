package issues_test

import (
	"context"
	"errors"
	"slices"
	"testing"

	"cobranch.dev/internal/services/issues"
)

// TestDeleteOfRepository deletes website's issues ACME-1 and ACME-2 and its epic ACME-4, and checks that secret's ACME-3,
// which duplicated one and was in the epic, is in Backlog, in no epic and related to none.
func TestDeleteOfRepository(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	f, _ := writerFixture(t)
	f.create(t, f.olivia, issues.Input{Kind: issues.KindEpic, Title: "Accounts", RepositoryID: f.website.ID})
	if _, err := f.service.Update(ctx, f.olivia, f.acme.ID, 3, issues.Patch{EpicNumber: ptr(4)}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.service.Relate(ctx, f.olivia, f.acme.ID, 3, issues.RelationDuplicates, 1); err != nil {
		t.Fatal(err)
	}
	if err := f.service.DeleteOfRepository(ctx, f.olivia, f.acme.ID, f.website.ID); err != nil {
		t.Fatal(err)
	}
	var numbers []int
	for _, i := range f.store.Issues {
		numbers = append(numbers, i.Number)
	}
	if !slices.Equal(numbers, []int{3}) {
		t.Fatalf("issues left = %v, want ACME-3 alone", numbers)
	}
	if got := f.get(t, f.olivia, 3); got.Status != issues.StatusBacklog || got.Epic != nil {
		t.Errorf("ACME-3 = %s in epic %+v, want in Backlog and in none", got.Status, got.Epic)
	}
	if got := f.relations(t, f.olivia, 3); len(got) != 0 {
		t.Errorf("ACME-3's relations = %v, want none", got)
	}
	f.store.Fail = errors.New("no connection")
	if err := f.service.DeleteOfRepository(ctx, f.olivia, f.acme.ID, f.secret.ID); !errors.Is(err, f.store.Fail) {
		t.Errorf("DeleteOfRepository() = %v, want %v", err, f.store.Fail)
	}
}
