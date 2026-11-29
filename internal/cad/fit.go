package cad

import (
	"fmt"
	"math"
)

// Fit is the measurement that decides whether a mechanism moves: how much room
// there is between a bore and the shaft that goes through it.
//
// A hinge that is 0.02 mm too tight is a solid block of metal; one that is
// 0.5 mm loose rattles. Neither failure shows up in a screenshot, and neither
// is visible from a triangle count. It has to be measured.
type Fit struct {
	HoleRadius  float64
	ShaftRadius float64
	Diameter    float64 // radial clearance, the number a machinist quotes
	OK          bool
	Verdict     string
}

// RadialClearance is (hole - shaft), reported per side.
func RadialClearance(holeRadius, shaftRadius float64) Fit {
	f := Fit{HoleRadius: holeRadius, ShaftRadius: shaftRadius}
	f.Diameter = holeRadius - shaftRadius
	switch {
	case math.IsNaN(f.Diameter) || f.Diameter <= 0:
		f.Verdict = "간섭: 구멍이 축보다 작아 조립이 불가능합니다"
	case f.Diameter < 0.05:
		f.Verdict = "매우 빡빡함: 프린터 공차(보통 0.05mm)보다 작습니다. 손으로 돌리기 어렵습니다"
	case f.Diameter < 0.10:
		f.Verdict = "빡빡함: FDM 프린트에서 뻑뻑할 수 있습니다. 리밍이나 드릴 후가공이 필요합니다"
	case f.Diameter <= 0.30:
		f.Verdict = "적합: 힌지·회전 조인트에 일반적인 유격입니다"
	case f.Diameter <= 0.60:
		f.Verdict = "느슨함: 흔들림이 생깁니다. 정밀 위치가 필요한 기구에는 크고, 분리식 조인트에는 괜찮습니다"
	default:
		f.Verdict = "매우 느슨함: 유격이 과도합니다. 베어링이나 부싱이 필요합니다"
	}
	f.OK = f.Diameter >= 0.05
	return f
}

// String is the line a user should see, with millimetre values they can check
// against a caliper.
func (f Fit) String() string {
	return fmt.Sprintf("유격(반경 기준) %.3f mm  [구멍 r=%.3f / 축 r=%.3f]\n  판정: %s",
		f.Diameter, f.HoleRadius, f.ShaftRadius, f.Verdict)
}

// MinWall is the thinnest wall between a bore and the outside of a part. A
// printed hinge fails by cracking there, long before it fails anywhere else.
func MinWall(outerRadius, boreRadius float64) (float64, string) {
	wall := outerRadius - boreRadius
	msg := ""
	switch {
	case wall <= 0:
		msg = "벽 없음: 구멍이 부품 밖으로 나갔습니다"
	case wall < 0.4:
		msg = "벽이 너무 얇음: 프린트 중에 찢어지거나 사용 중에 금이 갑니다"
	case wall < 0.8:
		msg = "벽이 얇음: 0.4mm 노즐에서 1줄 정도입니다. 조심해서 다루세요"
	default:
		msg = "벽 두께 양호"
	}
	return wall, msg
}
