package rest

import (
	"context"
)

// ListArchivedChatThreads lists a page of an archived branch's chat, and links the next.
func (a api) ListArchivedChatThreads(ctx context.Context, req ListArchivedChatThreadsRequestObject) (ListArchivedChatThreadsResponseObject, error) {
	v, subj, err := a.archivedChat(ctx, req.Org, req.Repo, req.ArchivedBranchID)
	if err != nil {
		return nil, err
	}
	out := ListArchivedChatThreads200JSONResponse{}
	out.Body.Threads, out.Body.UpdatesCursor, out.Headers.Link, err = a.chatPage(ctx, v, subj, req.Params.Cursor, req.Params.Limit)
	if err != nil {
		return nil, err
	}
	return out, nil
}

// StartArchivedChatThread starts a thread on an archived branch's chat for the viewer.
func (a api) StartArchivedChatThread(ctx context.Context, req StartArchivedChatThreadRequestObject) (StartArchivedChatThreadResponseObject, error) {
	v, subj, err := a.archivedChat(ctx, req.Org, req.Repo, req.ArchivedBranchID)
	if err != nil {
		return nil, err
	}
	body, tag, location, err := a.startThread(ctx, v, subj, *req.Body)
	if err != nil {
		return nil, err
	}
	return StartArchivedChatThread201JSONResponse{Body: body, Headers: StartArchivedChatThread201ResponseHeaders{ETag: tag, Location: location}}, nil
}

// GetArchivedChatThread answers one of an archived branch's chat threads with its messages.
func (a api) GetArchivedChatThread(ctx context.Context, req GetArchivedChatThreadRequestObject) (GetArchivedChatThreadResponseObject, error) {
	v, subj, err := a.archivedChat(ctx, req.Org, req.Repo, req.ArchivedBranchID)
	if err != nil {
		return nil, err
	}
	body, tag, err := a.thread(ctx, v, subj, req.ThreadID)
	if err != nil {
		return nil, err
	}
	if matches(req.Params.IfNoneMatch, tag) {
		return GetArchivedChatThread304Response{Headers: GetArchivedChatThread304ResponseHeaders{ETag: tag}}, nil
	}
	return GetArchivedChatThread200JSONResponse{Body: body, Headers: GetArchivedChatThread200ResponseHeaders{ETag: tag}}, nil
}

// UpdateArchivedChatThread resolves one of an archived branch's chat threads, or opens it again.
func (a api) UpdateArchivedChatThread(ctx context.Context, req UpdateArchivedChatThreadRequestObject) (UpdateArchivedChatThreadResponseObject, error) {
	v, subj, err := a.archivedChat(ctx, req.Org, req.Repo, req.ArchivedBranchID)
	if err != nil {
		return nil, err
	}
	body, tag, err := a.resolveThread(ctx, v, subj, req.ThreadID, req.Body.Resolved, req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	return UpdateArchivedChatThread200JSONResponse{Body: body, Headers: UpdateArchivedChatThread200ResponseHeaders{ETag: tag}}, nil
}

// PostArchivedChatMessage posts a message to one of an archived branch's chat threads for the viewer.
func (a api) PostArchivedChatMessage(ctx context.Context, req PostArchivedChatMessageRequestObject) (PostArchivedChatMessageResponseObject, error) {
	v, subj, err := a.archivedChat(ctx, req.Org, req.Repo, req.ArchivedBranchID)
	if err != nil {
		return nil, err
	}
	body, tag, location, err := a.postMessage(ctx, v, subj, req.ThreadID, *req.Body)
	if err != nil {
		return nil, err
	}
	return PostArchivedChatMessage201JSONResponse{Body: body, Headers: PostArchivedChatMessage201ResponseHeaders{ETag: tag, Location: location}}, nil
}

// GetArchivedChatMessage answers one of the messages of one of an archived branch's chat threads.
func (a api) GetArchivedChatMessage(ctx context.Context, req GetArchivedChatMessageRequestObject) (GetArchivedChatMessageResponseObject, error) {
	v, subj, err := a.archivedChat(ctx, req.Org, req.Repo, req.ArchivedBranchID)
	if err != nil {
		return nil, err
	}
	body, tag, err := a.message(ctx, v, subj, req.ThreadID, req.MessageID)
	if err != nil {
		return nil, err
	}
	if matches(req.Params.IfNoneMatch, tag) {
		return GetArchivedChatMessage304Response{Headers: GetArchivedChatMessage304ResponseHeaders{ETag: tag}}, nil
	}
	return GetArchivedChatMessage200JSONResponse{Body: body, Headers: GetArchivedChatMessage200ResponseHeaders{ETag: tag}}, nil
}

// EditArchivedChatMessage changes the body of one of the viewer's messages on an archived branch's chat.
func (a api) EditArchivedChatMessage(ctx context.Context, req EditArchivedChatMessageRequestObject) (EditArchivedChatMessageResponseObject, error) {
	v, subj, err := a.archivedChat(ctx, req.Org, req.Repo, req.ArchivedBranchID)
	if err != nil {
		return nil, err
	}
	body, tag, err := a.editMessage(ctx, v, subj, req.ThreadID, req.MessageID, req.Body.Body, req.Params.IfMatch)
	if err != nil {
		return nil, err
	}
	return EditArchivedChatMessage200JSONResponse{Body: body, Headers: EditArchivedChatMessage200ResponseHeaders{ETag: tag}}, nil
}

// DeleteArchivedChatMessage deletes a message of an archived branch's chat, keeping its place in its thread.
func (a api) DeleteArchivedChatMessage(ctx context.Context, req DeleteArchivedChatMessageRequestObject) (DeleteArchivedChatMessageResponseObject, error) {
	v, subj, err := a.archivedChat(ctx, req.Org, req.Repo, req.ArchivedBranchID)
	if err != nil {
		return nil, err
	}
	if err := a.deleteMessage(ctx, v, subj, req.ThreadID, req.MessageID, req.Params.IfMatch); err != nil {
		return nil, err
	}
	return DeleteArchivedChatMessage204Response{}, nil
}

// ListArchivedChatUpdates lists the changes to an archived branch's chat after a cursor, waiting for one when there is none yet.
func (a api) ListArchivedChatUpdates(ctx context.Context, req ListArchivedChatUpdatesRequestObject) (ListArchivedChatUpdatesResponseObject, error) {
	v, subj, err := a.archivedChat(ctx, req.Org, req.Repo, req.ArchivedBranchID)
	if err != nil {
		return nil, err
	}
	updates, after, err := a.chatUpdates(ctx, v, subj, req.Params.UpdatesCursor, req.Params.WaitSeconds)
	if err != nil {
		return nil, err
	}
	return ListArchivedChatUpdates200JSONResponse{Updates: updates, UpdatesCursor: after}, nil
}
