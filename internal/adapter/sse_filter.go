package adapter

import (
	"bufio"
	"bytes"
	"io"
	"net/http"
	"strings"
)

// dropEmptySSEMiddleware removes SSE events that carry no data payload from
// text/event-stream responses before openai-go's decoder sees them.
//
// openai-go's ssestream dispatches an event on every blank line and
// json.Unmarshal's its data unconditionally, so a stray blank line, an
// empty "data:" line, or a comment-only block (all legal keepalives per the
// SSE spec, and which NVIDIA NIM emits) surfaces as the bare turn-ending
// error "unexpected end of JSON input". The spec says events with an empty
// data buffer are not dispatched, so dropping them is behavior-preserving.
func dropEmptySSEMiddleware(req *http.Request, next func(*http.Request) (*http.Response, error)) (*http.Response, error) {
	resp, err := next(req)
	if err != nil || resp == nil || resp.Body == nil {
		return resp, err
	}
	if !strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "text/event-stream") {
		return resp, err
	}
	resp.Body = newSSEFilterBody(resp.Body)
	return resp, nil
}

type sseFilterBody struct {
	src io.Closer
	br  *bufio.Reader
	out bytes.Buffer // filtered bytes ready to hand to the caller
	err error        // terminal read error from the source
}

func newSSEFilterBody(rc io.ReadCloser) *sseFilterBody {
	return &sseFilterBody{src: rc, br: bufio.NewReader(rc)}
}

func (b *sseFilterBody) Close() error { return b.src.Close() }

func (b *sseFilterBody) Read(p []byte) (int, error) {
	for b.out.Len() == 0 {
		if b.err != nil {
			return 0, b.err
		}
		b.fill()
	}
	return b.out.Read(p)
}

// fill reads one SSE event block (up to and including its terminating blank
// line, or EOF) and appends it to out unless it has no data payload.
func (b *sseFilterBody) fill() {
	var block bytes.Buffer
	hasData := false
	for {
		line, err := b.br.ReadBytes('\n')
		block.Write(line)
		trimmed := bytes.TrimRight(line, "\r\n")
		if len(trimmed) == 0 && len(line) > 0 {
			break // blank line: event terminator
		}
		if rest, ok := bytes.CutPrefix(trimmed, []byte("data:")); ok && len(bytes.TrimSpace(rest)) > 0 {
			hasData = true
		}
		if err != nil {
			b.err = err
			// Unterminated trailing block: pass through untouched.
			b.out.Write(block.Bytes())
			return
		}
	}
	if hasData {
		b.out.Write(block.Bytes())
	}
}
