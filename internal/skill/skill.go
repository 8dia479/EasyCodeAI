// Package skill loads reusable instruction bundles - the same idea as a Codex or
// Claude Code "skill": a directory with a SKILL.md holding front matter and a body
// of instructions the model adopts for that class of task.
//
//	~/.easycode/skills/<name>/SKILL.md     user skills
//	<project>/.easycode/skills/<name>/SKILL.md   project skills (win on name clash)
//
// A skill file starts with YAML-ish front matter:
//
//	---
//	name: hinge-design
//	description: Design and verify a folding hinge in OpenSCAD
//	tools: bash, write_file, search
//	---
//	Body of instructions...
package skill

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Skill is one loaded bundle.
type Skill struct {
	Name        string   `json:"name"`
	Description string   `json:"description"`
	Tools       []string `json:"tools,omitempty"`
	Body        string   `json:"-"`
	Path        string   `json:"path"`
	Scope       string   `json:"scope"` // "user" or "project"
}

// Dirs returns the skill roots in precedence order.
func Dirs(projectRoot string) []struct{ Dir, Scope string } {
	home, _ := os.UserHomeDir()
	out := []struct{ Dir, Scope string }{
		{Dir: filepath.Join(home, ".easycode", "skills"), Scope: "user"},
	}
	if projectRoot != "" {
		out = append(out, struct{ Dir, Scope string }{
			Dir: filepath.Join(projectRoot, ".easycode", "skills"), Scope: "project"})
	}
	return out
}

// Load reads every skill in both roots. A project skill replaces a user skill with
// the same name, which is how a repo overrides a global habit.
func Load(projectRoot string) ([]Skill, []error) {
	byName := map[string]Skill{}
	var errs []error
	for _, root := range Dirs(projectRoot) {
		entries, err := os.ReadDir(root.Dir)
		if err != nil {
			continue
		}
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			path := filepath.Join(root.Dir, e.Name(), "SKILL.md")
			sk, err := parse(path)
			if err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", e.Name(), err))
				continue
			}
			sk.Scope = root.Scope
			byName[sk.Name] = sk
		}
	}
	out := make([]Skill, 0, len(byName))
	for _, s := range byName {
		out = append(out, s)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, errs
}

// parse reads one SKILL.md.
func parse(path string) (Skill, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return Skill{}, err
	}
	text := string(b)
	sk := Skill{Path: path}
	if strings.HasPrefix(text, "---") {
		rest := text[3:]
		if i := strings.Index(rest, "\n---"); i >= 0 {
			front := rest[:i]
			body := rest[i+4:]
			for _, line := range strings.Split(front, "\n") {
				line = strings.TrimSpace(line)
				if line == "" {
					continue
				}
				k, v, ok := strings.Cut(line, ":")
				if !ok {
					continue
				}
				k, v = strings.TrimSpace(k), strings.TrimSpace(v)
				switch k {
				case "name":
					sk.Name = v
				case "description":
					sk.Description = v
				case "tools":
					for _, t := range strings.Split(v, ",") {
						if t = strings.TrimSpace(t); t != "" {
							sk.Tools = append(sk.Tools, t)
						}
					}
				}
			}
			sk.Body = strings.TrimSpace(body)
		}
	}
	if sk.Name == "" {
		return Skill{}, errors.New("SKILL.md has no name in its front matter")
	}
	if sk.Body == "" {
		sk.Body = strings.TrimSpace(text)
	}
	return sk, nil
}

// Get finds a skill by name.
func Get(skills []Skill, name string) (Skill, bool) {
	for _, s := range skills {
		if s.Name == name {
			return s, true
		}
	}
	return Skill{}, false
}

// Prompt renders a skill as system-prompt text.
func (s Skill) Prompt() string {
	var b strings.Builder
	b.WriteString("## Skill: " + s.Name + "\n")
	if s.Description != "" {
		b.WriteString(s.Description + "\n")
	}
	if len(s.Tools) > 0 {
		b.WriteString("Preferred tools: " + strings.Join(s.Tools, ", ") + "\n")
	}
	b.WriteString("\n" + s.Body + "\n")
	return b.String()
}

// Scaffold writes the starter skills that ship with easycode.
func Scaffold(projectRoot string) (int, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return 0, err
	}
	root := filepath.Join(home, ".easycode", "skills")
	n := 0
	for name, skill := range shipped {
		dir := filepath.Join(root, name)
		if _, err := os.Stat(filepath.Join(dir, "SKILL.md")); err == nil {
			continue
		}
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return n, err
		}
		if err := os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte(skill), 0o600); err != nil {
			return n, err
		}
		n++
	}
	return n, nil
}

var shipped = map[string]string{
	"easycode": `---
name: easycode
description: Operate EasyCode itself - projects, MCP servers, sandboxes
tools: easycode
---
You can change three things about the EasyCode you are running inside:

1. **Projects** - add or switch the working directory.
2. **MCP servers** - register a new tool provider.
3. **Sandboxes** - move execution to another machine.

Use the ` + "`easycode`" + ` tool for all three. Never edit ~/.easycode by hand; the store is
shared with the running UI and a hand edit will be overwritten.
`,
	"cad-verify": `---
name: cad-verify
description: Build a mechanical part and prove it works before reporting
tools: bash, write_file, read_file
---
Rules for any CAD task:

- Write real source, then render it. Never describe geometry you have not rendered.
- Measure: volume, watertight, piece count, and interference at every angle of motion.
- A model that fails a check is not done. Change the parameter that causes the
  failure, re-render, re-measure.
- Report only numbers your own commands printed.
`,
	"circuit-design": `---
name: circuit-design
description: Design a board from a real part list, not from guessed rails
tools: search, bash, write_file
---
- Establish the part numbers and their rails from a datasheet or a search hit first.
- Write the rail table before the schematic: name, volts, amps, source, consumers.
- Write the power-up sequence as an ordered list; every rail appears exactly once.
- Emit KiCad S-expressions that balance, and a BOM a buyer could actually order.
`,
}
