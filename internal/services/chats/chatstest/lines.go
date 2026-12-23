package chatstest

import (
	"context"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/chats"
	"cobranch.dev/internal/services/code"
)

// Lines places every anchor one line down in the same file at commit Head, the branch's diff's head, but those on
// gone.go, which it places nowhere (chats.Lines). Calls lists the calls it took, and Fail fails them.
type Lines struct {
	Head  string
	Fail  error
	Calls []string
}

func (l *Lines) place(call string, anchors []chats.Anchor) ([]*chats.Position, error) {
	l.Calls = append(l.Calls, call)
	if l.Fail != nil {
		return nil, l.Fail
	}
	positions := make([]*chats.Position, len(anchors))
	for i, a := range anchors {
		if a.Path != "gone.go" {
			positions[i] = &chats.Position{Side: code.SideHead, SHA: l.Head, Path: a.Path, StartLine: a.StartLine + 1, EndLine: a.EndLine + 1}
		}
	}
	return positions, nil
}

// BranchPositions places anchors in a live branch's diff.
func (l *Lines) BranchPositions(_ context.Context, _ chats.Viewer, _ uuid.UUID, branch string, anchors []chats.Anchor) ([]*chats.Position, error) {
	return l.place("branch "+branch, anchors)
}

// ArchivedBranchPositions places anchors in an archived branch's diff.
func (l *Lines) ArchivedBranchPositions(_ context.Context, _ chats.Viewer, _, _ uuid.UUID, anchors []chats.Anchor) ([]*chats.Position, error) {
	return l.place("archived", anchors)
}
