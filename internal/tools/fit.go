package tools

import (
	"context"
	"fmt"
	"strings"

	"github.com/8dia479/EasyCodeAI/internal/cad"
	"github.com/8dia479/EasyCodeAI/internal/nim"
)

// fit_check answers the question a mechanism actually depends on: will it move?
//
// A picture of a hinge proves nothing. The number that decides is the gap
// between the bore and the pin, measured in millimetres and compared with what
// a printer can hold.

func fitSpec() nim.ToolSpec {
	return nim.ToolSpec{Type: "function", Function: nim.ToolFunctionSpec{
		Name: "fit_check",
		Description: "Check whether two parts will assemble and move: radial clearance between a bore and a shaft, plus the thinnest wall around the bore. " +
			"Returns the exact millimetre gap and a verdict. Use it before claiming a hinge, bearing seat or sliding joint will work.",
		Parameters: schema(map[string]any{
			"hole_radius":  num("radius of the bore, mm"),
			"shaft_radius": num("radius of the pin or shaft, mm"),
			"outer_radius": num("optional: outer radius of the part around the bore, to check wall thickness"),
			"quantity":     integer("optional: how many parts were requested, reported back so nothing is silently dropped"),
		}, "hole_radius", "shaft_radius"),
	}}
}

func num(description string) map[string]any {
	return map[string]any{"type": "number", "description": description}
}

func (r *Registry) fitCheck(ctx context.Context, input map[string]any) (string, error) {
	hole, _ := input["hole_radius"].(float64)
	shaft, _ := input["shaft_radius"].(float64)
	if hole <= 0 || shaft <= 0 {
		return "", fmt.Errorf("hole_radius and shaft_radius must be positive millimetres")
	}
	fit := cad.RadialClearance(hole, shaft)
	lines := []string{fit.String()}
	if outer, _ := input["outer_radius"].(float64); outer > 0 {
		wall, msg := cad.MinWall(outer, hole)
		lines = append(lines, fmt.Sprintf("벽 두께 %.3f mm [바깥 r=%.3f - 구멍 r=%.3f]\n  판정: %s", wall, outer, hole, msg))
	}
	if q, _ := input["quantity"].(float64); q > 0 {
		lines = append(lines, fmt.Sprintf("요청 수량: %d개 — 각 부품의 유격을 따로 확인하세요 (같은 값이면 같은 유격)", int(q)))
	}
	if !fit.OK {
		lines = append(lines, "주의: 이 조합으로는 조립되지 않습니다. 구멍을 키우거나 축을 줄이세요.")
	}
	return strings.Join(lines, "\n"), nil
}
