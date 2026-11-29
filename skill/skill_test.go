package skill

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoadReadsFrontMatter(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".easycode", "skills", "hinge")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	body := `---
name: hinge-design
description: Design a folding hinge
tools: bash, write_file
---
Render first, measure second, report third.
`
	if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}

	skills, errs := Load("")
	if len(errs) != 0 {
		t.Fatalf("unexpected load errors: %v", errs)
	}
	if len(skills) != 1 {
		t.Fatalf("loaded %d skills, want 1", len(skills))
	}
	s := skills[0]
	if s.Name != "hinge-design" {
		t.Fatalf("name is %q", s.Name)
	}
	if s.Description != "Design a folding hinge" {
		t.Fatalf("description is %q", s.Description)
	}
	if len(s.Tools) != 2 || s.Tools[0] != "bash" {
		t.Fatalf("tools are %v", s.Tools)
	}
	if !strings.Contains(s.Body, "Render first") {
		t.Fatalf("body missing: %q", s.Body)
	}
	if s.Scope != "user" {
		t.Fatalf("scope is %q, want user", s.Scope)
	}
}

// A repo skill must be able to override a global habit of the same name.
func TestProjectSkillOverridesUserSkill(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	proj := t.TempDir()

	write := func(root, name, desc string) {
		dir := filepath.Join(root, ".easycode", "skills", name)
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		content := "---\nname: " + name + "\ndescription: " + desc + "\n---\nbody\n"
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write(home, "cad", "global cad habit")
	write(proj, "cad", "project cad rule")

	skills, _ := Load(proj)
	if len(skills) != 1 {
		t.Fatalf("loaded %d skills, want 1 after override", len(skills))
	}
	if skills[0].Description != "project cad rule" {
		t.Fatalf("kept %q, want the project version", skills[0].Description)
	}
	if skills[0].Scope != "project" {
		t.Fatalf("scope is %q, want project", skills[0].Scope)
	}
}

func TestLoadSkipsSkillWithoutName(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	dir := filepath.Join(home, ".easycode", "skills", "broken")
	_ = os.MkdirAll(dir, 0o700)
	_ = os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("no front matter here\n"), 0o600)

	skills, errs := Load("")
	if len(skills) != 0 {
		t.Fatalf("loaded a nameless skill: %+v", skills)
	}
	if len(errs) != 1 {
		t.Fatalf("want one reported error, got %v", errs)
	}
}

func TestScaffoldWritesShippedSkillsAndDoesNotOverwrite(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	n, err := Scaffold("")
	if err != nil {
		t.Fatalf("Scaffold: %v", err)
	}
	if n != len(shipped) {
		t.Fatalf("wrote %d skills, want %d", n, len(shipped))
	}

	// Edit one, re-run, and the edit must survive.
	path := filepath.Join(home, ".easycode", "skills", "easycode", "SKILL.md")
	if err := os.WriteFile(path, []byte("---\nname: easycode\ndescription: edited by the user\n---\nkeep me\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := Scaffold(""); err != nil {
		t.Fatalf("second Scaffold: %v", err)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), "keep me") {
		t.Fatal("Scaffold overwrote a skill the user had edited")
	}
}

func TestPromptRendersTools(t *testing.T) {
	s := Skill{Name: "x", Description: "d", Tools: []string{"bash", "search"}, Body: "body"}
	p := s.Prompt()
	for _, want := range []string{"## Skill: x", "d", "bash, search", "body"} {
		if !strings.Contains(p, want) {
			t.Fatalf("prompt missing %q:\n%s", want, p)
		}
	}
}
