package rest

import (
	"bytes"
	"context"
	"fmt"
	"net/http"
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
		StartProblem: startProblem(r.StartProblem), StartedAt: utc(r.StartedAt), EndedAt: utc(r.EndedAt), Release: deliveryRootRelease(r.Release),
		Objects: mapAll(r.Objects, func(o code.DeliveryObject) DeliveryRootObject {
			return DeliveryRootObject{Group: o.Group, Version: o.Version, Kind: o.Kind, Namespace: o.Namespace, Name: o.Name,
				Action: DeliveryObjectAction(o.Action)}
		})}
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

// GetDeliveryLogStream streams one of the repository's deliveries while it runs, as server-sent events
// (code.FollowDeliveryLog).
func (a api) GetDeliveryLogStream(ctx context.Context, req GetDeliveryLogStreamRequestObject) (GetDeliveryLogStreamResponseObject, error) {
	v, repo, err := a.viewerAndRepo(ctx, req.Org, req.Repo)
	if err != nil {
		return nil, err
	}
	var lastEventID string
	if req.Params.LastEventID != nil {
		lastEventID = *req.Params.LastEventID
	}
	after, err := code.ParseLineCounts(lastEventID)
	if err != nil {
		return nil, refuse(http.StatusBadRequest, "cursor.invalid", "Send the ID of the last lines event the stream sent.")
	}
	streamCtx, closeStream, err := openStream(ctx, "log_stream.limit")
	if err != nil {
		return nil, err
	}
	events, err := a.code.FollowDeliveryLog(streamCtx, v, repo.ID, req.Number, after)
	if err != nil {
		closeStream()
		return nil, fail(err, "delivery")
	}
	return deliveryLogStream{eventStream{frames: eventFrames(streamCtx, events, deliveryLogEvent), keepAlive: streamKeepAlive, close: closeStream}}, nil
}

// deliveryLogStream answers a delivery's stream.
type deliveryLogStream struct{ eventStream }

func (s deliveryLogStream) VisitGetDeliveryLogStreamResponse(w http.ResponseWriter) error {
	return s.write(w)
}

// deliveryLogEvent is one event of a delivery's stream as the API writes it: the delivery as getDelivery answers it,
// its roots as listDeliveryRoots does, or a log's new lines, whose ID counts the lines sent of each log.
func deliveryLogEvent(e code.DeliveryLogEvent) (serverEvent, error) {
	switch e.Kind {
	case code.LogEventState, code.LogEventEnd:
		return serverEvent{name: string(e.Kind), data: delivery(e.Delivery)}, nil
	case code.LogEventRoots:
		return serverEvent{name: string(e.Kind), data: DeliveryRoots{Roots: mapAll(e.Roots, deliveryRoot)}}, nil
	case code.LogEventLines:
		return serverEvent{name: string(e.Kind), id: e.Sent.String(), data: deliveryLogLines(e.Lines)}, nil
	}
	return serverEvent{}, fmt.Errorf("a delivery's stream has no event %q", e.Kind)
}

// deliveryLogLines are a log's new lines as the API shows them: their text as UTF-8.
func deliveryLogLines(l code.LogLines) DeliveryLogLines {
	out := DeliveryLogLines{Root: l.Root, Container: l.Container, FromLine: l.FromLine, Lines: make([]string, 0, len(l.Lines))}
	for _, line := range l.Lines {
		out.Lines = append(out.Lines, strings.ToValidUTF8(line.Text, "\uFFFD"))
	}
	return out
}
