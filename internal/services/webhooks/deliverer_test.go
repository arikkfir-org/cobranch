package webhooks

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/auth/authtest"
	"cobranch.dev/internal/services/runner"
)

// fakeQueue is a Queue of one delivery, which records how its try ended.
type fakeQueue struct {
	claimed   Claimed
	ok        bool
	outcome   Outcome
	forgotten time.Time
	// forgottenEvents is the time ForgetEvents deleted the events recorded before.
	forgottenEvents time.Time
}

func (q *fakeQueue) Claim(context.Context, time.Time) (Claimed, bool, error) {
	ok := q.ok
	q.ok = false
	return q.claimed, ok, nil
}

func (q *fakeQueue) End(_ context.Context, _ uuid.UUID, o Outcome) error {
	q.outcome = o
	return nil
}

func (q *fakeQueue) Forget(_ context.Context, before time.Time) (int64, error) {
	q.forgotten = before
	return 1, nil
}

func (q *fakeQueue) ForgetEvents(_ context.Context, before time.Time) (int64, error) {
	q.forgottenEvents = before
	return 1, nil
}

// fakePoster answers every post as answer or err, and records the last.
type fakePoster struct {
	answer  Answer
	err     error
	url     string
	body    []byte
	headers map[string]string
}

func (p *fakePoster) Deliver(_ context.Context, url string, body []byte, headers map[string]string) (Answer, error) {
	p.url, p.body, p.headers = url, body, headers
	return p.answer, p.err
}

func TestDeliverer(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	webhookID := uuid.New()
	sealer := authtest.Sealer{}
	secret, err := sealer.Seal([]byte("cbw_secret"), SigningSecretAbout(webhookID))
	if err != nil {
		t.Fatal(err)
	}
	headers, err := sealer.Seal([]byte(`{"Authorization": "Bearer sk-ant-oat01-x"}`), HeadersAbout(webhookID))
	if err != nil {
		t.Fatal(err)
	}
	event := json.RawMessage(`{"id": "0193c3a0-0000-7000-8000-000000000001", "kind": "review.submitted", "organization": {"slug": "acme"}}`)
	claimed := func(queuedAgo time.Duration, format BodyFormat) Claimed {
		return Claimed{ID: uuid.New(), WebhookID: webhookID, EventKind: KindReviewSubmitted, Event: event, QueuedAt: now.Add(-queuedAgo),
			URL: "https://api.anthropic.com/fire", BodyFormat: format, SealedHeaders: headers, SealedSigningSecret: secret}
	}
	tests := []struct {
		name    string
		claimed Claimed
		answer  Answer
		postErr error
		want    Outcome
	}{
		{name: "a receiver that takes it", claimed: claimed(0, BodyText), answer: Answer{StatusCode: http.StatusOK, Status: "200 OK"},
			want: Outcome{State: DeliveryDelivered, StatusCode: http.StatusOK}},
		{name: "a receiver that is down, tried again a second on", claimed: claimed(0, BodyEvent), answer: Answer{StatusCode: 503, Status: "503 Service Unavailable"},
			want: Outcome{State: DeliveryPending, DueAt: now.Add(time.Second), StatusCode: 503, Reason: "the receiver answered 503 Service Unavailable"}},
		{name: "after as long as it waited", claimed: claimed(10*time.Minute, BodyEvent), answer: Answer{StatusCode: 500, Status: "500 Internal Server Error"},
			want: Outcome{State: DeliveryPending, DueAt: now.Add(10 * time.Minute), StatusCode: 500, Reason: "the receiver answered 500 Internal Server Error"}},
		{name: "after as long as the receiver asks", claimed: claimed(0, BodyEvent), answer: Answer{StatusCode: 429, Status: "429 Too Many Requests", RetryAfter: time.Hour},
			want: Outcome{State: DeliveryPending, DueAt: now.Add(time.Hour), StatusCode: 429, Reason: "the receiver answered 429 Too Many Requests"}},
		{name: "no answer", claimed: claimed(0, BodyEvent), postErr: errors.New("connection refused"),
			want: Outcome{State: DeliveryPending, DueAt: now.Add(time.Second), Reason: "connection refused"}},
		{name: "given up after a day", claimed: claimed(13*time.Hour, BodyEvent), answer: Answer{StatusCode: 500, Status: "500 Internal Server Error"},
			want: Outcome{State: DeliveryFailed, StatusCode: 500, Reason: "the receiver answered 500 Internal Server Error"}},
		{name: "an address webhooks may not reach", claimed: claimed(0, BodyEvent), postErr: fmt.Errorf("posting: %w", runner.ErrUnreachable),
			want: Outcome{State: DeliveryFailed, Reason: "posting: " + runner.ErrUnreachable.Error()}},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			queue, poster := &fakeQueue{claimed: tt.claimed, ok: true}, &fakePoster{answer: tt.answer, err: tt.postErr}
			d := NewDeliverer(queue, poster, sealer, DeliverySettings{Lease: time.Minute, RESTURL: "https://api.example.com"})
			d.now = func() time.Time { return now }
			if posted, err := d.Dispatch(t.Context()); !posted || err != nil {
				t.Fatalf("Dispatch() = %t, %v", posted, err)
			}
			if queue.outcome != tt.want {
				t.Errorf("outcome = %+v, want %+v", queue.outcome, tt.want)
			}
			assertPosted(t, poster, tt.claimed)
		})
	}
}

// assertPosted fails t unless poster got claimed as TestDeliverer's deliverer posts it: to its URL, with its sealed
// header, signed with its signing secret, and wrapped as text when its webhook asks for text.
func assertPosted(t *testing.T, poster *fakePoster, claimed Claimed) {
	t.Helper()
	if poster.url != claimed.URL || poster.headers["Authorization"] != "Bearer sk-ant-oat01-x" ||
		poster.headers[runner.SignatureHeader] != runner.Sign([]byte("cbw_secret"), poster.body) ||
		poster.headers[EventHeader] != "review.submitted" || poster.headers[DeliveryHeader] != claimed.ID.String() {
		t.Errorf("posted to %s with %v", poster.url, poster.headers)
	}
	var body map[string]any
	if err := json.Unmarshal(poster.body, &body); err != nil {
		t.Fatal(err)
	}
	if _, wrapped := body["text"].(string); wrapped != (claimed.BodyFormat == BodyText) {
		t.Errorf("body = %s, as %s", poster.body, claimed.BodyFormat)
	}
}

func TestDelivererWithoutDeliveries(t *testing.T) {
	t.Parallel()
	queue := &fakeQueue{}
	d := NewDeliverer(queue, &fakePoster{}, nil, DeliverySettings{})
	if posted, err := d.Dispatch(t.Context()); posted || err != nil {
		t.Errorf("Dispatch() of none = %t, %v", posted, err)
	}
	queue.claimed, queue.ok = Claimed{ID: uuid.New(), Event: json.RawMessage(`{}`)}, true
	if posted, err := d.Dispatch(t.Context()); !posted || err != nil || queue.outcome.State != DeliveryFailed {
		t.Errorf("Dispatch() without a secrets key = %t, %v, %+v; want it failed", posted, err, queue.outcome)
	}
	now := time.Now()
	d.now = func() time.Time { return now }
	if err := d.Sweep(t.Context()); err != nil || !queue.forgotten.Equal(now.Add(-KeepDeliveries)) || !queue.forgottenEvents.Equal(now.Add(-ForgetEventsAfter)) {
		t.Errorf("Sweep() = %v, forgot deliveries before %s and events before %s", err, queue.forgotten, queue.forgottenEvents)
	}
}
