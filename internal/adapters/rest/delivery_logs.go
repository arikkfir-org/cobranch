package rest

import (
	"bytes"
	"context"
	"strings"

	"cobranch.dev/internal/services/code"
)

// ListDeliveryRoots answers the roots one of the repository's deliveries runs, in the order it planned them.
func (a api) ListDeliveryRoots(ctx context.Context, req ListDeliveryRootsRequestObject) (ListDeliveryRootsResponseObject, error) {
	v, repo, err := a.viewerAndRepo(ctx, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	roots, err := a.code.DeliveryRoots(ctx, v, repo.ID, req.Number)
	if err != nil {
		return nil, fail(err, "delivery")
	}
	return ListDeliveryRoots200JSONResponse{Roots: mapAll(roots, deliveryRoot)}, nil
}

// deliveryRoot is one of a delivery's roots as the API shows it.
func deliveryRoot(r code.DeliveryRoot) DeliveryRoot {
	dependsOn := r.DependsOn
	if dependsOn == nil {
		dependsOn = []string{}
	}
	return DeliveryRoot{Name: r.Name, Kind: DeliveryRootKind(r.Kind), DependsOn: dependsOn, State: DeliveryRootState(r.State), Reason: r.Reason,
		StartedAt: utc(r.StartedAt), EndedAt: utc(r.EndedAt), Release: deliveryRootRelease(r.Release)}
}

// GetDeliveryLogs answers the logs of one of the repository's deliveries' roots, each as UTF-8 text held to the lines
// the query asks for.
func (a api) GetDeliveryLogs(ctx context.Context, req GetDeliveryLogsRequestObject) (GetDeliveryLogsResponseObject, error) {
	v, repo, err := a.viewerAndRepo(ctx, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	lines, err := code.NewLineRange(req.Params.FromLine, req.Params.LineCount)
	if err != nil {
		return nil, fail(err, "delivery")
	}
	logs, err := a.code.DeliveryLogs(ctx, v, repo.ID, req.Number, lines)
	if err != nil {
		return nil, fail(err, "delivery")
	}
	return GetDeliveryLogs200JSONResponse{Logs: mapAll(logs, func(l code.DeliveryLog) DeliveryLog {
		return DeliveryLog{Root: l.Root, Container: l.Container, Text: strings.ToValidUTF8(string(l.Text), "\uFFFD"), Live: l.Live}
	})}, nil
}

// GetDeliveryLog answers the log of one container of one of a delivery's roots as UTF-8 text, as its content type
// says: bytes that aren't UTF-8 read as U+FFFD, held to the lines the query asks for, as GetDeliveryLogs has them.
func (a api) GetDeliveryLog(ctx context.Context, req GetDeliveryLogRequestObject) (GetDeliveryLogResponseObject, error) {
	v, repo, err := a.viewerAndRepo(ctx, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	lines, err := code.NewLineRange(req.Params.FromLine, req.Params.LineCount)
	if err != nil {
		return nil, fail(err, "log")
	}
	l, err := a.code.DeliveryLog(ctx, v, repo.ID, req.Number, req.Root, req.Container, lines)
	if err != nil {
		return nil, fail(err, "log")
	}
	text := []byte(strings.ToValidUTF8(string(l.Text), "\uFFFD"))
	return GetDeliveryLog200TextplainCharsetUtf8Response{Body: bytes.NewReader(text), ContentLength: int64(len(text)),
		Headers: GetDeliveryLog200ResponseHeaders{XContentTypeOptions: "nosniff"}}, nil
}
