package adapter

import (
	"bytes"
	"context"
	"io"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// geminiRetryBackoffs is the wait before each retry when the server doesn't
// say how long to wait; len() is the number of retries (so 3 attempts in all).
// A var so tests can shrink it.
var geminiRetryBackoffs = []time.Duration{1 * time.Second, 3 * time.Second}

// geminiMaxRetryWait bounds how long a server-requested wait may be before we
// stop retrying and surface the error. A 429 that says "retry in 3h" is a
// quota wall, not a blip; sleeping on it would just look like a hang.
const geminiMaxRetryWait = 30 * time.Second

// geminiRetryable reports whether an HTTP status is worth retrying: rate
// limiting and transient server-side failures. Other 4xx (bad request, auth,
// permission) will fail identically every time.
func geminiRetryable(status int) bool {
	switch status {
	case http.StatusTooManyRequests, http.StatusInternalServerError,
		http.StatusBadGateway, http.StatusServiceUnavailable, http.StatusGatewayTimeout:
		return true
	}
	return false
}

var geminiRetryDelayRE = regexp.MustCompile(`(?:"retryDelay"\s*:\s*"|Please retry in\s+)([0-9]+(?:\.[0-9]+)?)s`)

// geminiServerWait extracts how long the server asked us to wait, from the
// Retry-After header (seconds or HTTP date) or, for Gemini's quota errors, the
// RetryInfo "retryDelay" / "Please retry in Ns" hint in the body.
func geminiServerWait(h http.Header, body []byte, now time.Time) (time.Duration, bool) {
	if v := strings.TrimSpace(h.Get("Retry-After")); v != "" {
		if secs, err := strconv.ParseFloat(v, 64); err == nil && secs >= 0 {
			return time.Duration(secs * float64(time.Second)), true
		}
		if t, err := http.ParseTime(v); err == nil {
			if d := t.Sub(now); d > 0 {
				return d, true
			}
			return 0, true
		}
	}
	if m := geminiRetryDelayRE.FindSubmatch(body); m != nil {
		if secs, err := strconv.ParseFloat(string(m[1]), 64); err == nil {
			return time.Duration(secs * float64(time.Second)), true
		}
	}
	return 0, false
}

// doWithRetry sends the request built by build, retrying transport errors and
// retryable statuses before any response is streamed. It returns the final
// response (which may still be an error status, with its body intact for the
// caller to format) or an error. A cancelled ctx is never retried.
//
// Retrying here is safe because nothing has been emitted to the caller yet; a
// failure after the stream starts is the loop's business, not ours.
func (g *geminiAdapter) doWithRetry(ctx context.Context, build func() (*http.Request, error)) (*http.Response, error) {
	for attempt := 0; ; attempt++ {
		req, err := build()
		if err != nil {
			return nil, err
		}
		resp, err := g.httpClient.Do(req)
		last := attempt >= len(geminiRetryBackoffs)
		if err != nil {
			if last || ctx.Err() != nil {
				return nil, err
			}
			if werr := sleepCtx(ctx, geminiRetryBackoffs[attempt]); werr != nil {
				return nil, werr // cancelled while backing off
			}
			continue
		}
		if !geminiRetryable(resp.StatusCode) || last {
			return resp, nil
		}
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		wait := geminiRetryBackoffs[attempt]
		if d, ok := geminiServerWait(resp.Header, body, time.Now()); ok {
			if d > geminiMaxRetryWait {
				resp.Body = io.NopCloser(bytes.NewReader(body))
				return resp, nil // quota wall: let the caller report it
			}
			wait = max(d, wait)
		}
		if werr := sleepCtx(ctx, wait); werr != nil {
			return nil, werr // cancelled while backing off
		}
	}
}
