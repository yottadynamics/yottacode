package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yottadynamics/yottacode/internal/cli"
	"github.com/yottadynamics/yottacode/internal/config"
)

func TestFreshCloudSetupAndFirstReadOnlyTask(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Chdir(t.TempDir())
	for _, key := range []string{cli.EnvBaseURL, cli.EnvModel, cli.EnvProvider, cli.EnvAPIKey} {
		t.Setenv(key, "")
	}
	t.Setenv("OPENROUTER_API_KEY", "test-only-key")
	runCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var ollamaCalls atomic.Int32
	offline := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		ollamaCalls.Add(1)
		http.Error(w, "Ollama unavailable", http.StatusServiceUnavailable)
	}))
	defer offline.Close()
	t.Setenv("OLLAMA_HOST", offline.URL)

	setup := newCLI()
	setup.SetOut(&strings.Builder{})
	setup.SetArgs([]string{"setup", "-y", "--provider", "openrouter", "--active", "openrouter:fixture/read-only"})
	if err := setup.Execute(); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadDefault()
	if err != nil || cfg.Active.Provider != "openrouter" || cfg.Active.DefaultModel != "fixture/read-only" || cfg.Retrieval.Strategy != "bm25" || len(cfg.Providers) != 1 {
		t.Fatalf("fresh cloud setup: active=%+v retrieval=%+v providers=%d err=%v", cfg.Active, cfg.Retrieval, len(cfg.Providers), err)
	}
	const contents = "Setup smoke-test fixture: 7946\n"
	if err := os.WriteFile("fixture.txt", []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	var turns atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet && r.URL.Path == "/v1/models" {
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"data":[{"id":"fixture/read-only"}]}`)
			return
		}
		if r.Method != http.MethodPost || r.URL.Path != "/v1/chat/completions" || r.Header.Get("Authorization") != "Bearer test-only-key" {
			t.Errorf("unexpected provider call: %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		// Keep content flexible: adapters may send text parts rather than a string.
		var raw struct {
			Model    string
			Messages []struct {
				Role    string
				Content json.RawMessage
			}
		}
		if err := json.NewDecoder(r.Body).Decode(&raw); err != nil || raw.Model != "fixture/read-only" {
			t.Errorf("provider did not receive the saved model: %q, err=%v", raw.Model, err)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		chunk := func(delta, finish string) {
			fmt.Fprintf(w, "data: {\"id\":\"test\",\"object\":\"chat.completion.chunk\",\"created\":1,\"model\":\"fixture/read-only\",\"choices\":[{\"index\":0,\"delta\":%s,\"finish_reason\":%s}]}\n\n", delta, finish)
		}
		switch turns.Add(1) {
		case 1:
			chunk(`{"role":"assistant","tool_calls":[{"index":0,"id":"read1","type":"function","function":{"name":"read_file","arguments":"{\"path\":\"fixture.txt\"}"}}]}`, `null`)
			chunk(`{}`, `"tool_calls"`)
		case 2:
			seen := false
			for _, msg := range raw.Messages {
				seen = seen || msg.Role == "tool" && strings.Contains(string(msg.Content), "Setup smoke-test fixture: 7946")
			}
			if !seen {
				t.Error("fake provider did not receive the result of the read-only task")
			}
			chunk(`{"role":"assistant","content":"Read complete."}`, `"stop"`)
		default:
			t.Error("unexpected extra chat turn")
		}
		fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer provider.Close()

	run := newCLI()
	// Only the network destination is overridden; the saved profile supplies the model and key env.
	run.SetArgs([]string{"run", "--base-url", provider.URL + "/v1", "Read fixture.txt without editing it."})
	if err := run.ExecuteContext(runCtx); err != nil {
		t.Fatal(err)
	}
	if turns.Load() != 2 || ollamaCalls.Load() != 0 {
		t.Fatalf("requests: chat=%d, Ollama=%d", turns.Load(), ollamaCalls.Load())
	}
	if got, err := os.ReadFile("fixture.txt"); err != nil || string(got) != contents {
		t.Fatalf("fixture changed: %q, %v", got, err)
	}
}
