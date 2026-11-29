package config

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
	"testing"
	"time"
)

// realAPISample is the id list the NVIDIA endpoint actually returned for this
// account, so the filter is tested against reality rather than invented ids.
var realAPISample = []string{
	"bigcode/starcoder2-15b",
	"fastino/gliner2-pii",
	"google/gemma-3-12b-it",
	"google/gemma-3-4b-it",
	"google/gemma-4-31b-it",
	"meta/muse-glimmer-30b",
	"minimaxai/minimax-m3.1-flash",
	"mistralai/mistral-large-4-1t-a52b",
	"moonshotai/kimi-k3.1-pro",
	"nvidia/ai-synthetic-video-detector",
	"nvidia/cosmos-reason2-8b",
	"nvidia/embed-qa-4",
	"nvidia/ising-calibration-1.5-31b",
	"nvidia/llama-3.1-nemoguard-8b-topic-control",
	"nvidia/llama-3.1-nemotron-safety-guard-8b-v3",
	"nvidia/llama-3.2-nemoretriever-1b-vlm-embed-v1",
	"nvidia/llama-3.2-nv-embedqa-1b-v1",
	"nvidia/nemotron-3-nano-omni-30b-a3b-reasoning",
	"nvidia/nemotron-3-ultra-550b-a55b",
	"nvidia/nemotron-3.5-bolt-e4b",
	"nvidia/nemotron-3.5-content-safety",
	"nvidia/nemotron-3.5-embed-1b",
	"nvidia/nemotron-3.5-embed-8b",
	"nvidia/nemotron-3.5-lightning-30b-a3b",
	"nvidia/nemotron-3.5-super-vl-120b-a12b",
	"nvidia/nv-embedqa-mistral-7b-v2",
	"nvidia/nvclip",
	"nvidia/riva-translate-4b-instruct-v2",
	"poolside/laguna-xs-2.1",
	"snowflake/arctic-embed-l",
	"stepfun-ai/step-5-preview",
	"z-ai/glm-5.3-flash",
}

func TestBuildCatalogFiltersNonChatModels(t *testing.T) {
	chat, skipped := BuildCatalog(realAPISample)
	if len(chat) == 0 {
		t.Fatal("no chat models survived the filter")
	}
	if len(chat)+len(skipped) != len(realAPISample) {
		t.Fatalf("lost ids: %d chat + %d skipped != %d", len(chat), len(skipped), len(realAPISample))
	}
	for _, m := range chat {
		if !IsChatCapable(m.ID) {
			t.Fatalf("non-chat model in the picker: %s", m.ID)
		}
	}
	// The obviously unusable ones must be gone.
	banned := []string{"embed", "guard", "safety", "nvclip", "retriever", "detector", "gliner", "translate"}
	for _, m := range chat {
		for _, b := range banned {
			if strings.Contains(strings.ToLower(m.ID), b) {
				t.Fatalf("%q should have been filtered (%s)", m.ID, b)
			}
		}
	}
	// And the real coding models must survive.
	for _, want := range []string{
		"nvidia/nemotron-3-ultra-550b-a55b",
		"moonshotai/kimi-k3.1-pro",
		"bigcode/starcoder2-15b",
		"nvidia/nemotron-3.5-lightning-30b-a3b",
	} {
		found := false
		for _, m := range chat {
			if m.ID == want {
				found = true
			}
		}
		if !found {
			t.Fatalf("chat model %q was filtered out", want)
		}
	}
}

func TestBuildCatalogNamesAreHuman(t *testing.T) {
	chat, _ := BuildCatalog(realAPISample)
	for _, m := range chat {
		if m.Name == "" {
			t.Fatalf("%s has no display name", m.ID)
		}
		if strings.Contains(m.Name, "/") {
			t.Fatalf("display name still looks like an API id: %q", m.Name)
		}
		if strings.Contains(m.Name, "-") {
			t.Fatalf("display name keeps raw hyphens: %q", m.Name)
		}
		if m.Provider == "" || m.Provider == "custom" {
			t.Fatalf("%s has no provider label", m.ID)
		}
	}
	// Spot-check the prettifier.
	cases := map[string]string{
		"nvidia/nemotron-3-ultra-550b-a55b": "Nemotron 3 Ultra 550B A55B",
		"moonshotai/kimi-k3.1-pro":          "Kimi K3.1 Pro",
		"z-ai/glm-5.3-flash":                "Glm 5.3 Flash",
		"google/gemma-4-31b-it":             "Gemma 4 31B",
	}
	byID := map[string]Model{}
	for _, m := range chat {
		byID[m.ID] = m
	}
	for id, want := range cases {
		if byID[id].Name != want {
			t.Errorf("%s -> %q, want %q", id, byID[id].Name, want)
		}
	}
}

// TestPrettifyLeavesFamilyCodesAlone guards the two naming defects seen on a
// real endpoint: "starcoder2" became "STARCODER2" and "reason2" became
// "REASON2".
func TestPrettifyLeavesFamilyCodesAlone(t *testing.T) {
	cases := map[string]string{
		"bigcode/starcoder2-15b":                        "Starcoder2 15B",
		"nvidia/cosmos-reason2-8b":                      "Cosmos Reason2 8B",
		"google/gemma-3-12b-it":                         "Gemma 3 12B",
		"nvidia/nemotron-3-ultra-550b-a55b":             "Nemotron 3 Ultra 550B A55B",
		"nvidia/nemotron-3.5-lightning-30b-a3b":         "Nemotron 3.5 Lightning 30B A3B",
		"moonshotai/kimi-k3.1-pro":                      "Kimi K3.1 Pro",
		"mistralai/mistral-large-4-1t-a52b":             "Mistral Large 4 1T A52B",
		"nvidia/nemotron-3-nano-omni-30b-a3b-reasoning": "Nemotron 3 Nano Omni 30B A3B Reasoning",
		"nvidia/nemotron-3.5-super-vl-120b-a12b":        "Nemotron 3.5 Super VL 120B A12B",
	}
	for id, want := range cases {
		got := prettifyName(id[strings.LastIndex(id, "/")+1:], "")
		if got != want {
			t.Errorf("%s -> %q, want %q", id, got, want)
		}
	}
}

func TestBuildCatalogProviders(t *testing.T) {
	chat, _ := BuildCatalog(realAPISample)
	groups := SortProviderGroups(chat)
	if len(groups) < 5 {
		t.Fatalf("expected several providers, got %v", groups)
	}
	if groups[0] != "NVIDIA" {
		t.Fatalf("NVIDIA must come first, got %v", groups)
	}
	// Sorted and unique.
	if !sort.StringsAreSorted(groups[1:]) {
		t.Fatalf("providers not sorted: %v", groups)
	}
}

func TestBuildCatalogDeduplicates(t *testing.T) {
	ids := []string{"nvidia/x-1", "nvidia/x-1", "  ", "meta/y-2"}
	chat, _ := BuildCatalog(ids)
	if len(chat) != 2 {
		t.Fatalf("got %d models, want 2", len(chat))
	}
}

func TestMergeKnownPreferencesKeepsUserEdits(t *testing.T) {
	fresh, _ := BuildCatalog([]string{"nvidia/nemotron-3-ultra-550b-a55b", "meta/muse-glimmer-30b"})
	existing := []Model{
		{
			ID:          "nvidia/nemotron-3-ultra-550b-a55b",
			Name:        "울트라 (내 이름)",
			Provider:    "NVIDIA",
			Description: "내가 쓴 설명",
			Effort:      []Effort{EffortHigh},
		},
	}
	merged := MergeKnownPreferences(fresh, existing)
	var ultra Model
	for _, m := range merged {
		if m.ID == "nvidia/nemotron-3-ultra-550b-a55b" {
			ultra = m
		}
	}
	if ultra.Name != "울트라 (내 이름)" {
		t.Fatalf("display name overwritten: %q", ultra.Name)
	}
	if ultra.Description != "내가 쓴 설명" {
		t.Fatalf("description overwritten: %q", ultra.Description)
	}
	if len(ultra.Effort) != 1 || ultra.Effort[0] != EffortHigh {
		t.Fatalf("effort restriction lost: %v", ultra.Effort)
	}
	// The untouched model keeps the generated name.
	for _, m := range merged {
		if m.ID == "meta/muse-glimmer-30b" && m.Name == "" {
			t.Fatal("new model has no name")
		}
	}
}

func TestModelCacheRoundTrip(t *testing.T) {
	root := t.TempDir()
	if _, ok := LoadModelCache(root); ok {
		t.Fatal("expected no cache initially")
	}
	models, _ := BuildCatalog(realAPISample)
	cache := ModelCache{
		FetchedAt: time.Now().Add(-2 * time.Hour),
		Endpoint:  "https://example.invalid/v1",
		Models:    models,
		Raw:       realAPISample,
	}
	if err := SaveModelCache(root, cache); err != nil {
		t.Fatal(err)
	}
	loaded, ok := LoadModelCache(root)
	if !ok {
		t.Fatal("cache not readable")
	}
	if len(loaded.Models) != len(models) {
		t.Fatalf("models = %d, want %d", len(loaded.Models), len(models))
	}
	if loaded.Endpoint != cache.Endpoint {
		t.Fatalf("endpoint = %q", loaded.Endpoint)
	}
	if !loaded.Stale(time.Now()) {
		t.Fatal("a two-hour-old cache should be stale")
	}
}

func TestCorruptModelCacheIsIgnored(t *testing.T) {
	root := t.TempDir()
	path := CachePath(root)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{{{ not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, ok := LoadModelCache(root); ok {
		t.Fatal("a corrupt cache must read as absent")
	}
}

// TestLoadCacheRebuildsLabels: a cache written by an older build may carry a
// mis-formatted name. Loading it must re-derive the label from the id.
func TestLoadCacheRebuildsLabels(t *testing.T) {
	root := t.TempDir()
	path := CachePath(root)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	old := `{"fetched_at":"2026-01-01T00:00:00Z","endpoint":"https://x/v1","models":[
        {"id":"bigcode/starcoder2-15b","name":"STARCODER2 15B","provider":"BigCode"},
        {"id":"nvidia/nemotron-3-ultra-550b-a55b","name":"Nemotron 3 Ultra 550B A55b","provider":"NVIDIA"}]}`
	if err := os.WriteFile(path, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	cache, ok := LoadModelCache(root)
	if !ok {
		t.Fatal("cache not loaded")
	}
	got := map[string]string{}
	for _, m := range cache.Models {
		got[m.ID] = m.Name
	}
	if got["bigcode/starcoder2-15b"] != "Starcoder2 15B" {
		t.Errorf("legacy label survived: %q", got["bigcode/starcoder2-15b"])
	}
	if got["nvidia/nemotron-3-ultra-550b-a55b"] != "Nemotron 3 Ultra 550B A55B" {
		t.Errorf("legacy label survived: %q", got["nvidia/nemotron-3-ultra-550b-a55b"])
	}
	if len(cache.IDs) != 2 {
		t.Errorf("ids must be backfilled for caches that only stored models: %v", cache.IDs)
	}
}

// TestSuggestReplacementAvoidsCodeModels: falling back to whatever sorts first
// can hand the user a code-completion model. Same provider wins; otherwise a
// general chat model.
func TestSuggestReplacementAvoidsCodeModels(t *testing.T) {
	models, _ := BuildCatalog([]string{
		"bigcode/starcoder2-15b", // sorts first, wrong choice
		"google/gemma-4-31b-it",
		"nvidia/nemotron-3-ultra-550b-a55b",
	})
	got := SuggestReplacement("nvidia/llama-3.3-nemotron-super-49b-v1", models)
	if got != "nvidia/nemotron-3-ultra-550b-a55b" {
		t.Errorf("same-provider replacement = %q", got)
	}
	// With no same-provider model, prefer a general one over the coder.
	got = SuggestReplacement("moonshotai/kimi-k3.1-pro", models)
	if got != "google/gemma-4-31b-it" {
		t.Errorf("general replacement = %q, want the gemma model, not the coder", got)
	}
	// Same family beats same provider, and a general model in that family
	// beats a nano reasoning variant.
	mixed, _ := BuildCatalog([]string{
		"nvidia/cosmos-reason2-8b",
		"nvidia/nemotron-3-ultra-550b-a55b",
		"nvidia/nemotron-3-nano-omni-30b-a3b-reasoning",
		"google/gemma-4-31b-it",
	})
	if got := SuggestReplacement("nvidia/llama-3.3-nemotron-super-49b-v1", mixed); got != "nvidia/nemotron-3-ultra-550b-a55b" {
		t.Errorf("family replacement = %q, want nemotron-3-ultra", got)
	}
	// The size hint breaks the remaining tie: 49B prefers 30B over 550B.
	tie, _ := BuildCatalog([]string{"nvidia/nemotron-3-ultra-550b-a55b", "nvidia/nemotron-3.5-lightning-30b-a3b"})
	if got := SuggestReplacement("nvidia/nemotron-super-49b", tie); got != "nvidia/nemotron-3.5-lightning-30b-a3b" {
		t.Errorf("size-aware replacement = %q, want the 30B model", got)
	}
	if got := SuggestReplacement("x/y", nil); got != "" {
		t.Errorf("empty catalog must yield empty replacement, got %q", got)
	}
}

func TestStaleBoundary(t *testing.T) {
	now := time.Now()
	c := ModelCache{FetchedAt: now.Add(-ModelRefreshInterval + time.Minute)}
	if c.Stale(now) {
		t.Fatal("fresh cache reported stale")
	}
	c.FetchedAt = now.Add(-ModelRefreshInterval - time.Minute)
	if !c.Stale(now) {
		t.Fatal("old cache reported fresh")
	}
	if !(ModelCache{}).Stale(now) {
		t.Fatal("zero cache must be stale")
	}
}
