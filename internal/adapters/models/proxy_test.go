package models

import (
	"compress/gzip"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"sync"
	"testing"

	"github.com/google/uuid"

	"cobranch.dev/internal/services/agents"
	"cobranch.dev/internal/services/harness"
)

func TestProxy(t *testing.T) {
	tt := []struct {
		provider, wantPath string
		wantHeader         [2]string
		answer             string
		wantInput          int64
		wantOutput         int64
	}{
		{provider: "anthropic", wantPath: "/base/v1/messages", wantHeader: [2]string{"x-api-key", "test-key"},
			answer:    `{"content":[{"type":"text","text":"Done."}],"usage":{"input_tokens":100,"cache_creation_input_tokens":20,"cache_read_input_tokens":30,"output_tokens":40}}`,
			wantInput: 150, wantOutput: 40},
		{provider: "xai", wantPath: "/base/chat/completions", wantHeader: [2]string{"Authorization", "Bearer test-key"},
			answer:    `{"choices":[{"message":{"role":"assistant","content":"Done."}}],"usage":{"prompt_tokens":100,"completion_tokens":40}}`,
			wantInput: 100, wantOutput: 40},
		{provider: "google", wantPath: "/base/v1beta/models/test-model:generateContent", wantHeader: [2]string{"x-goog-api-key", "test-key"},
			answer:    `{"candidates":[{"content":{"role":"model","parts":[{"text":"Done."}]}}],"usageMetadata":{"promptTokenCount":100,"candidatesTokenCount":30,"thoughtsTokenCount":10}}`,
			wantInput: 100, wantOutput: 40},
	}
	for _, tc := range tt {
		t.Run(tc.provider, func(t *testing.T) {
			t.Parallel()
			upstream := fakeProvider(t, tc.wantPath, tc.wantHeader, tc.answer)
			defer upstream.Close()
			meter := &fakeMeter{}
			handler, err := Proxy(Settings{Provider: tc.provider, Model: "test-model", Key: "test-key", URL: upstream.URL + "/base/"}, meter)
			if err != nil {
				t.Fatal(err)
			}
			proxy := httptest.NewServer(handler)
			defer proxy.Close()
			m, err := New(Settings{Provider: tc.provider, Model: "test-model", URL: proxy.URL})
			if err != nil {
				t.Fatal(err)
			}
			if got, err := m.Next(context.Background(), conversation); err != nil || got.Text != "Done." {
				t.Errorf("Next() through the proxy = %+v, %v", got, err)
			}
			sendStolen(t, proxy.URL+strings.TrimPrefix(tc.wantPath, "/base"))
			if got := meter.reports(); len(got) != 2 || got[0].Model != "test-model" || got[0].InputTokens != tc.wantInput || got[0].OutputTokens != tc.wantOutput ||
				got[0].ID == uuid.Nil || got[0].ID == got[1].ID {
				t.Errorf("the proxy reported %+v, want each turn once, %d tokens read and %d written", got, tc.wantInput, tc.wantOutput)
			}
		})
	}
}

// fakeProvider is a provider that answers answer at wantPath, and fails the test unless a request carries the proxy's
// key in wantHeader, and no other key, trace context or cookie.
func fakeProvider(t *testing.T, wantPath string, wantHeader [2]string, answer string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		keys := 0
		for _, h := range []string{"Authorization", "X-Api-Key", "X-Goog-Api-Key"} {
			keys += len(r.Header.Values(h))
		}
		if r.URL.Path != wantPath || r.Header.Get(wantHeader[0]) != wantHeader[1] || keys != 1 || r.URL.Query().Has("key") ||
			r.Header.Get("Traceparent") != "" || r.Header.Get("Cookie") != "" {
			t.Errorf("the provider was sent %s %s?%s with %v", r.Method, r.URL.Path, r.URL.RawQuery, r.Header)
		}
		_, _ = io.WriteString(w, answer) // the test fails on what the model reads
	}))
}

// sendStolen sends url a turn with keys, trace context and a cookie of its own, which the proxy must not send on.
func sendStolen(t *testing.T, url string) {
	t.Helper()
	req, _ := http.NewRequestWithContext(context.Background(), http.MethodPost, url+"?key=stolen", strings.NewReader(`{"model":"test-model"}`)) // a well-formed request
	req.Header.Set("Authorization", "Bearer stolen")
	req.Header.Set("X-Api-Key", "stolen")
	req.Header.Set("Traceparent", "00-0af7651916cd43dd8448eb211c80319c-b7ad6b7169203331-01")
	req.Header.Set("Cookie", "session=stolen")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_ = resp.Body.Close() // read nothing
}

func TestProxyRefuses(t *testing.T) {
	tt := []struct {
		name  string
		s     Settings
		meter Meter
	}{
		{name: "a provider Cobranch doesn't know", s: Settings{Provider: "acme", Model: "test-model", Key: "test-key"}, meter: &fakeMeter{}},
		{name: "no key", s: Settings{Provider: "openai", Model: "test-model"}, meter: &fakeMeter{}},
		{name: "no model", s: Settings{Provider: "openai", Key: "test-key"}, meter: &fakeMeter{}},
		{name: "no meter", s: Settings{Provider: "openai", Model: "test-model", Key: "test-key"}},
	}
	for _, tc := range tt {
		if _, err := Proxy(tc.s, tc.meter); err == nil {
			t.Errorf("%s: Proxy() = nil error", tc.name)
		}
	}
}

func TestProxyAnswersBadGatewayWhenTheProviderIsDown(t *testing.T) {
	handler, err := Proxy(Settings{Provider: "openai", Model: "test-model", Key: "test-key", URL: "http://127.0.0.1:1"}, &fakeMeter{})
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/chat/completions", strings.NewReader(`{"model":"test-model"}`)))
	if w.Code != http.StatusBadGateway {
		t.Errorf("the proxy answered %d, want %d", w.Code, http.StatusBadGateway)
	}
}

// TestProxyMeters walks one task's proxy through its turns, in order: each step starts where the last left it.
func TestProxyMeters(t *testing.T) {
	const turn = `{"model":"test-model","messages":[]}`
	failed := errors.New("the API is rolling out")
	steps := []struct {
		name         string
		method, path string
		body         string
		meter        []error // what the meter answers its next calls, after which it records them
		end          bool    // whether the meter's next recorded call ends the task
		status       int     // what the provider answers, 200 for 0
		wantStatus   int
		wantSent     bool
		wantReports  int
		wantAnswer   bool // whether the provider's answer reaches the harness
	}{
		{name: "a turn", method: http.MethodPost, path: "/v1/messages", body: turn, wantStatus: http.StatusOK, wantSent: true, wantReports: 1, wantAnswer: true},
		{name: "another path", method: http.MethodPost, path: "/v1/models", body: turn, wantStatus: http.StatusNotFound},
		{name: "a read", method: http.MethodGet, path: "/v1/messages", wantStatus: http.StatusNotFound},
		{name: "another model", method: http.MethodPost, path: "/v1/messages", body: `{"model":"bigger-model"}`, wantStatus: http.StatusForbidden},
		{name: "a stream", method: http.MethodPost, path: "/v1/messages", body: `{"model":"test-model","stream":true}`, wantStatus: http.StatusBadRequest},
		{name: "not JSON", method: http.MethodPost, path: "/v1/messages", body: `model=test-model`, wantStatus: http.StatusBadRequest},
		{name: "a turn the provider fails isn't reported", method: http.MethodPost, path: "/v1/messages", body: turn, status: http.StatusInternalServerError,
			wantStatus: http.StatusInternalServerError, wantSent: true, wantAnswer: true},
		{name: "a turn whose report fails is held back", method: http.MethodPost, path: "/v1/messages", body: turn, meter: []error{failed},
			wantStatus: http.StatusServiceUnavailable, wantSent: true, wantReports: 1},
		{name: "asked again, it waits while the report still fails", method: http.MethodPost, path: "/v1/messages", body: turn, meter: []error{failed},
			wantStatus: http.StatusServiceUnavailable, wantReports: 1},
		{name: "asked again once the report goes, it gets the answer held back", method: http.MethodPost, path: "/v1/messages", body: turn,
			wantStatus: http.StatusOK, wantReports: 1, wantAnswer: true},
		{name: "the next turn goes", method: http.MethodPost, path: "/v1/messages", body: turn,
			wantStatus: http.StatusOK, wantSent: true, wantReports: 1, wantAnswer: true},
		{name: "the turn that reaches the cap answers", method: http.MethodPost, path: "/v1/messages", body: turn, end: true,
			wantStatus: http.StatusOK, wantSent: true, wantReports: 1, wantAnswer: true},
		{name: "no turn goes once the task has ended", method: http.MethodPost, path: "/v1/messages", body: turn, wantStatus: http.StatusPaymentRequired},
	}
	provider := &compressingProvider{answer: `{"usage":{"input_tokens":100,"output_tokens":10}}`}
	upstream := httptest.NewServer(provider)
	defer upstream.Close()
	meter := &fakeMeter{}
	handler, err := Proxy(Settings{Provider: "anthropic", Model: "test-model", Key: "test-key", URL: upstream.URL}, meter)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range steps {
		meter.script(s.meter, s.end)
		provider.reset(s.status)
		before := len(meter.reports())
		req := httptest.NewRequest(s.method, s.path, strings.NewReader(s.body))
		req.Header.Set("Accept-Encoding", "gzip") // as the harness's client asks
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		reports := meter.reports()[before:]
		answered := strings.Contains(w.Body.String(), `"input_tokens":100`)
		if w.Code != s.wantStatus || provider.sent() != s.wantSent || len(reports) != s.wantReports || answered != s.wantAnswer {
			t.Fatalf("%s: answered %d %q, sent on %t, reported %+v; want %d, %t, %d reports, the answer %t", s.name, w.Code, w.Body.String(),
				provider.sent(), reports, s.wantStatus, s.wantSent, s.wantReports, s.wantAnswer)
		}
		for _, u := range reports {
			if u.InputTokens != 100 || u.OutputTokens != 10 || u.Model != "test-model" {
				t.Errorf("%s: reported %+v, want the turn's tokens", s.name, u)
			}
		}
	}
	repeatedUnderItsID(t, meter.reports())
}

// repeatedUnderItsID checks TestProxyMeters' reports: the report that failed twice went a third time, as the same call,
// so that it counts once.
func repeatedUnderItsID(t *testing.T, got []agents.Usage) {
	t.Helper()
	if failedID := got[len(got)-5].ID; got[len(got)-4].ID != failedID || got[len(got)-3].ID != failedID || got[len(got)-2].ID == failedID {
		t.Errorf("reports = %+v, want the failed one repeated under its ID before the next turn's", got)
	}
}

// TestProxyStopsAtTheEndOfItsTask covers a task that ends other than at its cap, cancelled or with its token refused: the
// report of the turn on its way then learns of it, and that turn's answer is withheld, as every turn after is refused.
func TestProxyStopsAtTheEndOfItsTask(t *testing.T) {
	turns := []struct {
		name       string
		wantStatus int
		wantSent   bool
	}{
		{name: "the turn on its way is withheld", wantStatus: http.StatusPaymentRequired, wantSent: true},
		{name: "the next goes nowhere", wantStatus: http.StatusPaymentRequired},
	}
	for _, ended := range []error{agents.ErrEnded, harness.ErrRefused} {
		t.Run(ended.Error(), func(t *testing.T) {
			provider := &compressingProvider{answer: `{"usage":{"input_tokens":1}}`}
			upstream := httptest.NewServer(provider)
			defer upstream.Close()
			meter := &fakeMeter{}
			handler, err := Proxy(Settings{Provider: "openai", Model: "test-model", Key: "test-key", URL: upstream.URL}, meter)
			if err != nil {
				t.Fatal(err)
			}
			for _, turn := range turns {
				meter.script([]error{ended}, false)
				provider.reset(0)
				w := httptest.NewRecorder()
				handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/chat/completions", strings.NewReader(`{"model":"test-model"}`)))
				if w.Code != turn.wantStatus || provider.sent() != turn.wantSent || strings.Contains(w.Body.String(), "usage") {
					t.Errorf("%s: answered %d %q, sent on %t; want %d without the answer, sent on %t", turn.name, w.Code, w.Body.String(),
						provider.sent(), turn.wantStatus, turn.wantSent)
				}
			}
		})
	}
}

// TestProxyDropsAHeldAnswerForAnotherTurn covers a harness that, its turn held back, asks another once the report
// lands: the held answer answers only the turn it was held for, and the new turn goes on.
func TestProxyDropsAHeldAnswerForAnotherTurn(t *testing.T) {
	provider := &compressingProvider{answer: `{"usage":{"input_tokens":100,"output_tokens":10}}`}
	upstream := httptest.NewServer(provider)
	defer upstream.Close()
	meter := &fakeMeter{}
	handler, err := Proxy(Settings{Provider: "anthropic", Model: "test-model", Key: "test-key", URL: upstream.URL}, meter)
	if err != nil {
		t.Fatal(err)
	}
	turns := []struct {
		name       string
		body       string
		meter      []error
		wantStatus int
		wantSent   bool
	}{
		{name: "a turn whose report fails is held back", body: `{"model":"test-model","messages":[1]}`, meter: []error{errors.New("down")},
			wantStatus: http.StatusServiceUnavailable, wantSent: true},
		{name: "another turn goes on once the report lands", body: `{"model":"test-model","messages":[2]}`, wantStatus: http.StatusOK, wantSent: true},
		{name: "the first, asked again, goes on too", body: `{"model":"test-model","messages":[1]}`, wantStatus: http.StatusOK, wantSent: true},
	}
	for _, turn := range turns {
		meter.script(turn.meter, false)
		provider.reset(0)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, httptest.NewRequest(http.MethodPost, "/v1/messages", strings.NewReader(turn.body)))
		if w.Code != turn.wantStatus || provider.sent() != turn.wantSent {
			t.Errorf("%s: answered %d, sent on %t; want %d, %t", turn.name, w.Code, provider.sent(), turn.wantStatus, turn.wantSent)
		}
	}
	if got := meter.reports(); len(got) != 4 || got[0].ID != got[1].ID || got[2].ID == got[1].ID {
		t.Errorf("reports = %+v, want the failed one again, under its ID, before each later turn's own", got)
	}
}

func TestUsage(t *testing.T) {
	cost := agents.USD(124)
	tt := []struct {
		name, provider, answer string
		want                   agents.Usage
		wantErr                bool
	}{
		{name: "Anthropic's input, read from the cache, written to it, for an hour", provider: "anthropic",
			answer: `{"usage":{"input_tokens":1,"cache_creation_input_tokens":20,"cache_read_input_tokens":300,"output_tokens":4,
				"cache_creation":{"ephemeral_5m_input_tokens":15,"ephemeral_1h_input_tokens":5}}}`,
			want: agents.Usage{InputTokens: 321, CacheReadTokens: 300, CacheWriteTokens: 20, CacheWrite1hTokens: 5, OutputTokens: 4}},
		{name: "Gemini's thinking apart from its output, and its tools' input", provider: "google",
			answer: `{"usageMetadata":{"promptTokenCount":50,"cachedContentTokenCount":30,"toolUsePromptTokenCount":2,"candidatesTokenCount":6,
				"thoughtsTokenCount":7,"totalTokenCount":65}}`,
			want: agents.Usage{InputTokens: 52, CacheReadTokens: 30, OutputTokens: 13, ReasoningTokens: 7}},
		{name: "Gemini's thinking in its output", provider: "google",
			answer: `{"usageMetadata":{"promptTokenCount":5,"candidatesTokenCount":13,"thoughtsTokenCount":7,"totalTokenCount":18}}`,
			want:   agents.Usage{InputTokens: 5, OutputTokens: 13, ReasoningTokens: 7}},
		{name: "OpenAI's cache, and thinking", provider: "openai",
			answer: `{"usage":{"prompt_tokens":100,"completion_tokens":9,"total_tokens":109,"prompt_tokens_details":{"cached_tokens":40,
				"cache_write_tokens":30},"completion_tokens_details":{"reasoning_tokens":5}}}`,
			want: agents.Usage{InputTokens: 100, CacheReadTokens: 40, CacheWriteTokens: 30, OutputTokens: 9, ReasoningTokens: 5}},
		{name: "DeepSeek's cache hits", provider: "deepseek",
			answer: `{"usage":{"prompt_tokens":8,"completion_tokens":9,"total_tokens":17,"prompt_cache_hit_tokens":6,"prompt_cache_miss_tokens":2}}`,
			want:   agents.Usage{InputTokens: 8, CacheReadTokens: 6, OutputTokens: 9}},
		{name: "xAI's thinking apart from its output, and its cost", provider: "xai",
			answer: `{"usage":{"prompt_tokens":8,"completion_tokens":9,"total_tokens":20,"completion_tokens_details":{"reasoning_tokens":3},
				"cost_in_usd_ticks":1234567}}`,
			want: agents.Usage{InputTokens: 8, OutputTokens: 12, ReasoningTokens: 3, ProviderCost: &cost}},
		{name: "xAI's thinking in its output", provider: "xai",
			answer: `{"usage":{"prompt_tokens":8,"completion_tokens":9,"total_tokens":17,"completion_tokens_details":{"reasoning_tokens":3}}}`,
			want:   agents.Usage{InputTokens: 8, OutputTokens: 9, ReasoningTokens: 3}},
		{name: "parts past their whole", provider: "openai",
			answer: `{"usage":{"prompt_tokens":10,"completion_tokens":2,"prompt_tokens_details":{"cached_tokens":8,"cache_write_tokens":5},
				"completion_tokens_details":{"reasoning_tokens":3}}}`,
			want: agents.Usage{InputTokens: 10, CacheReadTokens: 8, CacheWriteTokens: 2, OutputTokens: 2, ReasoningTokens: 2}},
		{name: "no usage", provider: "openai", answer: `{"choices":[]}`},
		{name: "not JSON", provider: "openai", answer: `not JSON`, wantErr: true},
	}
	for _, tc := range tt {
		got, err := usage(tc.provider, []byte(tc.answer))
		if !reflect.DeepEqual(got, tc.want) || (err != nil) != tc.wantErr {
			t.Errorf("%s: usage = %+v, %v; want %+v", tc.name, got, err, tc.want)
		}
	}
}

// fakeMeter records the reports it takes, answering as its script says.
type fakeMeter struct {
	mu   sync.Mutex
	got  []agents.Usage
	errs []error
	end  bool
}

// script has the meter fail its next calls with errs, and then end the task on the next it records, when end.
func (f *fakeMeter) script(errs []error, end bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.errs, f.end = errs, end
}

func (f *fakeMeter) RecordSpend(_ context.Context, u agents.Usage) (agents.Spend, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.got = append(f.got, u)
	if len(f.errs) > 0 {
		err := f.errs[0]
		f.errs = f.errs[1:]
		return agents.Spend{}, err
	}
	return agents.Spend{InputTokens: u.InputTokens, OutputTokens: u.OutputTokens, Ended: f.end}, nil
}

// reports are the reports the meter took, in order.
func (f *fakeMeter) reports() []agents.Usage {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]agents.Usage(nil), f.got...)
}

// compressingProvider answers each request with its status and answer, compressed when the request asks for that, as
// providers do.
type compressingProvider struct {
	mu     sync.Mutex
	status int
	asked  bool
	answer string
}

// reset forgets what the provider was sent, and has it answer status next, 200 for 0.
func (p *compressingProvider) reset(status int) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.status, p.asked = max(status, http.StatusOK), false
}

// sent reports whether a request reached the provider since its reset.
func (p *compressingProvider) sent() bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.asked
}

func (p *compressingProvider) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	p.asked = true
	status := max(p.status, http.StatusOK)
	p.mu.Unlock()
	if !strings.Contains(r.Header.Get("Accept-Encoding"), "gzip") {
		w.WriteHeader(status)
		_, _ = io.WriteString(w, p.answer) // the test fails on what the proxy reads
		return
	}
	w.Header().Set("Content-Encoding", "gzip")
	w.WriteHeader(status)
	z := gzip.NewWriter(w)
	_, _ = io.WriteString(z, p.answer) // as above
	_ = z.Close()                      // as above
}
