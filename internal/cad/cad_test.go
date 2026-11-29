package cad

import (
	"math"
	"path/filepath"
	"testing"
)

// TestSolidsAreClosedAndMeasureCorrectly is the whole contract: a box the user
// asked to be 10x20x30 must measure 10x20x30 and be watertight. A CAD tool that
// reports the wrong number is worse than none.
func TestSolidsAreClosedAndMeasureCorrectly(t *testing.T) {
	box := Box(10, 20, 30)
	size := box.Size()
	if math.Abs(size.X-10) > 1e-9 || math.Abs(size.Y-20) > 1e-9 || math.Abs(size.Z-30) > 1e-9 {
		t.Fatalf("box size = %v, want 10x20x30", size)
	}
	if v := box.Volume(); math.Abs(v-6000) > 1e-6 {
		t.Fatalf("box volume = %v, want 6000", v)
	}
	if e := box.Edges(); e.Open != 0 || e.NonManifold != 0 {
		t.Fatalf("box is not closed: %+v", e)
	}

	cyl := Cylinder(5, 10, 128)
	if v, want := cyl.Volume(), math.Pi*25*10; math.Abs(v-want)/want > 0.01 {
		t.Fatalf("cylinder volume = %v, want ~%v", v, want)
	}
	if e := cyl.Edges(); e.Open != 0 {
		t.Fatalf("cylinder has %d open edges", e.Open)
	}

	sph := Sphere(10, 64, 48)
	if v, want := sph.Volume(), 4.0/3*math.Pi*1000; math.Abs(v-want)/want > 0.02 {
		t.Fatalf("sphere volume = %v, want ~%v", v, want)
	}

	tor := Torus(20, 5, 64, 32)
	if v, want := tor.Volume(), 2*math.Pi*math.Pi*20*25; math.Abs(v-want)/want > 0.02 {
		t.Fatalf("torus volume = %v, want ~%v", v, want)
	}
	if e := tor.Edges(); e.Open != 0 {
		t.Fatalf("torus has %d open edges", e.Open)
	}
}

// TestRoundTripThroughSTL: what is written must read back identically.
func TestRoundTripThroughSTL(t *testing.T) {
	path := filepath.Join(t.TempDir(), "part.stl")
	src := Cylinder(4, 12, 32)
	if err := WriteSTLBinary(src, path); err != nil {
		t.Fatal(err)
	}
	back, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Triangles) != len(src.Triangles) {
		t.Fatalf("triangles %d != %d", len(back.Triangles), len(src.Triangles))
	}
	if a, b := src.Volume(), back.Volume(); math.Abs(a-b) > 0.5 {
		t.Fatalf("volume changed on round trip: %v -> %v", a, b)
	}
	if e := back.Edges(); e.Open != 0 {
		t.Fatalf("round trip broke the surface: %+v", e)
	}
}

// TestOpenBoxIsReportedAsOpen: an unclosed surface must not be called
// watertight, because that is the check that decides whether a print works.
func TestOpenBoxIsReportedAsOpen(t *testing.T) {
	m := Box(10, 10, 10)
	m.Triangles = m.Triangles[:len(m.Triangles)-2] // remove one side
	if e := m.Edges(); e.Open == 0 {
		t.Fatal("a missing face was still reported as watertight")
	}
}

// TestOBJRoundTrip: interface files must survive too.
func TestOBJRoundTrip(t *testing.T) {
	path := filepath.Join(t.TempDir(), "part.obj")
	src := Box(2, 3, 4)
	if err := WriteOBJ(src, path); err != nil {
		t.Fatal(err)
	}
	back, err := Read(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(back.Triangles) != len(src.Triangles) {
		t.Fatalf("obj triangles %d != %d", len(back.Triangles), len(src.Triangles))
	}
}

// TestWriteSCADIsValidOpenSCAD: the editable source has to name every shape.
func TestWriteSCADIsValidOpenSCAD(t *testing.T) {
	path := filepath.Join(t.TempDir(), "part.scad")
	err := WriteSCAD("part", []Shape{
		{Kind: "box", Size: Vec3{10, 20, 30}},
		{Kind: "cylinder", Radius: 3, Height: 12, At: Vec3{Z: 20}},
	}, path)
	if err != nil {
		t.Fatal(err)
	}
	body, err := readFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{"cube([10.0000, 20.0000, 30.0000]", "cylinder(r=3.0000, h=12.0000"} {
		if !contains(body, want) {
			t.Fatalf("SCAD is missing %q:\n%s", want, body)
		}
	}
}
