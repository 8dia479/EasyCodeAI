package config

import (
	"os"
	"path/filepath"
	"testing"
)

func TestLoadDefaultsWithoutFiles(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := t.TempDir()
	store := NewStore(root)

	settings, warnings := store.Load()
	if len(warnings) != 0 {
		t.Fatalf("warnings = %v", warnings)
	}
	if settings.Effort != EffortMedium {
		t.Fatalf("default effort = %q", settings.Effort)
	}
	if len(settings.Models) == 0 {
		t.Fatal("default catalog must not be empty")
	}
	if !settings.Permissions.ReadFiles || !settings.Permissions.WriteFiles {
		t.Fatal("reads and writes should default on")
	}
	if settings.Permissions.DeleteFiles || settings.Permissions.RunShell {
		t.Fatal("destructive permissions must default off")
	}
}

func TestProjectOverridesGlobal(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := t.TempDir()
	store := NewStore(root)

	if err := store.Save(Settings{Model: "global-model", Effort: EffortLow}, false); err != nil {
		t.Fatal(err)
	}
	if err := store.Save(Settings{Effort: EffortHigh}, true); err != nil {
		t.Fatal(err)
	}
	settings, _ := store.Load()
	if settings.Model != "global-model" {
		t.Fatalf("model = %q, want the global value inherited", settings.Model)
	}
	if settings.Effort != EffortHigh {
		t.Fatalf("effort = %q, want the project override", settings.Effort)
	}
}

func TestCorruptFileWarnsAndFallsBack(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := t.TempDir()
	path := filepath.Join(home, ".easycode", "config.json")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{{{"), 0o600); err != nil {
		t.Fatal(err)
	}
	settings, warnings := NewStore(root).Load()
	if len(warnings) == 0 {
		t.Fatal("a corrupt file must produce a warning")
	}
	if settings.Effort != EffortMedium || len(settings.Models) == 0 {
		t.Fatal("a corrupt file must still yield working defaults")
	}
}

func TestCustomCatalogWins(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := t.TempDir()
	store := NewStore(root)
	custom := []Model{{ID: "vendor/x", Name: "X", Provider: "vendor"}}
	if err := store.Save(Settings{Models: custom}, false); err != nil {
		t.Fatal(err)
	}
	settings, _ := store.Load()
	if len(settings.Models) != 1 || settings.Models[0].ID != "vendor/x" {
		t.Fatalf("catalog not replaced: %+v", settings.Models)
	}
}

func TestResetProjectRestoresDefaults(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	root := t.TempDir()
	store := NewStore(root)
	if err := store.Save(Settings{Effort: EffortMaximum}, true); err != nil {
		t.Fatal(err)
	}
	if err := store.ResetProject(); err != nil {
		t.Fatal(err)
	}
	settings, _ := store.Load()
	if settings.Effort != EffortMedium {
		t.Fatalf("effort after reset = %q", settings.Effort)
	}
	// Resetting when there is nothing to reset must not error.
	if err := store.ResetProject(); err != nil {
		t.Fatalf("second reset: %v", err)
	}
}

func TestPermissionHelpers(t *testing.T) {
	p := DefaultPermissions()
	for _, item := range PermissionList() {
		if item.Label == "" || item.Hint == "" {
			t.Fatalf("permission %s lacks display text", item.Key)
		}
		before := p.Get(item.Key)
		p.Set(item.Key, !before)
		if p.Get(item.Key) == before {
			t.Fatalf("Set(%s) did not take effect", item.Key)
		}
	}
	if p.Get("nonexistent") {
		t.Fatal("unknown keys must read as false")
	}
}

func TestFindModel(t *testing.T) {
	models := DefaultModels()
	first := models[0]
	if m, ok := FindModel(models, first.ID); !ok || m.ID != first.ID {
		t.Fatal("lookup by id failed")
	}
	if m, ok := FindModel(models, first.Name); !ok || m.ID != first.ID {
		t.Fatal("lookup by display name failed")
	}
	if _, ok := FindModel(models, "no/such-model"); ok {
		t.Fatal("unknown model must not resolve")
	}
	fallback := ModelFor(models, "unlisted/id")
	if fallback.ID != "unlisted/id" || fallback.Name != "unlisted/id" {
		t.Fatalf("fallback = %+v", fallback)
	}
}

func TestSupportsEffort(t *testing.T) {
	all := Model{ID: "x"}
	for _, level := range EffortLevels {
		if !all.SupportsEffort(level) {
			t.Fatalf("an empty list must mean all levels, %q failed", level)
		}
	}
	restricted := Model{ID: "y", Effort: []Effort{EffortLow}}
	if !restricted.SupportsEffort(EffortLow) {
		t.Fatal("declared level must be supported")
	}
	if restricted.SupportsEffort(EffortMaximum) {
		t.Fatal("undeclared level must not be supported")
	}
}

func TestEffortHintsAreDistinct(t *testing.T) {
	seen := map[string]Effort{}
	for _, level := range EffortLevels {
		hint := EffortHint(level)
		if hint == "" {
			t.Fatalf("%s has no hint", level)
		}
		if prev, ok := seen[hint]; ok {
			t.Fatalf("%s and %s share the same hint", prev, level)
		}
		seen[hint] = level
		if EffortDescription[level] == "" {
			t.Fatalf("%s has no description", level)
		}
	}
}

func TestValidEffort(t *testing.T) {
	if _, ok := ValidEffort("HIGH"); !ok {
		t.Fatal("matching must be case-insensitive")
	}
	if _, ok := ValidEffort("turbo"); ok {
		t.Fatal("unknown level must be rejected")
	}
}
