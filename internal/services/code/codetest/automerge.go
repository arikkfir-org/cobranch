package codetest

import (
	"context"
	"slices"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth"
	"cobranch.dev/internal/services/code"
)

// AutoMergeOf reads the auto-merge of the repository's live branch of name: nil while it is off, repos.ErrNotFound for
// no such branch.
func (s *Store) AutoMergeOf(ctx context.Context, repoID uuid.UUID, name string) (*code.AutoMerge, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	b, err := s.Branch(ctx, repoID, name)
	if err != nil {
		return nil, err
	}
	return b.AutoMerge, nil
}

// EnableAutoMerge turns the auto-merge of the repository's live branch of name on for actor: a new one for version 0,
// or one at version that it makes theirs, queued at once when the branch is Ready.
func (s *Store) EnableAutoMerge(ctx context.Context, actor auth.Principal, repoID uuid.UUID, name string, version int64,
	method code.MergeMethod) (code.AutoMerge, code.AutoMergeAction, error) {
	if s.Fail != nil {
		return code.AutoMerge{}, "", s.Fail
	}
	b, err := s.Branch(ctx, repoID, name)
	if err != nil {
		return code.AutoMerge{}, "", err
	}
	action := code.AutoMergeOn
	if version == code.AnyAutoMerge && b.AutoMerge != nil {
		version = b.AutoMerge.Version
	}
	switch {
	case version == 0 && b.AutoMerge != nil, version != 0 && (b.AutoMerge == nil || b.AutoMerge.Version != version):
		return code.AutoMerge{}, "", code.ErrAutoMergeChanged
	case b.AutoMerge != nil && b.AutoMerge.Holder.ID != actor.ID:
		action = code.AutoMergeTakenOver
	}
	s.Versions++
	am := code.AutoMerge{Holder: code.Principal{ID: actor.ID, DisplayName: actor.DisplayName}, Method: method, Since: s.Now, Version: s.Versions}
	s.AutoMerges[b.ID] = am
	delete(s.AutoMergesEnded, b.ID)
	if b.Status == code.StatusReady {
		s.Queued = append(s.Queued, code.QueuedMerge{BranchID: b.ID, RepoID: repoID, Branch: name, Head: b.Head, Holder: actor,
			Method: method, Version: am.Version})
	}
	return am, action, nil
}

// DisableAutoMerge turns the auto-merge of the repository's live branch of name off while it is at version
// (code.AnyAutoMerge for any), and says actor turned it off.
func (s *Store) DisableAutoMerge(ctx context.Context, actor, repoID uuid.UUID, name string, version int64) error {
	if s.Fail != nil {
		return s.Fail
	}
	b, err := s.Branch(ctx, repoID, name)
	switch {
	case err != nil:
		return err
	case b.AutoMerge == nil:
		return code.ErrAutoMergeOff
	case version != code.AnyAutoMerge && b.AutoMerge.Version != version:
		return code.ErrAutoMergeChanged
	}
	by := &code.Principal{ID: actor, DisplayName: s.Names[actor]}
	s.end(b.ID, code.AutoMergeEnded{Reason: code.AutoMergeTurnedOff, At: s.Now, By: by})
	return nil
}

// end turns the auto-merge of the branch of id off, as ended says, and drops its queued merges.
func (s *Store) end(id uuid.UUID, ended code.AutoMergeEnded) {
	delete(s.AutoMerges, id)
	s.AutoMergesEnded[id] = ended
	s.Queued = slices.DeleteFunc(s.Queued, func(m code.QueuedMerge) bool { return m.BranchID == id })
}

// EndAutoMerge turns m's auto-merge off for reason and message while it is at m's version, naming its holder.
func (s *Store) EndAutoMerge(_ context.Context, m code.QueuedMerge, reason code.AutoMergeReason, message string) error {
	if s.Fail != nil {
		return s.Fail
	}
	if am, ok := s.AutoMerges[m.BranchID]; ok && am.Version == m.Version {
		s.end(m.BranchID, code.AutoMergeEnded{Reason: reason, At: s.Now, By: &am.Holder, Head: m.Head, Message: message})
	}
	return nil
}

// RequeueAutoMerges queues nothing: the fake queues merges only as they are turned on.
func (s *Store) RequeueAutoMerges(context.Context) (int, error) {
	return 0, s.Fail
}

// MergeQueue reads the repository's merge queue: an empty one unless Queues holds it.
func (s *Store) MergeQueue(_ context.Context, repoID uuid.UUID) (*code.MergeQueue, error) {
	if s.Fail != nil {
		return nil, s.Fail
	}
	if q := s.Queues[repoID]; q != nil {
		return q, nil
	}
	return &code.MergeQueue{Branches: []code.QueuedBranch{}}, nil
}
