package chats_test

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/chats"
	"cobranch.dev/internal/services/chats/chatstest"
	"cobranch.dev/internal/services/code"
)

// withAnchoredThreads is a fixture whose feature holds, oldest first, a thread on line 3 of main.go, one on gone.go
// and one on no line.
func withAnchoredThreads(t *testing.T) *fixture {
	t.Helper()
	f := newFixture(t)
	for _, in := range []chats.ThreadInput{{Body: "Here", Anchor: &chats.Anchor{SHA: sha(1), Path: "main.go", StartLine: 3, EndLine: 3}},
		{Body: "There", Anchor: &chats.Anchor{SHA: sha(1), Path: "gone.go", StartLine: 1, EndLine: 1}}, {Body: "Anywhere"}} {
		if _, err := f.service.StartThread(context.Background(), f.dev, f.feature, in); err != nil {
			t.Fatal(err)
		}
	}
	return f
}

func TestThreadPositions(t *testing.T) {
	failed := errors.New("the Git server is away")
	moved := func(line int) *chats.Position {
		return &chats.Position{Side: code.SideHead, SHA: sha(2), Path: "main.go", StartLine: line, EndLine: line}
	}
	tests := []struct {
		name     string
		archived bool
		fail     error
		// want are the positions of the chat's threads, oldest first: on line 3 of main.go, on gone.go and on no line.
		want      []*chats.Position
		wantCalls []string
		wantErr   error
	}{
		{name: "a branch's anchored threads are placed in one call", want: []*chats.Position{moved(4), nil, nil}, wantCalls: []string{"branch feature"}},
		{name: "an archived branch's, in its own diff", archived: true, want: []*chats.Position{moved(4), nil, nil}, wantCalls: []string{"archived"}},
		{name: "an installation without a Git server places none", fail: code.ErrUnavailable, want: []*chats.Position{nil, nil, nil},
			wantCalls: []string{"branch feature"}},
		{name: "a Git server that fails fails the read", fail: failed, wantCalls: []string{"branch feature"}, wantErr: failed},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f, ctx := withAnchoredThreads(t), context.Background()
			placer := &chatstest.Lines{Head: sha(2), Fail: tt.fail}
			f.service.WithLines(placer)
			subj := f.feature
			if tt.archived {
				f.store.Archive(subj.BranchID)
				subj.Archived = true
			}
			page, err := f.service.Threads(ctx, f.rae, subj, uuid.Nil, 10)
			if !errors.Is(err, tt.wantErr) {
				t.Fatalf("Threads() = %v, want %v", err, tt.wantErr)
			}
			var got []*chats.Position
			for i := len(page.Threads) - 1; i >= 0; i-- {
				got = append(got, page.Threads[i].Position)
			}
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("Threads() place their lines at %v, want %v", got, tt.want)
			}
			if !reflect.DeepEqual(placer.Calls, tt.wantCalls) {
				t.Errorf("placed with %v, want %v", placer.Calls, tt.wantCalls)
			}
		})
	}
}

// Threads that point at no file ask for no position.
func TestThreadsWithoutAnchorsAskNoPosition(t *testing.T) {
	f := newFixture(t)
	f.start(t, f.dev, "Hello")
	placer := &chatstest.Lines{Head: sha(2)}
	f.service.WithLines(placer)
	if _, err := f.service.Threads(context.Background(), f.rae, f.feature, uuid.Nil, 10); err != nil || len(placer.Calls) != 0 {
		t.Errorf("Threads() = %v, placing with %v; want no call", err, placer.Calls)
	}
}

// A change that is committed answers its thread even when its lines can't be placed: failing it would have the
// caller try again what already happened.
func TestWritesSurviveLinesThatCannotBePlaced(t *testing.T) {
	failed := errors.New("the Git server is away")
	anchor := &chats.Anchor{SHA: sha(1), Path: "main.go", StartLine: 3, EndLine: 3}
	tests := []struct {
		name  string
		write func(f *fixture, th chats.Thread) (chats.Thread, error)
	}{
		{name: "starting a thread", write: func(f *fixture, _ chats.Thread) (chats.Thread, error) {
			return f.service.StartThread(context.Background(), f.dev, f.feature, chats.ThreadInput{Body: "There", Anchor: anchor})
		}},
		{name: "resolving one", write: func(f *fixture, th chats.Thread) (chats.Thread, error) {
			return f.service.Resolve(context.Background(), f.dev, f.feature, th.ID, true, th.Version)
		}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			f := newFixture(t)
			th, err := f.service.StartThread(context.Background(), f.dev, f.feature, chats.ThreadInput{Body: "Here", Anchor: anchor})
			if err != nil {
				t.Fatal(err)
			}
			f.service.WithLines(&chatstest.Lines{Head: sha(2), Fail: failed})
			got, err := tt.write(f, th)
			if err != nil || got.ID == uuid.Nil || got.Position != nil {
				t.Errorf("the write = %+v, %v; want the thread without a position", got, err)
			}
		})
	}
}
