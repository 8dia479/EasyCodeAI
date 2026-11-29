package config

import "strings"

// Model is one entry in the catalog. ID is what goes to the API; Name and
// Description are what the user sees. Those must never be the same field,
// otherwise the picker forces people to memorise API identifiers.
type Model struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Provider    string `json:"provider"`
	Description string `json:"description,omitempty"`
	// Effort, when set, lists the levels this model actually honours.
	// Empty means "all levels", which is the honest default for a plain
	// OpenAI-compatible chat endpoint: the effort text goes into the prompt.
	Effort []Effort `json:"effort,omitempty"`
}

// SupportsEffort reports whether the model honours the given level.
func (m Model) SupportsEffort(e Effort) bool {
	if len(m.Effort) == 0 {
		return true
	}
	for _, v := range m.Effort {
		if v == e {
			return true
		}
	}
	return false
}

// Label is what the header and status bar show.
func (m Model) Label() string {
	if m.Name != "" {
		return m.Name
	}
	return m.ID
}

// DefaultModels is the seed catalog. It lives in one place so the picker and
// the /models list never disagree, and users can override it in config.json.
func DefaultModels() []Model {
	return []Model{
		{
			ID:          "nvidia/llama-3.3-nemotron-super-49b-v1",
			Name:        "Nemotron 3 Ultra",
			Provider:    "NVIDIA NIM",
			Description: "고성능 코드 분석 및 복잡한 작업",
		},
		{
			ID:          "nvidia/llama-3.1-nemotron-nano-8b-v1",
			Name:        "Nemotron 3.5 Lightning",
			Provider:    "NVIDIA NIM",
			Description: "빠른 응답과 일반적인 코딩",
		},
		{
			ID:          "openai/gpt-oss-20b",
			Name:        "GPT OSS 20B",
			Provider:    "NVIDIA NIM",
			Description: "오픈소스 기반 모델",
		},
		{
			ID:          "google/gemma-4-31b-it",
			Name:        "Gemma 4 31B",
			Provider:    "NVIDIA NIM",
			Description: "범용 코딩 및 추론",
		},
	}
}

// FindModel looks a model up by ID, then by display name, so a config written
// with either value still resolves.
func FindModel(models []Model, key string) (Model, bool) {
	key = strings.TrimSpace(key)
	if key == "" {
		return Model{}, false
	}
	for _, m := range models {
		if m.ID == key {
			return m, true
		}
	}
	for _, m := range models {
		if strings.EqualFold(m.Name, key) {
			return m, true
		}
	}
	return Model{}, false
}

// ModelFor returns the catalog entry matching id, or a synthetic entry that
// carries the raw id so an unlisted model still displays something sensible.
func ModelFor(models []Model, id string) Model {
	if m, ok := FindModel(models, id); ok {
		return m
	}
	return Model{ID: id, Name: id, Provider: "custom"}
}
