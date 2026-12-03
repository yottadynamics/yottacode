package adapter

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strings"
)

// Wire tool names.
//
// yottacode identifies tools internally by names such as
// `mcp/github/list_issues`. Every model provider validates function names
// against (a subset of) ^[a-zA-Z0-9_-]{1,64}$, so those internal names cannot
// go on the wire as-is: one illegal name makes the provider reject the whole
// request. The wire-name codec below is the single place that translates, so
// permissions, dispatch and session history keep exact internal names.
//
// Rules:
//   - A name that is already wire-safe is sent unchanged (built-in tools such
//     as read_file are byte-identical, which keeps prompt caches stable).
//   - Any other name becomes <sanitized prefix>_<8 hex of sha256(name)>. The
//     hash makes the alias unique where plain "/ -> _" replacement would
//     collide (mcp/a_b/c vs mcp/a/b_c), and because it depends only on the
//     name, the alias is identical on every turn, so replayed history matches
//     the original declaration.

const (
	maxWireNameLen = 64
	wireHashLen    = 8
)

func isWireNameRune(r rune) bool {
	return (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-'
}

func wireNameSafe(name string) bool {
	if name == "" || len(name) > maxWireNameLen {
		return false
	}
	for _, r := range name {
		if !isWireNameRune(r) {
			return false
		}
	}
	return true
}

// wireName returns the provider-safe alias for an internal tool name.
func wireName(name string) string {
	if wireNameSafe(name) {
		return name
	}
	sum := sha256.Sum256([]byte(name))
	suffix := "_" + hex.EncodeToString(sum[:])[:wireHashLen]
	var b strings.Builder
	for _, r := range name {
		if isWireNameRune(r) {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	prefix := b.String()
	if limit := maxWireNameLen - len(suffix); len(prefix) > limit {
		prefix = prefix[:limit]
	}
	return prefix + suffix
}

// wireNameClient wraps a Client so every provider sees wire-safe tool names
// while the agent loop only ever sees internal names.
type wireNameClient struct {
	inner Client
}

func withWireNames(c Client) Client { return &wireNameClient{inner: c} }

func (w *wireNameClient) Profile() ProviderProfile { return w.inner.Profile() }

// Model forwards the wrapped adapter's model tag so the wrapper stays
// transparent to callers that probe for it. Adapters without a Model()
// method report "".
func (w *wireNameClient) Model() string {
	if m, ok := w.inner.(interface{ Model() string }); ok {
		return m.Model()
	}
	return ""
}

func (w *wireNameClient) ChatStream(ctx context.Context, messages []Message, tools []Tool) <-chan StreamEvent {
	outTools, outMsgs, reverse, err := encodeWireNames(messages, tools)
	if err != nil {
		ch := make(chan StreamEvent, 1)
		ch <- StreamEvent{Kind: EventErr, Err: err}
		close(ch)
		return ch
	}
	in := w.inner.ChatStream(ctx, outMsgs, outTools)
	if len(reverse) == 0 {
		return in
	}
	out := make(chan StreamEvent)
	go func() {
		defer close(out)
		for ev := range in {
			if ev.Kind == EventDone && ev.Final != nil {
				ev.Final = decodeWireNames(ev.Final, reverse)
			}
			select {
			case out <- ev:
			case <-ctx.Done():
				go func() {
					for range in {
					}
				}()
				return
			}
		}
	}()
	return out
}

// encodeWireNames aliases tool declarations and replayed tool calls. reverse
// maps alias -> internal name for the declared tools whose name changed. When
// nothing needs translating the inputs are returned untouched. Inputs are
// never mutated.
func encodeWireNames(messages []Message, tools []Tool) ([]Tool, []Message, map[string]string, error) {
	var reverse map[string]string
	outTools := tools
	if len(tools) > 0 {
		seen := make(map[string]string, len(tools))
		copied := false
		for i, t := range tools {
			alias := wireName(t.Name)
			if prev, dup := seen[alias]; dup && prev != t.Name {
				return nil, nil, nil, fmt.Errorf("tool names %q and %q map to the same provider-safe name %q", prev, t.Name, alias)
			}
			seen[alias] = t.Name
			if alias == t.Name {
				continue
			}
			if !copied {
				outTools = append([]Tool(nil), tools...)
				copied = true
				reverse = make(map[string]string)
			}
			outTools[i].Name = alias
			reverse[alias] = t.Name
		}
	}

	outMsgs := messages
	copied := false
	for i, m := range messages {
		changed := false
		for _, tc := range m.ToolCalls {
			if wireName(tc.Name) != tc.Name {
				changed = true
				break
			}
		}
		if !changed {
			continue
		}
		if !copied {
			outMsgs = append([]Message(nil), messages...)
			copied = true
		}
		calls := append([]ToolCall(nil), m.ToolCalls...)
		for j := range calls {
			calls[j].Name = wireName(calls[j].Name)
		}
		outMsgs[i].ToolCalls = calls
	}
	return outTools, outMsgs, reverse, nil
}

// decodeWireNames restores internal names on a completed assistant message.
// Names not in reverse (built-ins, or a name the model invented) pass through
// unchanged so the agent loop reports them as unknown tools as before.
func decodeWireNames(m *Message, reverse map[string]string) *Message {
	need := false
	for _, tc := range m.ToolCalls {
		if _, ok := reverse[tc.Name]; ok {
			need = true
			break
		}
	}
	if !need {
		return m
	}
	cp := *m
	cp.ToolCalls = append([]ToolCall(nil), m.ToolCalls...)
	for i := range cp.ToolCalls {
		if orig, ok := reverse[cp.ToolCalls[i].Name]; ok {
			cp.ToolCalls[i].Name = orig
		}
	}
	return &cp
}
