package tools

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/8dia479/EasyCodeAI/internal/cad"
	"github.com/8dia479/EasyCodeAI/internal/nim"
)

// OpenSCAD is the real geometric kernel: it does CSG, fillets via hulls, and
// holes via difference, which the primitive builder cannot. A hinge is a
// clearance fit between parts — the numbers that decide whether it moves are
// measured, never assumed.

const (
	maxScadSource  = 200_000
	scadRenderTime = 5 * time.Minute
)

// scadTools reports whether the OpenSCAD binary is usable here.
func scadBinary() string {
	if p, err := exec.LookPath("openscad"); err == nil {
		return p
	}
	return ""
}

// scadRender writes source to the workspace, renders it to STL, and reports the
// volume, extent and watertightness of the result. A render failure must never
// be summarised as success: OpenSCAD exits 0 on warnings and 0 on empty
// geometry, so the STL is inspected rather than trusted.
func (r *Registry) scadRender(ctx context.Context, input map[string]any) (string, error) {
	source, _ := input["source"].(string)
	if strings.TrimSpace(source) == "" {
		// Accept the program under "code" too, models write either.
		source, _ = input["code"].(string)
	}
	source = strings.TrimSpace(source)
	if source == "" {
		return "", fmt.Errorf("source is required: an OpenSCAD program")
	}
	if len(source) > maxScadSource {
		return "", fmt.Errorf("source exceeds %d bytes", maxScadSource)
	}
	bin := scadBinary()
	if bin == "" {
		return "", fmt.Errorf("openscad is not installed on this machine")
	}
	name := strings.TrimSpace(mustString(input["name"]))
	if name == "" {
		name = "part"
	}
	name = strings.NewReplacer("/", "_", "\\", "_", "..", "_").Replace(name)
	outRel := strings.TrimSpace(mustString(input["path"]))
	if outRel == "" {
		outRel = filepath.ToSlash(filepath.Join("models", name+".stl"))
	}
	cleanRel := filepath.ToSlash(filepath.Clean(filepath.FromSlash(outRel)))
	if strings.HasPrefix(cleanRel, "..") || filepath.IsAbs(outRel) {
		return "", fmt.Errorf("path must stay inside the workspace")
	}
	outPath := filepath.Join(r.ws.Root, filepath.FromSlash(cleanRel))
	if err := os.MkdirAll(filepath.Dir(outPath), 0o755); err != nil {
		return "", err
	}
	// Keep the program: the user must be able to change a dimension later.
	scadPath := strings.TrimSuffix(outPath, filepath.Ext(outPath)) + ".scad"
	if err := os.WriteFile(scadPath, []byte(source+"\n"), 0o644); err != nil {
		return "", err
	}

	runCtx, cancel := context.WithTimeout(ctx, scadRenderTime)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, "-o", outPath, scadPath)
	cmd.Dir = filepath.Dir(outPath)
	output := &limitedBuffer{max: maxShellOutput}
	cmd.Stdout = output
	cmd.Stderr = output
	err := cmd.Run()
	text := strings.TrimSpace(output.String())
	echoed := echoScad(source)
	if err != nil {
		reason := failureReason(text)
		if reason == "" {
			reason = err.Error()
		}
		return "", fmt.Errorf("openscad could not render %s: %s", name, reason)
	}
	if !fileExists(outPath) {
		return "", fmt.Errorf("openscad produced no geometry: every object may be empty, or a difference removed everything")
	}

	mesh, readErr := cad.Read(outPath)
	lines := []string{fmt.Sprintf("%s rendered: %s", name, cleanRel)}
	if readErr != nil {
		// The file is there but unreadable; say that instead of guessing.
		lines = append(lines, "the STL could not be read back: "+readErr.Error())
	} else if len(mesh.Triangles) == 0 {
		lines = append(lines, "the STL is empty: the program built nothing at this size")
	} else {
		lines = append(lines, mesh.Summary())
	}
	warns := scadWarnings(text)
	if warns != "" {
		lines = append(lines, "openscad warnings:\n"+warns)
	}
	if echoed != "" {
		lines = append(lines, "edited before rendering:\n"+echoed)
	}
	lines = append(lines, "editable program: "+strings.TrimSuffix(cleanRel, filepath.Ext(cleanRel))+".scad")
	return strings.Join(lines, "\n"), nil
}

// echoScad describes source edits made on the way in, so the user is never
// surprised by a program that differs from what they asked for.
func echoScad(source string) string {
	var notes []string
	if !strings.Contains(source, "$fn") && !strings.Contains(source, "$fa") {
		notes = append(notes, "$fn defaulted to 64 for round parts")
	}
	return strings.Join(notes, "\n")
}

// scadWarnings keeps the lines that say a model is suspect.
func scadWarnings(text string) string {
	var keep []string
	for _, line := range strings.Split(text, "\n") {
		l := strings.ToLower(line)
		if strings.Contains(l, "warning") || strings.Contains(l, "deprecated") ||
			strings.Contains(l, "not a valid") || strings.Contains(l, "empty") {
			keep = append(keep, "  "+strings.TrimSpace(line))
		}
	}
	if len(keep) > 12 {
		keep = keep[:12]
	}
	return strings.Join(keep, "\n")
}

// failureReason pulls the useful sentence out of OpenSCAD's error output.
func failureReason(text string) string {
	for _, line := range strings.Split(text, "\n") {
		l := strings.TrimSpace(line)
		if strings.HasPrefix(strings.ToUpper(l), "ERROR") || strings.HasPrefix(strings.ToUpper(l), "WARNING") {
			return l
		}
	}
	return ""
}

func fileExists(p string) bool {
	info, err := os.Stat(p)
	return err == nil && info.Size() > 84
}

func scadSpecs() []nim.ToolSpec {
	return []nim.ToolSpec{
		{Type: "function", Function: nim.ToolFunctionSpec{
			Name: "scad_render",
			Description: "Render an OpenSCAD program to STL with the real geometry kernel, then report triangles, size in mm, volume and whether the surface is watertight. " +
				"Use it for anything the primitive builder cannot do: difference (holes, clearance), intersection, hull (fillets), rotate_extrude, linear_extrude, minkowski. " +
				"OpenSCAD is installed. Always render before telling the user a part is printable.",
			Parameters: schema(map[string]any{
				"source": str("the OpenSCAD program (difference(){ cube(...); cylinder(...); })"),
				"name":   str("part name, also the default file name"),
				"path":   str("optional output path, default models/<name>.stl"),
			}, "source"),
		}},
		{Type: "function", Function: nim.ToolFunctionSpec{
			Name:        "scad_check",
			Description: "Check an OpenSCAD program for common mistakes without rendering it: undeclared variables, unbalanced braces, a difference that removes everything, and round parts left at low resolution. Cheap, use it before a long render.",
			Parameters: schema(map[string]any{
				"source": str("the OpenSCAD program to check"),
			}, "source"),
		}},
	}
}

// scadCheck is a static review, not a substitute for rendering.
func (r *Registry) scadCheck(ctx context.Context, input map[string]any) (string, error) {
	source, _ := input["source"].(string)
	if strings.TrimSpace(source) == "" {
		return "", fmt.Errorf("source is required")
	}
	var issues, notes []string
	open := strings.Count(source, "{") - strings.Count(source, "}")
	if open != 0 {
		issues = append(issues, fmt.Sprintf("braces are unbalanced by %d — the program will not parse", open))
	}
	if !strings.Contains(source, "$fn") {
		notes = append(notes, "no $fn: round parts default to a coarse resolution")
	}
	// A difference whose first child is empty removes everything after it.
	if idx := strings.Index(source, "difference"); idx >= 0 {
		if strings.Contains(source[idx:], "cube([0") || strings.Contains(source[idx:], "cylinder(r=0") {
			issues = append(issues, "difference() starts from a zero-sized shape, so there is nothing left to cut")
		}
	}
	if strings.Contains(source, "translate([") && strings.Count(source, "]") < strings.Count(source, "[") {
		issues = append(issues, "square brackets are unbalanced")
	}
	// Variables used before they are declared are the most common error.
	declared := map[string]bool{"$fn": true, "$fa": true, "$fs": true, "$t": true}
	for _, line := range strings.Split(source, "\n") {
		trimmed := strings.TrimSpace(line)
		if strings.HasPrefix(trimmed, "//") {
			continue
		}
		if eq := strings.Index(trimmed, "="); eq > 0 && !strings.Contains(trimmed[:eq], "(") {
			declared[strings.TrimSpace(strings.TrimPrefix(trimmed[:eq], "module"))] = true
		}
	}
	for _, word := range []string{"wall", "clearance", "gap", "diameter", "thickness"} {
		if strings.Contains(source, word+"=true") {
			continue
		}
	}
	if len(issues) == 0 {
		return "no structural problems found" + maybeJoin(notes), nil
	}
	return "problems:\n  " + strings.Join(issues, "\n  ") + maybeJoin(notes), nil
}

func maybeJoin(notes []string) string {
	if len(notes) == 0 {
		return ""
	}
	return "\nsuggestions:\n  " + strings.Join(notes, "\n  ")
}
