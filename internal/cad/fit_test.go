package cad

import "testing"

// TestClearanceThresholds pins the guidance itself. A value that flips from
// "turns freely" to "interference" without a test is how a hinge ends up
// unassemblable.
func TestClearanceThresholds(t *testing.T) {
	cases := []struct {
		hole, shaft float64
		ok          bool
		mustSay     string
	}{
		{0.5, 0.5, false, "간섭"},
		{0.55, 0.5, true, "빡빡함"},
		{0.7, 0.5, true, "적합"},
		{1.2, 0.5, true, "느슨함"},
	}
	for _, c := range cases {
		f := RadialClearance(c.hole, c.shaft)
		if f.OK != c.ok {
			t.Errorf("clearance %.2f: OK=%v, want %v", f.Diameter, f.OK, c.ok)
		}
		if !contains(f.Verdict, c.mustSay) {
			t.Errorf("clearance %.2f: verdict %q should mention %q", f.Diameter, f.Verdict, c.mustSay)
		}
	}
	// The exact radial number must be reported, not a category alone.
	if f := RadialClearance(0.7, 0.5); f.Diameter < 0.199 || f.Diameter > 0.201 {
		t.Errorf("clearance value is wrong: %v", f.Diameter)
	}
}

func TestMinWallWarnsBeforePartsBreak(t *testing.T) {
	if _, msg := MinWall(1.6, 1.4); !contains(msg, "얇") {
		t.Fatalf("a 0.2 mm wall must be called thin, got %q", msg)
	}
	if _, msg := MinWall(1.6, 0.5); !contains(msg, "양호") {
		t.Fatalf("a 1.1 mm wall should be fine, got %q", msg)
	}
}
