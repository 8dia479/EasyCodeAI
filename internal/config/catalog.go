package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// The model list is the single most user-visible thing in the app, and the
// only authority on what a given API key can actually call is the endpoint
// itself. So the catalog is built from GET /models and cached on disk; the
// built-in list exists only as a seed for the very first offline run.
//
// Freshness rules:
//   - the picker refreshes from the API in the background every time it opens,
//     unless the cache is younger than ModelRefreshInterval;
//   - if the API is unreachable the cached list is used and the UI says so;
//   - a failed refresh never empties the list.

// ModelRefreshInterval is how long a successful fetch is trusted before the
// picker refreshes again in the background.
const ModelRefreshInterval = 10 * time.Minute

// ModelCache is what gets written to <project>/.easycode/models-cache.json.
type ModelCache struct {
	FetchedAt time.Time `json:"fetched_at"`
	Endpoint  string    `json:"endpoint"`
	// IDs is what actually gets stored. Labels and descriptions are derived
	// from the id at load time, so improving the naming never requires
	// deleting a user's cache.
	IDs []string `json:"ids"`
	// Raw is the unfiltered id list as the endpoint reported it, so the UI can
	// honestly say "32개 중 17개가 채팅용" without refetching.
	Raw []string `json:"raw,omitempty"`
	// Models is filled in on load and never trusted from disk.
	Models []Model `json:"models,omitempty"`
}

// NewModelCache builds a cache from the endpoint's raw id list.
func NewModelCache(endpoint string, raw []string, now time.Time) ModelCache {
	chat, _ := BuildCatalog(raw)
	return ModelCache{
		FetchedAt: now,
		Endpoint:  endpoint,
		IDs:       IDsOf(chat),
		Raw:       raw,
		Models:    chat,
	}
}

// IDsOf extracts the ids from a model list.
func IDsOf(models []Model) []string {
	ids := make([]string, 0, len(models))
	for _, m := range models {
		ids = append(ids, m.ID)
	}
	return ids
}

// nonChatKeywords marks ids that exist in the catalog but cannot serve a chat
// completion request. NVIDIA's endpoint returns embeddings, rerankers, safety
// classifiers, detectors and vision encoders alongside real models; offering
// those in a model picker would just produce a confusing API error later.
var nonChatKeywords = []string{
	"embed", "embedding", "nv-embedqa", "arctic-embed", "retriever",
	"rerank", "nvclip", "clip-", "detector", "guard", "safety",
	"content-safety", "topic-control", "calibration",
	"pii", "gliner", "translation", "translate", "riva-",
	"whisper", "tts", "asr",
}

// IsChatCapable reports whether an id looks like a chat/completion model.
func IsChatCapable(id string) bool {
	lower := strings.ToLower(id)
	for _, kw := range nonChatKeywords {
		if strings.Contains(lower, kw) {
			return false
		}
	}
	return true
}

// providerFromID splits "nvidia/nemotron-3-ultra" into a display provider and
// a readable fallback name. The API gives raw ids such as
// "moonshotai/kimi-k3.1-pro"; nobody should have to read that in a menu.
func providerFromID(id string) (provider, name string) {
	provider = "custom"
	name = id
	if i := strings.IndexByte(id, '/'); i > 0 {
		provider = id[:i]
		name = id[i+1:]
	}
	return provider, prettifyName(name, provider)
}

// providerLabels maps the vendor slugs NVIDIA uses onto the names people know.
var providerLabels = map[string]string{
	"nvidia":      "NVIDIA",
	"meta":        "Meta",
	"google":      "Google",
	"mistralai":   "Mistral AI",
	"moonshotai":  "Moonshot AI",
	"minimaxai":   "MiniMax",
	"z-ai":        "Z.ai",
	"stepfun-ai":  "StepFun",
	"poolside":    "Poolside",
	"bigcode":     "BigCode",
	"fastino":     "Fastino",
	"snowflake":   "Snowflake",
	"openai":      "OpenAI",
	"microsoft":   "Microsoft",
	"deepseek-ai": "DeepSeek",
}

func displayProvider(slug string) string {
	if label, ok := providerLabels[slug]; ok {
		return label
	}
	if slug == "custom" {
		return "custom"
	}
	return slug
}

// prettifyName turns "nemotron-3-ultra-550b-a55b" into "Nemotron 3 Ultra 550B".
// Version dots are preserved: "kimi-k3.1-pro" must not become "Kimi K3 1 Pro".
func prettifyName(raw, provider string) string {
	raw = strings.TrimSuffix(raw, "-instruct")
	raw = strings.TrimSuffix(raw, "-it")
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '-' || r == '_'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p == "" {
			continue
		}
		// Family codes carry their own casing: "starcoder2" and "reason2" are
		// product names, not "StarCoder2 15B" bogus splits. "a55b" and "550b"
		// are suffixes and read as initialisms.
		if isWordWithTrailingDigits(p) {
			out = append(out, strings.ToUpper(p[:1])+p[1:])
			continue
		}
		if isSizeSuffix(p) || isMixedAlnumCode(p) {
			out = append(out, strings.ToUpper(p))
			continue
		}
		if strings.HasPrefix(p, "v") && len(p) > 1 && isDigits(p[1:]) {
			out = append(out, p)
			continue
		}
		// Short modality tags read as acronyms: "super-vl" → "Super VL".
		if isAcronymTag(p) {
			out = append(out, strings.ToUpper(p))
			continue
		}
		out = append(out, strings.ToUpper(p[:1])+p[1:])
	}
	if len(out) == 0 {
		return raw
	}
	return strings.Join(out, " ")
}

// isMixedAlnumCode reports tokens like "a55b" or "e4b" — letters mixed with
// digits that are model-family codes, not words.
func isMixedAlnumCode(s string) bool {
	hasDigit, hasLetter := false, false
	for _, r := range s {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
		case r >= 'a' && r <= 'z':
			hasLetter = true
		}
	}
	return hasDigit && hasLetter
}

// acronymTags are short modality/capability tags that should be all caps.
var acronymTags = map[string]bool{"vl": true, "llm": true, "vlm": true}

func isAcronymTag(s string) bool {
	return acronymTags[s]
}

// isWordWithTrailingDigits reports "starcoder2", "reason2", "gemma3": a word
// followed by a version number, which must not be upper-cased wholesale.
func isWordWithTrailingDigits(s string) bool {
	i := 0
	for i < len(s) && s[i] >= 'a' && s[i] <= 'z' {
		i++
	}
	if i == 0 || i == len(s) {
		return false
	}
	return isDigits(s[i:])
}

// isSizeSuffix recognises parameter counts: 550b, 8b, 1t, 30b.
func isSizeSuffix(s string) bool {
	if len(s) < 2 {
		return false
	}
	last := s[len(s)-1]
	if last != 'b' && last != 'm' && last != 'k' && last != 't' {
		return false
	}
	return isDigits(s[:len(s)-1])
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if r < '0' || r > '9' {
			return false
		}
	}
	return true
}

// BuildCatalog turns raw endpoint ids into the picker's catalog. Descriptions
// are derived from the id because the endpoint does not provide them; users
// can override any of it in config.json.
func BuildCatalog(ids []string) (chat []Model, skipped []string) {
	seen := map[string]bool{}
	for _, id := range ids {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		if !IsChatCapable(id) {
			skipped = append(skipped, id)
			continue
		}
		slug, name := providerFromID(id)
		chat = append(chat, Model{
			ID:          id,
			Name:        name,
			Provider:    displayProvider(slug),
			Description: describeModel(id, name),
		})
	}
	return SortModels(chat), skipped
}

// describeModel writes a short, honest line. It never claims a capability the
// id does not imply.
func describeModel(id, name string) string {
	lower := strings.ToLower(id)
	switch {
	case strings.Contains(lower, "coder"), strings.Contains(lower, "starcoder"),
		strings.Contains(lower, "code"):
		return "코드 생성·수정 특화"
	case strings.Contains(lower, "reasoning"), strings.Contains(lower, "think"):
		return "추론 강화 모델"
	case strings.Contains(lower, "flash"), strings.Contains(lower, "lightning"),
		strings.Contains(lower, "nano"), strings.Contains(lower, "bolt"):
		return "빠른 응답 위주"
	case strings.Contains(lower, "ultra"), strings.Contains(lower, "large"),
		strings.Contains(lower, "super"):
		return "대형·고성능 모델"
	case strings.Contains(lower, "vl"), strings.Contains(lower, "vision"):
		return "비전 입력 지원"
	default:
		return "범용 채팅 모델"
	}
}

// MergeKnownPreferences keeps the user's own names, descriptions and effort
// restrictions for ids that survive a refresh, so a sync never overwrites the
// text somebody typed.
func MergeKnownPreferences(fresh, existing []Model) []Model {
	byID := make(map[string]Model, len(existing))
	for _, m := range existing {
		byID[m.ID] = m
	}
	out := make([]Model, 0, len(fresh))
	for _, f := range fresh {
		if prev, ok := byID[f.ID]; ok {
			if prev.Name != "" {
				f.Name = prev.Name
			}
			if prev.Description != "" && prev.Description != describeModel(f.ID, f.Name) {
				f.Description = prev.Description
			}
			if len(prev.Effort) > 0 {
				f.Effort = prev.Effort
			}
			if prev.Provider != "" && prev.Provider != f.Provider {
				// A user relabelled the provider; keep it.
				f.Provider = prev.Provider
			}
		}
		out = append(out, f)
	}
	return SortModels(out)
}

// CachePath is where a project's model cache lives.
func CachePath(projectRoot string) string {
	return filepath.Join(projectRoot, ".easycode", "models-cache.json")
}

// LoadModelCache reads the cache; a missing or corrupt file is simply "no
// cache" rather than an error the UI has to handle.
func LoadModelCache(projectRoot string) (ModelCache, bool) {
	var cache ModelCache
	data, err := os.ReadFile(CachePath(projectRoot))
	if err != nil {
		return cache, false
	}
	if err := json.Unmarshal(data, &cache); err != nil {
		return ModelCache{}, false
	}
	// Labels are always rebuilt from ids, including the ids an older cache
	// carried only inside its model records. A stale or badly formatted name
	// on disk must never reach the picker.
	if len(cache.IDs) == 0 {
		cache.IDs = IDsOf(cache.Models)
	}
	if len(cache.IDs) == 0 {
		return ModelCache{}, false
	}
	chat, _ := BuildCatalog(cache.IDs)
	cache.Models = chat
	return cache, true
}

// SaveModelCache writes the cache atomically.
func SaveModelCache(projectRoot string, cache ModelCache) error {
	path := CachePath(projectRoot)
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	if len(cache.IDs) == 0 {
		cache.IDs = IDsOf(cache.Models)
	}
	data, err := json.MarshalIndent(cache, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}

// Stale reports whether the cache is old enough to justify a background
// refresh.
func (c ModelCache) Stale(now time.Time) bool {
	if c.FetchedAt.IsZero() {
		return true
	}
	return now.Sub(c.FetchedAt) > ModelRefreshInterval
}

// Age renders the cache age for the UI.
func (c ModelCache) Age(now time.Time) string {
	if c.FetchedAt.IsZero() {
		return "기록 없음"
	}
	d := now.Sub(c.FetchedAt)
	switch {
	case d < time.Minute:
		return "방금"
	case d < time.Hour:
		return itoa(int(d.Minutes())) + "분 전"
	case d < 24*time.Hour:
		return itoa(int(d.Hours())) + "시간 전"
	default:
		return c.FetchedAt.Local().Format("01-02 15:04")
	}
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}
	neg := n < 0
	if neg {
		n = -n
	}
	var b [20]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	if neg {
		i--
		b[i] = '-'
	}
	return string(b[i:])
}

// SuggestReplacement picks the model to fall back to when the selected one is
// no longer served. Handing someone a code-completion model, or a model from a
// different product line, just because it sorts first is worse than saying
// nothing.
//
// Candidates are ranked on, in order: shared name tokens ("llama-3.3-nemotron"
// shares "nemotron" with "nemotron-3-ultra"), not being code-specialised, not
// being purpose-built for something else (reasoning, vision, omni), then
// parameter count. A dropped general model is replaced by the general model of
// the same family, not by a nano reasoning variant.
func SuggestReplacement(dropped string, models []Model) string {
	if len(models) == 0 {
		return ""
	}
	wantTokens := nameTokens(dropped)
	wantProvider, _ := providerFromID(dropped)
	wantSize := modelSize(dropped)

	best := ""
	bestScore := [3]int{} // tokens, general, size
	general := ""
	for _, m := range models {
		if general == "" && !isCodeSpecialised(m.ID) {
			general = m.ID
		}
		score := [3]int{0, 0, modelSize(m.ID)}
		for tok := range nameTokens(m.ID) {
			if wantTokens[tok] {
				score[0]++
			}
		}
		if !isCodeSpecialised(m.ID) && !isPurposeBuilt(m.ID) {
			score[1] = 1
		}
		// Closer in size is better than merely big, so a phone is not handed a
		// 550B model because it happens to top the list.
		if wantSize > 0 && score[2] > 0 {
			d := wantSize - score[2]
			if d < 0 {
				d = -d
			}
			score[2] = 1000 - d
		}
		if best == "" || higherScore(score, bestScore) {
			best, bestScore = m.ID, score
		}
	}
	if bestScore[0] > 0 {
		return best
	}
	// No family match at all: stay with the vendor if we can.
	for _, m := range models {
		if slug, _ := providerFromID(m.ID); slug == wantProvider {
			return m.ID
		}
	}
	if general != "" {
		return general
	}
	return models[0].ID
}

func higherScore(a, b [3]int) bool {
	for i := range a {
		if a[i] != b[i] {
			return a[i] > b[i]
		}
	}
	return false
}

// isPurposeBuilt reports ids tuned for one narrow job rather than chat.
func isPurposeBuilt(id string) bool {
	lower := strings.ToLower(id)
	for _, kw := range []string{"reasoning", "omni", "-vl", "vision", "guard", "safety", "reward", "rerank"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// modelSize extracts the parameter count in billions from an id, 0 if absent.
func modelSize(id string) int {
	_, name := providerFromID(id)
	for _, word := range strings.Fields(strings.ToLower(name)) {
		word = strings.Trim(word, ".:,")
		if len(word) < 2 {
			continue
		}
		unit := word[len(word)-1]
		num := word[:len(word)-1]
		if !isDigits(num) {
			continue
		}
		n := 0
		for _, r := range num {
			n = n*10 + int(r-'0')
		}
		switch unit {
		case 'b':
			return n
		case 't':
			return n * 1000
		}
	}
	return 0
}

// familyStopwords are qualifiers that describe a size or a mode rather than a
// product line, so they must not count as a family match.
var familyStopwords = map[string]bool{
	"it": true, "instruct": true, "chat": true, "base": true, "v": true,
	"super": true, "ultra": true, "nano": true, "pro": true, "flash": true,
	"large": true, "mini": true, "small": true, "medium": true, "turbo": true,
	"thinking": true, "reasoning": true, "preview": true, "latest": true,
	"omni": true,
}

// nameTokens is the set of meaningful words in a model's id.
func nameTokens(id string) map[string]bool {
	_, name := providerFromID(id)
	out := map[string]bool{}
	for _, word := range strings.Fields(strings.ToLower(name)) {
		word = strings.Trim(word, ".:,")
		if word == "" || isDigits(word) || isSizeSuffix(word) || familyStopwords[word] {
			continue
		}
		out[word] = true
	}
	return out
}

// isCodeSpecialised reports ids that answer code prompts rather than general
// conversation, so they are not used as a silent replacement.
func isCodeSpecialised(id string) bool {
	lower := strings.ToLower(id)
	for _, kw := range []string{"coder", "codegen", "starcoder", "laguna"} {
		if strings.Contains(lower, kw) {
			return true
		}
	}
	return false
}

// SortProviderGroups returns the providers present in the catalog, in a stable
// order with NVIDIA first because that is what most users run.
func SortProviderGroups(models []Model) []string {
	seen := map[string]bool{}
	var groups []string
	for _, m := range models {
		if !seen[m.Provider] {
			seen[m.Provider] = true
			groups = append(groups, m.Provider)
		}
	}
	sort.SliceStable(groups, func(i, j int) bool {
		if groups[i] == "NVIDIA" {
			return true
		}
		if groups[j] == "NVIDIA" {
			return false
		}
		return groups[i] < groups[j]
	})
	return groups
}
