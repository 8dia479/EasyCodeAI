package tools

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"

	"github.com/8dia479/EasyCodeAI/internal/cad"
)

// cad_tools and cad_export are the modelling side of the agent.
//
// Two separate jobs, on purpose. "model" builds a parametric scene in the
// vocabulary of a CAD program (box, cylinder, sphere, torus) and saves both an
// OpenSCAD program and a triangle mesh. "export" answers questions about a
// model that already exists — size, triangle count, whether the surface is
// closed — and converts between STL and OBJ.
//
// A coding agent that cannot state a model's dimensions is not helping anyone
// print it, and a number it guessed is worse than no number.

// primitiveSpec is one requested shape.
type primitiveSpec struct {
	kind   string
	size   cad.Vec3
	radius float64
	height float64
	minor  float64
	at     cad.Vec3
}

// parsePrimitives reads the model argument, which is a JSON-friendly list of
// primitive objects.
func parsePrimitives(raw []any) ([]primitiveSpec, error) {
	var out []primitiveSpec
	for i, item := range raw {
		obj, ok := item.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("primitive %d is not an object", i+1)
		}
		kind := strings.ToLower(strings.TrimSpace(mustString(obj["type"])))
		if kind == "" {
			kind = strings.ToLower(strings.TrimSpace(mustString(obj["kind"])))
		}
		p := primitiveSpec{kind: kind}
		p.size = cad.Vec3{
			X: floatValue(obj["x"]),
			Y: floatValue(obj["y"]),
			Z: floatValue(obj["z"]),
		}
		// Accept size as three numbers or as one [x,y,z] array.
		if p.size.X == 0 && p.size.Y == 0 && p.size.Z == 0 {
			if arr, ok := obj["size"].([]any); ok && len(arr) == 3 {
				p.size = cad.Vec3{X: anyFloat(arr[0]), Y: anyFloat(arr[1]), Z: anyFloat(arr[2])}
			}
		}
		p.radius = firstFloat(obj, "radius", "r")
		p.height = firstFloat(obj, "height", "h")
		p.minor = firstFloat(obj, "tube", "minor")
		p.at = cad.Vec3{
			X: firstFloat(obj, "at_x", "cx"),
			Y: firstFloat(obj, "at_y", "cy"),
			Z: firstFloat(obj, "at_z", "cz"),
		}
		switch p.kind {
		case "box", "cube":
			p.kind = "box"
			if p.size.X <= 0 || p.size.Y <= 0 || p.size.Z <= 0 {
				return nil, fmt.Errorf("primitive %d: a box needs positive x, y and z", i+1)
			}
			if p.size.X > 5000 || p.size.Y > 5000 || p.size.Z > 5000 {
				return nil, fmt.Errorf("primitive %d: %v mm is larger than this tool will build (5000 mm max)", i+1, p.size.X)
			}
		case "cylinder":
			if p.radius <= 0 || p.height <= 0 {
				return nil, fmt.Errorf("primitive %d: a cylinder needs radius and height", i+1)
			}
		case "sphere":
			if p.radius <= 0 {
				return nil, fmt.Errorf("primitive %d: a sphere needs a radius", i+1)
			}
		case "torus":
			if p.radius <= 0 || p.minor <= 0 {
				return nil, fmt.Errorf("primitive %d: a torus needs radius and tube", i+1)
			}
		default:
			return nil, fmt.Errorf("primitive %d: unknown type %q (box, cylinder, sphere, torus)", i+1, kind)
		}
		out = append(out, p)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("at least one primitive is required")
	}
	if len(out) > 32 {
		return nil, fmt.Errorf("at most 32 primitives per model")
	}
	return out, nil
}

func floatValue(v any) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return 0
}

func anyFloat(v any) float64 {
	if f, ok := v.(float64); ok {
		return f
	}
	return 0
}

func firstFloat(obj map[string]any, keys ...string) float64 {
	for _, k := range keys {
		if f, ok := obj[k].(float64); ok && f != 0 {
			return f
		}
	}
	return 0
}

// buildMesh turns the requested primitives into one combined mesh, offsetting
// each into place.
func buildMesh(name string, specs []primitiveSpec) *cad.Mesh {
	combined := &cad.Mesh{Name: name, Unit: "mm"}
	for _, p := range specs {
		var part *cad.Mesh
		switch p.kind {
		case "box":
			part = cad.Box(p.size.X, p.size.Y, p.size.Z)
		case "cylinder":
			part = cad.Cylinder(p.radius, p.height, 64)
		case "sphere":
			part = cad.Sphere(p.radius, 48, 32)
		case "torus":
			part = cad.Torus(p.radius, p.minor, 64, 32)
		}
		for _, t := range part.Triangles {
			shift := func(v cad.Vec3) cad.Vec3 {
				return cad.Vec3{X: v.X + p.at.X, Y: v.Y + p.at.Y, Z: v.Z + p.at.Z}
			}
			combined.Triangles = append(combined.Triangles, cad.Triangle{
				A: shift(t.A), B: shift(t.B), C: shift(t.C),
			})
		}
	}
	return combined
}

// cadModel builds a scene and saves it next to the project.
func (r *Registry) cadModel(ctx context.Context, input map[string]any) (string, error) {
	raw, _ := input["primitives"].([]any)
	specs, err := parsePrimitives(raw)
	if err != nil {
		return "", err
	}
	name := strings.TrimSpace(mustString(input["name"]))
	if name == "" {
		name = "model"
	}
	rel := strings.TrimSpace(mustString(input["path"]))
	if rel == "" {
		rel = filepath.Join("models", name+".stl")
	}
	// Resolve refuses ".", so handle the plain case separately.
	target := r.ws.Root + string(filepath.Separator) + filepath.FromSlash(rel)
	cleanRel := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel)))
	if strings.HasPrefix(cleanRel, "..") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("path must stay inside the workspace")
	}
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return "", err
	}

	mesh := buildMesh(name, specs)
	if err := cad.WriteSTLBinary(mesh, target); err != nil {
		return "", err
	}
	lines := []string{fmt.Sprintf("model saved: %s", cleanRel), mesh.Summary()}

	// The OpenSCAD program is the editable version of the same scene. Writing
	// both means the user can change a dimension in a text editor instead of
	// asking for a whole new mesh.
	if format, _ := input["format"].(string); !strings.EqualFold(strings.TrimSpace(format), "stl-only") {
		shapes := make([]cad.Shape, 0, len(specs))
		for _, p := range specs {
			shapes = append(shapes, cad.Shape{
				Kind: p.kind, Size: p.size, Radius: p.radius,
				Height: p.height, Minor: p.minor, At: p.at,
			})
		}
		scadPath := strings.TrimSuffix(target, filepath.Ext(target)) + ".scad"
		if err := cad.WriteSCAD(name, shapes, scadPath); err != nil {
			return "", err
		}
		lines = append(lines, "editable source: "+strings.TrimSuffix(cleanRel, filepath.Ext(cleanRel))+".scad")
	}
	return strings.Join(lines, "\n"), nil
}

// cadExport inspects or converts an existing model.
func (r *Registry) cadExport(ctx context.Context, input map[string]any) (string, error) {
	rel := strings.TrimSpace(mustString(input["path"]))
	if rel == "" {
		return "", fmt.Errorf("path is required")
	}
	cleanRel := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel)))
	if strings.HasPrefix(cleanRel, "..") || filepath.IsAbs(rel) {
		return "", fmt.Errorf("path must stay inside the workspace")
	}
	source := filepath.Join(r.ws.Root, filepath.FromSlash(cleanRel))
	mesh, err := cad.Read(source)
	if err != nil {
		return "", err
	}
	lines := []string{mesh.Summary()}

	if to, _ := input["convert_to"].(string); strings.TrimSpace(to) != "" {
		ext := strings.ToLower(strings.TrimSpace(to))
		outRel := strings.TrimSuffix(cleanRel, filepath.Ext(cleanRel)) + "." + ext
		outPath := filepath.Join(r.ws.Root, filepath.FromSlash(outRel))
		switch ext {
		case "stl":
			if err := cad.WriteSTLBinary(mesh, outPath); err != nil {
				return "", err
			}
		case "obj":
			if err := cad.WriteOBJ(mesh, outPath); err != nil {
				return "", err
			}
		default:
			return "", fmt.Errorf("convert_to must be stl or obj")
		}
		info, _ := os.Stat(outPath)
		size := int64(0)
		if info != nil {
			size = info.Size()
		}
		lines = append(lines, fmt.Sprintf("converted: %s (%d bytes)", outRel, size))
	}
	if target, _ := input["scale_to_mm"].(float64); target > 0 {
		// Scaling is reported, not applied: silently rewriting geometry is the
		// kind of change that ruins a print. Say what it would become.
		size := mesh.Size()
		longest := math.Max(size.X, math.Max(size.Y, size.Z))
		if longest > 0 {
			factor := target / longest
			lines = append(lines, fmt.Sprintf("scale factor to make the longest side %.1f mm: %.4f", target, factor))
		}
	}
	return strings.Join(lines, "\n"), nil
}
