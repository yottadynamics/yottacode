package adapter

import (
	"context"
	"io"
	"strings"
	"testing"
)

const sseChunk = `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"t","choices":[{"index":0,"delta":{"content":"hi"},"finish_reason":null}]}` + "\n\n"
const sseStop = `data: {"id":"c1","object":"chat.completion.chunk","created":1,"model":"t","choices":[{"index":0,"delta":{},"finish_reason":"stop"}]}` + "\n\n"

// NVIDIA NIM emits keepalive-style events with no data payload. openai-go
// json.Unmarshal's every dispatched event, which used to end the turn with a
// bare "unexpected end of JSON input".
func TestChatStream_EmptySSEEventsAreIgnored(t *testing.T) {
	cases := map[string]string{
		"stray blank line":  sseChunk + "\n" + sseStop + "data: [DONE]\n\n",
		"empty data line":   sseChunk + "data:\n\n" + sseStop + "data: [DONE]\n\n",
		"comment keepalive": sseChunk + ": keepalive\n\n" + sseStop + "data: [DONE]\n\n",
		"crlf blank events": strings.ReplaceAll(sseChunk+"\n"+"data: \n\n"+sseStop+"data: [DONE]\n\n", "\n", "\r\n"),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			srv := mockServer(t, body)
			ad := newChatAdapter(Config{BaseURL: srv.URL, APIKey: "k", Model: "t"})
			tokens, _, final, errs := drainEvents(ad.ChatStream(context.Background(), []Message{{Role: RoleUser, Content: "x"}}, nil))
			if len(errs) != 0 {
				t.Fatalf("unexpected errors: %v", errs)
			}
			if final == nil || strings.Join(tokens, "") != "hi" {
				t.Fatalf("tokens=%v final=%v", tokens, final)
			}
		})
	}
}

func TestSSEFilterBody_PassesDataEventsThroughVerbatim(t *testing.T) {
	in := sseChunk + sseStop + "data: [DONE]\n\n"
	got, err := io.ReadAll(newSSEFilterBody(io.NopCloser(strings.NewReader(in))))
	if err != nil || string(got) != in {
		t.Fatalf("got %q err %v", got, err)
	}
}
