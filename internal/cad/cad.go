// Package cad reads and writes the model formats a 3D/CAD workflow actually
// uses, without a third-party dependency.
//
// The agent can already write text files, so the missing piece is not "save a
// file" — it is being able to say something true about a model: how many
// triangles, whether the surface is closed, what the dimensions are, whether
// the STL is what was meant. Those questions are answered here for STL (binary
// and ASCII), OBJ, and an OpenSCAD scene description.
//
// The geometry kit is deliberately small: box, cylinder, sphere, torus. That
// covers what people ask a coding agent to build — a bracket, a wheel, an
// enclosure, a spacer — and every one is parameterised, so the result is a
// model somebody can edit rather than a baked blob.
package cad

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// Triangle is one face in world coordinates.
type Triangle struct {
	A, B, C Vec3
}

// Vec3 is a point or direction.
type Vec3 struct{ X, Y, Z float64 }

// Sub subtracts.
func (v Vec3) Sub(o Vec3) Vec3 { return Vec3{v.X - o.X, v.Y - o.Y, v.Z - o.Z} }

// Cross is the cross product.
func (v Vec3) Cross(o Vec3) Vec3 {
	return Vec3{
		v.Y*o.Z - v.Z*o.Y,
		v.Z*o.X - v.X*o.Z,
		v.X*o.Y - v.Y*o.X,
	}
}

// Len is the vector length.
func (v Vec3) Len() float64 { return math.Sqrt(v.X*v.X + v.Y*v.Y + v.Z*v.Z) }

// Normal is the unit face normal, or zero for a degenerate triangle.
func (t Triangle) Normal() Vec3 {
	n := t.B.Sub(t.A).Cross(t.C.Sub(t.A))
	if l := n.Len(); l > 0 {
		return Vec3{n.X / l, n.Y / l, n.Z / l}
	}
	return Vec3{}
}

// Mesh is a triangle list plus the facts the tools report.
type Mesh struct {
	Name      string
	Triangles []Triangle
	// Unit is the declared unit. STL has no unit field; the convention for 3D
	// printing is millimetres, and guessing otherwise would be a measurement
	// invented by the program.
	Unit string
	// ASCII records the storage format so a rewrite does not silently change
	// the file size by a factor of five.
	ASCII bool
}

// Bounds is the axis-aligned bounding box.
func (m Mesh) Bounds() (min, max Vec3) {
	if len(m.Triangles) == 0 {
		return Vec3{}, Vec3{}
	}
	min = m.Triangles[0].A
	max = min
	visit := func(v Vec3) {
		min.X = math.Min(min.X, v.X)
		min.Y = math.Min(min.Y, v.Y)
		min.Z = math.Min(min.Z, v.Z)
		max.X = math.Max(max.X, v.X)
		max.Y = math.Max(max.Y, v.Y)
		max.Z = math.Max(max.Z, v.Z)
	}
	for _, t := range m.Triangles {
		visit(t.A)
		visit(t.B)
		visit(t.C)
	}
	return min, max
}

// Size is the bounding box extent.
func (m Mesh) Size() Vec3 {
	min, max := m.Bounds()
	return Vec3{max.X - min.X, max.Y - min.Y, max.Z - min.Z}
}

// SurfaceArea sums the triangle areas.
func (m Mesh) SurfaceArea() float64 {
	var total float64
	for _, t := range m.Triangles {
		total += t.B.Sub(t.A).Cross(t.C.Sub(t.A)).Len() / 2
	}
	return total
}

// Volume is the volume enclosed by the surface, via the divergence theorem. A
// mesh that is not closed has no well-defined volume, so callers show the
// closedness test separately rather than presenting one number as the other.
func (m Mesh) Volume() float64 {
	var total float64
	for _, t := range m.Triangles {
		a, b, c := t.A, t.B, t.C
		total += (a.X*(b.Y*c.Z-b.Z*c.Y) - a.Y*(b.X*c.Z-b.Z*c.X) + a.Z*(b.X*c.Y-b.Y*c.X)) / 6
	}
	return math.Abs(total)
}

// EdgeStats describes how well edges are shared: the cheap way to tell whether
// a mesh is a closed solid.
type EdgeStats struct {
	Edges       int
	Open        int // used by exactly one triangle
	NonManifold int // used by three or more
}

// Edges counts how many triangles share each undirected edge.
func (m Mesh) Edges() EdgeStats {
	key := func(v Vec3) Vec3 {
		// Quantise so float noise does not split an edge in two. STL writes six
		// decimals, so a tenth of a micron is a safe granularity for a
		// millimetre model.
		r := func(x float64) float64 { return math.Round(x*1e4) / 1e4 }
		return Vec3{r(v.X), r(v.Y), r(v.Z)}
	}
	less := func(a, b Vec3) bool {
		if a.X != b.X {
			return a.X < b.X
		}
		if a.Y != b.Y {
			return a.Y < b.Y
		}
		return a.Z < b.Z
	}
	counts := map[[2]Vec3]int{}
	for _, t := range m.Triangles {
		a, b, c := key(t.A), key(t.B), key(t.C)
		for _, pair := range [][2]Vec3{{a, b}, {b, c}, {c, a}} {
			p := pair
			if less(p[1], p[0]) {
				p[0], p[1] = p[1], p[0]
			}
			counts[p]++
		}
	}
	stats := EdgeStats{Edges: len(counts)}
	for _, n := range counts {
		switch {
		case n == 1:
			stats.Open++
		case n > 2:
			stats.NonManifold++
		}
	}
	return stats
}

// Read loads a mesh from STL or OBJ, choosing the parser by content so a .stl
// that is really ASCII still works.
func Read(path string) (*Mesh, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	head = head[:n]
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return nil, err
	}
	name := filepath.Base(path)
	switch {
	case isSTLASCII(head):
		return readSTLASCII(f, name)
	case looksBinarySTL(head, info.Size()):
		return readSTLBinary(f, name, info.Size())
	case strings.EqualFold(filepath.Ext(path), ".obj") || containsOBJ(head):
		return readOBJ(f, name)
	default:
		return readSTLBinary(f, name, info.Size())
	}
}

func isSTLASCII(head []byte) bool {
	t := strings.ToLower(string(head))
	t = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(t), "solid"))
	// "solid" alone proves nothing — many binary files start with that word.
	return strings.Contains(t, "facet")
}

func looksBinarySTL(head []byte, size int64) bool {
	if len(head) < 84 {
		return false
	}
	count := binary.LittleEndian.Uint32(head[80:84])
	return int64(84)+int64(count)*50 == size
}

func containsOBJ(head []byte) bool {
	for _, line := range strings.Split(string(head), "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "v ") || strings.HasPrefix(line, "f ") {
			return true
		}
	}
	return false
}

func readSTLBinary(r io.Reader, name string, size int64) (*Mesh, error) {
	header := make([]byte, 84)
	if _, err := io.ReadFull(r, header); err != nil {
		return nil, fmt.Errorf("read STL header: %w", err)
	}
	count := binary.LittleEndian.Uint32(header[80:84])
	if int64(84)+int64(count)*50 > size {
		return nil, fmt.Errorf("STL claims %d triangles but the file is only %d bytes", count, size)
	}
	m := &Mesh{Name: name, Unit: "mm"}
	buf := make([]byte, 50)
	for i := uint32(0); i < count; i++ {
		if _, err := io.ReadFull(r, buf); err != nil {
			return nil, fmt.Errorf("read triangle %d: %w", i, err)
		}
		read := func(off int) Vec3 {
			return Vec3{
				X: float64(math.Float32frombits(binary.LittleEndian.Uint32(buf[off:]))),
				Y: float64(math.Float32frombits(binary.LittleEndian.Uint32(buf[off+4:]))),
				Z: float64(math.Float32frombits(binary.LittleEndian.Uint32(buf[off+8:]))),
			}
		}
		m.Triangles = append(m.Triangles, Triangle{A: read(12), B: read(24), C: read(36)})
	}
	return m, nil
}

func readSTLASCII(r io.Reader, name string) (*Mesh, error) {
	m := &Mesh{Name: name, Unit: "mm", ASCII: true}
	var cur []Vec3
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 4 || fields[0] != "vertex" {
			continue
		}
		x, e1 := strconv.ParseFloat(fields[1], 64)
		y, e2 := strconv.ParseFloat(fields[2], 64)
		z, e3 := strconv.ParseFloat(fields[3], 64)
		if e1 != nil || e2 != nil || e3 != nil {
			continue
		}
		cur = append(cur, Vec3{x, y, z})
		if len(cur) == 3 {
			m.Triangles = append(m.Triangles, Triangle{A: cur[0], B: cur[1], C: cur[2]})
			cur = cur[:0]
		}
	}
	return m, sc.Err()
}

func readOBJ(r io.Reader, name string) (*Mesh, error) {
	m := &Mesh{Name: name, Unit: "mm", ASCII: true}
	var verts []Vec3
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 1<<20), 8<<20)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) == 0 {
			continue
		}
		switch fields[0] {
		case "v":
			if len(fields) < 4 {
				continue
			}
			x, _ := strconv.ParseFloat(fields[1], 64)
			y, _ := strconv.ParseFloat(fields[2], 64)
			z, _ := strconv.ParseFloat(fields[3], 64)
			verts = append(verts, Vec3{x, y, z})
		case "f":
			var idx []int
			for _, f := range fields[1:] {
				part := strings.SplitN(f, "/", 2)[0] // v, v/vt, v//vn, v/vt/vn
				i, err := strconv.Atoi(part)
				if err != nil {
					continue
				}
				if i < 0 {
					i = len(verts) + i
				} else {
					i--
				}
				if i >= 0 && i < len(verts) {
					idx = append(idx, i)
				}
			}
			for k := 1; k+1 < len(idx); k++ { // fan-triangulate a polygon
				m.Triangles = append(m.Triangles, Triangle{verts[idx[0]], verts[idx[k]], verts[idx[k+1]]})
			}
		}
	}
	return m, sc.Err()
}

// WriteSTLBinary saves the mesh in the format every slicer and CAD viewer opens.
func WriteSTLBinary(m *Mesh, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	f, err := os.Create(path)
	if err != nil {
		return err
	}
	defer f.Close()
	w := bufio.NewWriter(f)
	header := make([]byte, 80)
	copy(header, []byte("EasyCodeAI CAD export"))
	if _, err := w.Write(header); err != nil {
		return err
	}
	count := make([]byte, 4)
	binary.LittleEndian.PutUint32(count, uint32(len(m.Triangles)))
	if _, err := w.Write(count); err != nil {
		return err
	}
	buf := make([]byte, 50)
	put := func(off int, v Vec3) {
		binary.LittleEndian.PutUint32(buf[off:], math.Float32bits(float32(v.X)))
		binary.LittleEndian.PutUint32(buf[off+4:], math.Float32bits(float32(v.Y)))
		binary.LittleEndian.PutUint32(buf[off+8:], math.Float32bits(float32(v.Z)))
	}
	for _, t := range m.Triangles {
		put(0, t.Normal())
		put(12, t.A)
		put(24, t.B)
		put(36, t.C)
		buf[48], buf[49] = 0, 0
		if _, err := w.Write(buf); err != nil {
			return err
		}
	}
	return w.Flush()
}

// WriteOBJ saves an OBJ with one vertex block per triangle, for editors that
// want a plain index list.
func WriteOBJ(m *Mesh, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# EasyCodeAI\n# %s\n", m.Name)
	for _, t := range m.Triangles {
		for _, v := range []Vec3{t.A, t.B, t.C} {
			fmt.Fprintf(&b, "v %.6f %.6f %.6f\n", v.X, v.Y, v.Z)
		}
	}
	for i := 0; i < len(m.Triangles); i++ {
		base := i*3 + 1
		fmt.Fprintf(&b, "f %d %d %d\n", base, base+1, base+2)
	}
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

// ── primitives ─────────────────────────────────────────────────────────────

// Box is a closed box centred on the origin.
func Box(sx, sy, sz float64) *Mesh {
	hx, hy, hz := sx/2, sy/2, sz/2
	v := []Vec3{
		{-hx, -hy, -hz}, {hx, -hy, -hz}, {hx, hy, -hz}, {-hx, hy, -hz},
		{-hx, -hy, hz}, {hx, -hy, hz}, {hx, hy, hz}, {-hx, hy, hz},
	}
	quads := [][4]int{
		{0, 3, 2, 1}, // -z
		{4, 5, 6, 7}, // +z
		{0, 1, 5, 4}, // -y
		{2, 3, 7, 6}, // +y
		{1, 2, 6, 5}, // +x
		{0, 4, 7, 3}, // -x
	}
	m := &Mesh{Name: "box", Unit: "mm"}
	for _, q := range quads {
		m.Triangles = append(m.Triangles,
			Triangle{v[q[0]], v[q[1]], v[q[2]]},
			Triangle{v[q[0]], v[q[2]], v[q[3]]})
	}
	return m
}

// Cylinder is a closed cylinder along Z, with caps.
func Cylinder(radius, height float64, segments int) *Mesh {
	if segments < 3 {
		segments = 3
	}
	if segments > 512 {
		segments = 512
	}
	m := &Mesh{Name: "cylinder", Unit: "mm"}
	hz := height / 2
	ring := func(z float64) []Vec3 {
		out := make([]Vec3, segments)
		for i := range out {
			a := 2 * math.Pi * float64(i) / float64(segments)
			out[i] = Vec3{radius * math.Cos(a), radius * math.Sin(a), z}
		}
		return out
	}
	bottom, top := ring(-hz), ring(hz)
	centreBottom, centreTop := Vec3{0, 0, -hz}, Vec3{0, 0, hz}
	for i := 0; i < segments; i++ {
		j := (i + 1) % segments
		m.Triangles = append(m.Triangles,
			Triangle{bottom[i], bottom[j], top[j]},
			Triangle{bottom[i], top[j], top[i]},
			Triangle{centreBottom, bottom[j], bottom[i]},
			Triangle{centreTop, top[i], top[j]})
	}
	return m
}

// Sphere is a UV sphere.
func Sphere(radius float64, segments, rings int) *Mesh {
	if segments < 3 {
		segments = 3
	}
	if rings < 2 {
		rings = 2
	}
	m := &Mesh{Name: "sphere", Unit: "mm"}
	at := func(ring, seg int) Vec3 {
		phi := math.Pi * float64(ring) / float64(rings)
		theta := 2 * math.Pi * float64(seg) / float64(segments)
		return Vec3{
			radius * math.Sin(phi) * math.Cos(theta),
			radius * math.Sin(phi) * math.Sin(theta),
			radius * math.Cos(phi),
		}
	}
	for r := 0; r < rings; r++ {
		for s := 0; s < segments; s++ {
			a, b := at(r, s), at(r, s+1)
			c, d := at(r+1, s+1), at(r+1, s)
			if r != 0 {
				m.Triangles = append(m.Triangles, Triangle{a, b, d})
			}
			if r != rings-1 {
				m.Triangles = append(m.Triangles, Triangle{b, c, d})
			}
		}
	}
	return m
}

// Torus is a ring around Z, for tyres and O-rings.
func Torus(major, minor float64, majorSegments, minorSegments int) *Mesh {
	if majorSegments < 3 {
		majorSegments = 3
	}
	if minorSegments < 3 {
		minorSegments = 3
	}
	m := &Mesh{Name: "torus", Unit: "mm"}
	at := func(i, j int) Vec3 {
		u := 2 * math.Pi * float64(i) / float64(majorSegments)
		v := 2 * math.Pi * float64(j) / float64(minorSegments)
		r := major + minor*math.Cos(v)
		return Vec3{r * math.Cos(u), r * math.Sin(u), minor * math.Sin(v)}
	}
	for i := 0; i < majorSegments; i++ {
		for j := 0; j < minorSegments; j++ {
			a, b := at(i, j), at(i+1, j)
			c, d := at(i+1, j+1), at(i, j+1)
			m.Triangles = append(m.Triangles,
				Triangle{a, b, c}, Triangle{a, c, d})
		}
	}
	return m
}

// ── OpenSCAD ───────────────────────────────────────────────────────────────

// Shape is one primitive in a scene description, in OpenSCAD's vocabulary so
// the generated file can be edited by the same tools people already use.
type Shape struct {
	Kind   string // box | cylinder | sphere | torus
	Size   Vec3   // box
	Radius float64
	Height float64
	Minor  float64
	At     Vec3
}

// WriteSCAD saves a scene as an OpenSCAD program. Dimensions stay literal and
// named in comments, so changing one does not mean reading geometry code.
func WriteSCAD(name string, shapes []Shape, path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "// %s — created by EasyCodeAI\n", name)
	fmt.Fprintf(&b, "// Render:  openscad -o model.stl %s\n\n", filepath.Base(path))
	b.WriteString("$fn = 64;\n\n")
	for _, s := range shapes {
		switch s.Kind {
		case "box":
			fmt.Fprintf(&b, "translate([%.4f, %.4f, %.4f]) cube([%.4f, %.4f, %.4f], center=true);\n",
				s.At.X, s.At.Y, s.At.Z, nonZero(s.Size.X), nonZero(s.Size.Y), nonZero(s.Size.Z))
		case "cylinder":
			fmt.Fprintf(&b, "translate([%.4f, %.4f, %.4f]) cylinder(r=%.4f, h=%.4f, center=true);\n",
				s.At.X, s.At.Y, s.At.Z, nonZero(s.Radius), nonZero(s.Height))
		case "sphere":
			fmt.Fprintf(&b, "translate([%.4f, %.4f, %.4f]) sphere(r=%.4f);\n",
				s.At.X, s.At.Y, s.At.Z, nonZero(s.Radius))
		case "torus":
			fmt.Fprintf(&b, "translate([%.4f, %.4f, %.4f]) rotate_extrude() translate([%.4f, 0, 0]) circle(r=%.4f);\n",
				s.At.X, s.At.Y, s.At.Z, nonZero(s.Radius), nonZero(s.Minor))
		default:
			return fmt.Errorf("unknown shape %q", s.Kind)
		}
	}
	b.WriteString("\n")
	return os.WriteFile(path, []byte(b.String()), 0o644)
}

func nonZero(v float64) float64 {
	if v == 0 {
		return 1
	}
	return v
}

// Summary is the model-readable description of a mesh. It leads with the facts
// that decide whether an export is usable at all.
func (m *Mesh) Summary() string {
	size := m.Size()
	edges := m.Edges()
	var b strings.Builder
	fmt.Fprintf(&b, "%s: %d triangles, %s\n", m.Name, len(m.Triangles), formatKind(m.ASCII))
	fmt.Fprintf(&b, "size %.2f x %.2f x %.2f %s\n", size.X, size.Y, size.Z, m.Unit)
	fmt.Fprintf(&b, "volume %.2f %s^3 (enclosed by the surface)\n", m.Volume(), m.Unit)
	fmt.Fprintf(&b, "surface area %.2f %s^2\n", m.SurfaceArea(), m.Unit)
	if edges.Open == 0 && edges.NonManifold == 0 {
		fmt.Fprintf(&b, "watertight: yes (%d edges, each shared by two faces)\n", edges.Edges)
	} else {
		fmt.Fprintf(&b, "watertight: no (%d open edges, %d non-manifold of %d)\n",
			edges.Open, edges.NonManifold, edges.Edges)
	}
	return b.String()
}

func formatKind(ascii bool) string {
	if ascii {
		return "ASCII"
	}
	return "binary"
}

// Extensions lists what Read accepts.
func Extensions() []string {
	out := []string{".stl", ".obj"}
	sort.Strings(out)
	return out
}
