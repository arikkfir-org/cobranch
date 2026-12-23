package rest

import (
	"context"

	"cobranch.dev/internal/services/code"
)

// GetMergeQueue reads the repository's merge queue, or answers 304 while the caller holds it, after waiting for it to
// change as wait asks.
func (a api) GetMergeQueue(ctx context.Context, req GetMergeQueueRequestObject) (GetMergeQueueResponseObject, error) {
	v, repo, waits, err := a.codeList(ctx, req.Org, req.Repo, req.Params.WaitSeconds, req.Params.IfNoneMatch)
	if err != nil {
		return nil, err
	}
	return readList(ctx, waits, func(ctx context.Context) (code.MergeQueue, error) {
		queue, err := a.code.MergeQueue(ctx, v, repo.ID)
		return queue, fail(err, "repository")
	}, func(ctx context.Context) (<-chan code.MergeQueue, error) {
		queues, err := a.code.FollowMergeQueue(ctx, v, repo.ID)
		return queues, fail(err, "repository")
	}, func(queue code.MergeQueue) (GetMergeQueueResponseObject, bool, error) {
		out := GetMergeQueue200JSONResponse{Body: mergeQueue(queue)}
		return listAnswer("merge-queue", out.Body, req.Params.IfNoneMatch,
			func(etag string) GetMergeQueueResponseObject { out.Headers.ETag = etag; return out },
			func(etag string) GetMergeQueueResponseObject {
				return GetMergeQueue304Response{Headers: GetMergeQueue304ResponseHeaders{ETag: etag}}
			})
	})
}

// mergeQueue is q as the API shows it.
func mergeQueue(q code.MergeQueue) MergeQueue {
	out := MergeQueue{Branches: make([]QueuedBranch, 0, len(q.Branches))}
	for _, b := range q.Branches {
		holder := b.Holder
		out.Branches = append(out.Branches, QueuedBranch{Name: b.Branch, Head: b.Head, Holder: *principal(&holder), QueuedAt: b.QueuedAt.UTC(),
			Position: b.Position})
	}
	if c := q.Candidate; c != nil {
		out.Candidate = &QueueCandidate{Number: c.Number, Branch: c.Branch, Queued: c.Queued, Head: c.Head, Commit: c.Commit, Base: c.Base,
			Since: c.Since.UTC(), TimeoutAt: c.TimeoutAt.UTC(), Annotations: mapAll(c.Annotations, annotation)}
	}
	return out
}
