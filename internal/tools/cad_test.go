package tools

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestCadModelWritesAnEditableSolid: one call must leave an STL that measures
// what was asked for and a SCAD program the user can edit afterwards.
func TestCadModelWritesAnEditableSolid(t *testing.T) {
	r, root := newRegistry(t)
	args := `{"name":"bracket","primitives":[
		{"type":"box","x":40,"y":20,"z":5},
		{"type":"cylinder","radius":3,"height":10,"at_z":7}]}`
	out, err := r.Execute(context.Background(), "cad_model", args)
	if err != nil {
		t.Fatalf("cad_model: %v (%s)", err, out)
	}
	if _, err := os.Stat(filepath.Join(root, "models", "bracket.stl")); err != nil {
		t.Fatalf("no STL was written: %v\n%s", err, out)
	}
	if _, err := os.Stat(filepath.Join(root, "models", "bracket.scad")); err != nil {
		t.Fatalf("no SCAD was written: %v", err)
	}
	// Box spans z -2.5..2.5, the cylinder at z=7 spans 2..12, so the combined
	// model is 40 x 20 x 14.5 — the union's real extent, not either part's.
	if !strings.Contains(out, "size 40.00 x 20.00 x 14.50") {
		t.Fatalf("reported size is wrong:\n%s", out)
	}
}

// TestCadExportInspectsAndConverts: the check must work on a model the agent
// did not create, and conversion must not lose the surface.
func TestCadExportInspectsAndConverts(t *testing.T) {
	r, root := newRegistry(t)
	if _, err := r.Execute(context.Background(), "cad_model",
		`{"name":"wheel","primitives":[{"type":"torus","radius":30,"tube":8}]}`); err != nil {
		t.Fatal(err)
	}
	out, err := r.Execute(context.Background(), "cad_export",
		`{"path":"models/wheel.stl","convert_to":"obj"}`)
	if err != nil {
		t.Fatalf("cad_export: %v (%s)", err, out)
	}
	if !strings.Contains(out, "watertight: yes") {
		t.Fatalf("a closed torus was not reported watertight:\n%s", out)
	}
	if _, err := os.Stat(filepath.Join(root, "models", "wheel.obj")); err != nil {
		t.Fatalf("no OBJ was written: %v", err)
	}
}

func TestCadRejectsPathsOutsideTheWorkspace(t *testing.T) {
	r, _ := newRegistry(t)
	if _, err := r.Execute(context.Background(), "cad_model",
		`{"path":"../escape.stl","primitives":[{"type":"box","x":1,"y":1,"z":1}]}`); err == nil {
		t.Fatal("a path outside the workspace must be refused")
	}
}

// TestFitCheckReportsTheGapNotAVibe: a hinge answer without a millimetre value
// is useless, and "tight" without the number is what fails a print.
func TestFitCheckReportsTheGapNotAVibe(t *testing.T) {
	r, _ := newRegistry(t)
	out, err := r.Execute(context.Background(), "fit_check",
		`{"hole_radius":0.70,"shaft_radius":0.50,"outer_radius":1.60}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "0.200 mm") {
		t.Fatalf("the clearance value is missing:\n%s", out)
	}
	if !strings.Contains(out, "적합") {
		t.Fatalf("0.2 mm should read as a working hinge fit:\n%s", out)
	}
	if !strings.Contains(out, "벽 두께 0.900 mm") {
		t.Fatalf("wall thickness is missing:\n%s", out)
	}

	// An interference fit must be refused, not described politely.
	out, err = r.Execute(context.Background(), "fit_check", `{"hole_radius":0.4,"shaft_radius":0.5}`)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out, "간섭") {
		t.Fatalf("a shaft larger than its bore was not called interference:\n%s", out)
	}
}
