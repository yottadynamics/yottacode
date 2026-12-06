package tui

import (
	"strings"
	"testing"

	"github.com/yottadynamics/yottacode/internal/config"
)

func TestHandleSetupDoneEmbeddingGuidance(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	for _, tc := range []struct {
		name, before, after, model, endpoint string
		wantReindex                          bool
	}{
		{name: "unchanged", before: "auto", after: "auto"},
		{name: "enabled", before: "bm25", after: "auto", wantReindex: true},
		{name: "model changed", before: "auto", after: "auto", model: "all-minilm", wantReindex: true},
		{name: "destination changed", before: "auto", after: "auto", endpoint: "http://localhost:11434", wantReindex: true},
		{name: "disabled", before: "auto", after: "bm25"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			before, after := config.Default(), config.Default()
			before.Retrieval.Strategy, after.Retrieval.Strategy = tc.before, tc.after
			if tc.model != "" {
				after.Retrieval.EmbeddingModel = tc.model
			}
			after.Retrieval.EmbeddingEndpoint = tc.endpoint
			if err := config.Save(after, ""); err != nil {
				t.Fatal(err)
			}
			got, _ := handleSetupDone(Model{fileCfg: before, transcript: &strings.Builder{}}, setupDoneMsg{})
			out := strings.Join(got.historyLines, "\n")
			if got.fileCfg.Retrieval != after.Retrieval || !strings.Contains(out, "restart") || strings.Contains(out, "/memory reindex") != tc.wantReindex {
				t.Fatalf("unexpected config or guidance: %+v, %q", got.fileCfg.Retrieval, out)
			}
		})
	}
}
