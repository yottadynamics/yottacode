package catalog

import "testing"

func TestRetainModelsDevFloor(t *testing.T) {
	const gemini = "gemini-2.5-pro"
	const deepseek = "deepseek-ai/deepseek-v4-pro"
	old := modelsDevModel{Limit: modelsDevLimit{Context: 100}}
	current := modelsDevModel{Limit: modelsDevLimit{Context: 200}}
	previous := modelsDevCatalog{
		"google-vertex": {Models: map[string]modelsDevModel{gemini: old, "unrelated": old}},
		"nvidia":        {Models: map[string]modelsDevModel{deepseek: old}},
	}
	fresh := modelsDevCatalog{
		"google-vertex": {},
		"nvidia":        {Models: map[string]modelsDevModel{deepseek: current}},
	}
	retainModelsDevFloor(fresh, previous)
	if got := fresh["google-vertex"].Models; len(got) != 1 || got[gemini] != old {
		t.Fatalf("expected only the omitted compatibility entry, got %+v", got)
	}
	if got := fresh["nvidia"].Models[deepseek]; got != current {
		t.Fatalf("expected fresh metadata to win, got %+v", got)
	}
}
