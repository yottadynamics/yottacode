package adapter

import (
	"context"
	"maps"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func fastGeminiRetries(t *testing.T) {
	t.Helper()
	old := geminiRetryBackoffs
	geminiRetryBackoffs = []time.Duration{time.Millisecond, time.Millisecond}
	t.Cleanup(func() { geminiRetryBackoffs = old })
}

// statusSequenceServer answers the first len(statuses) requests with those
// statuses (and optional headers/body) and every later request with a valid
// SSE reply. It counts requests.
func statusSequenceServer(t *testing.T, statuses []int, header http.Header, errBody string) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var n atomic.Int32
	ok := geminiSSEBody(`{"candidates":[{"content":{"parts":[{"text":"hi"}],"role":"model"},"finishReason":"STOP"}]}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		i := int(n.Add(1)) - 1
		if i < len(statuses) {
			maps.Copy(w.Header(), header)
			w.WriteHeader(statuses[i])
			_, _ = w.Write([]byte(errBody))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte(ok))
	}))
	t.Cleanup(srv.Close)
	return srv, &n
}

func runGemini(t *testing.T, srv *httptest.Server, ctx context.Context) (string, []error) {
	t.Helper()
	ad := newGeminiAdapter(Config{BaseURL: srv.URL, APIKey: "k", Model: "gemini-2.5-flash"})
	tokens, _, _, errs := drainEvents(ad.ChatStream(ctx, []Message{{Role: RoleUser, Content: "q"}}, nil))
	return strings.Join(tokens, ""), errs
}

func TestGeminiRetry_RecoversFromTransientStatuses(t *testing.T) {
	fastGeminiRetries(t)
	for _, st := range []int{429, 500, 502, 503, 504} {
		srv, n := statusSequenceServer(t, []int{st, st}, nil, `{"error":{"message":"busy","status":"UNAVAILABLE"}}`)
		got, errs := runGemini(t, srv, context.Background())
		if len(errs) != 0 || got != "hi" {
			t.Errorf("status %d: got %q errs %v; want recovery", st, got, errs)
		}
		if n.Load() != 3 {
			t.Errorf("status %d: %d requests, want 3", st, n.Load())
		}
	}
}

func TestGeminiRetry_GivesUpAfterBudgetWithOriginalError(t *testing.T) {
	fastGeminiRetries(t)
	srv, n := statusSequenceServer(t, []int{503, 503, 503, 503}, nil,
		`{"error":{"message":"The model is overloaded.","status":"UNAVAILABLE"}}`)
	_, errs := runGemini(t, srv, context.Background())
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "HTTP 503 UNAVAILABLE: The model is overloaded.") {
		t.Fatalf("want the formatted 503 error, got %v", errs)
	}
	if n.Load() != 3 {
		t.Errorf("%d requests, want exactly 3 (1 + 2 retries)", n.Load())
	}
}

func TestGeminiRetry_DoesNotRetryClientErrors(t *testing.T) {
	fastGeminiRetries(t)
	for _, st := range []int{400, 401, 403, 404} {
		srv, n := statusSequenceServer(t, []int{st, st, st}, nil, `{"error":{"message":"nope","status":"X"}}`)
		_, errs := runGemini(t, srv, context.Background())
		if len(errs) != 1 || n.Load() != 1 {
			t.Errorf("status %d: errs=%v requests=%d; want one error, one request", st, errs, n.Load())
		}
	}
}

// A quota wall (server says to wait far longer than a blip) must surface
// immediately, with the server's own message intact, instead of sleeping.
func TestGeminiRetry_LongServerWaitFailsFast(t *testing.T) {
	fastGeminiRetries(t)
	cases := map[string]struct {
		header http.Header
		body   string
	}{
		"Retry-After header": {http.Header{"Retry-After": {"3600"}}, `{"error":{"message":"Quota exceeded.","status":"RESOURCE_EXHAUSTED"}}`},
		"body retryDelay":    {nil, `{"error":{"message":"Quota exceeded.","status":"RESOURCE_EXHAUSTED","details":[{"retryDelay":"7200s"}]}}`},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			srv, n := statusSequenceServer(t, []int{429, 429, 429}, tc.header, tc.body)
			start := time.Now()
			_, errs := runGemini(t, srv, context.Background())
			if len(errs) != 1 || !strings.Contains(errs[0].Error(), "RESOURCE_EXHAUSTED: Quota exceeded.") {
				t.Fatalf("want the quota error, got %v", errs)
			}
			if n.Load() != 1 || time.Since(start) > 2*time.Second {
				t.Errorf("requests=%d elapsed=%s; want 1 request, no sleeping", n.Load(), time.Since(start))
			}
		})
	}
}

func TestGeminiRetry_HonoursShortServerWait(t *testing.T) {
	fastGeminiRetries(t)
	srv, n := statusSequenceServer(t, []int{429}, http.Header{"Retry-After": {"0.15"}}, `{"error":{"message":"slow down","status":"RESOURCE_EXHAUSTED"}}`)
	start := time.Now()
	got, errs := runGemini(t, srv, context.Background())
	if len(errs) != 0 || got != "hi" || n.Load() != 2 {
		t.Fatalf("got %q errs %v requests %d", got, errs, n.Load())
	}
	if time.Since(start) < 140*time.Millisecond {
		t.Errorf("retried after %s; Retry-After of 150ms was ignored", time.Since(start))
	}
}

func TestGeminiRetry_CancelDuringBackoffIsACancel(t *testing.T) {
	old := geminiRetryBackoffs
	geminiRetryBackoffs = []time.Duration{10 * time.Second, 10 * time.Second}
	t.Cleanup(func() { geminiRetryBackoffs = old })
	srv, n := statusSequenceServer(t, []int{503, 503, 503}, nil, `{"error":{"message":"busy"}}`)
	ctx, cancel := context.WithCancel(context.Background())
	go func() { time.Sleep(50 * time.Millisecond); cancel() }()
	start := time.Now()
	_, errs := runGemini(t, srv, ctx)
	if time.Since(start) > 3*time.Second {
		t.Fatalf("cancel not honoured during backoff (%s)", time.Since(start))
	}
	if len(errs) != 1 || !strings.Contains(errs[0].Error(), "context canceled") {
		t.Errorf("want a cancel error, got %v", errs)
	}
	if n.Load() != 1 {
		t.Errorf("%d requests; cancel should stop further attempts", n.Load())
	}
}

func TestGeminiRetry_RetriesTransportErrors(t *testing.T) {
	fastGeminiRetries(t)
	var n atomic.Int32
	ok := geminiSSEBody(`{"candidates":[{"content":{"parts":[{"text":"hi"}],"role":"model"},"finishReason":"STOP"}]}`)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if n.Add(1) == 1 {
			// Drop the connection without a response.
			hj, _ := w.(http.Hijacker)
			conn, _, _ := hj.Hijack()
			conn.Close()
			return
		}
		_, _ = w.Write([]byte(ok))
	}))
	t.Cleanup(srv.Close)
	got, errs := runGemini(t, srv, context.Background())
	if len(errs) != 0 || got != "hi" || n.Load() != 2 {
		t.Errorf("got %q errs %v requests %d; want recovery on 2nd request", got, errs, n.Load())
	}
}

func TestGeminiServerWait(t *testing.T) {
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	date := now.Add(20 * time.Second).UTC().Format(http.TimeFormat)
	cases := []struct {
		name   string
		header http.Header
		body   string
		want   time.Duration
		ok     bool
	}{
		{"seconds", http.Header{"Retry-After": {"7"}}, "", 7 * time.Second, true},
		{"fractional", http.Header{"Retry-After": {"1.5"}}, "", 1500 * time.Millisecond, true},
		{"http date", http.Header{"Retry-After": {date}}, "", 20 * time.Second, true},
		{"past date", http.Header{"Retry-After": {now.Add(-time.Hour).UTC().Format(http.TimeFormat)}}, "", 0, true},
		{"body retryDelay", nil, `{"retryDelay": "12s"}`, 12 * time.Second, true},
		{"body prose", nil, `Please retry in 3.5s.`, 3500 * time.Millisecond, true},
		{"nothing", nil, `{"error":{}}`, 0, false},
		{"garbage header falls to body", http.Header{"Retry-After": {"soon"}}, `"retryDelay":"2s"`, 2 * time.Second, true},
	}
	for _, tc := range cases {
		got, ok := geminiServerWait(tc.header, []byte(tc.body), now)
		if got != tc.want || ok != tc.ok {
			t.Errorf("%s: got (%s, %v) want (%s, %v)", tc.name, got, ok, tc.want, tc.ok)
		}
	}
}
