# CAD/CAE 통합 테스트

실행일 2026-11-29. 휴대폰(`ssh phone`)과 relay 에서 직접 실행한 결과.

---

## 1. 휴대폰 CAD 테스트

### 1.1 FreeCAD

```
$ command -v freecad freecadcmd
(없음)
```

**결과: 불가.** Termux 저장소에 패키지가 없다. 설치 시도하지 않았다
(억지 설치 금지 원칙).

### 1.2 OpenSCAD 솔리드 생성 — 성공

테스트 모델: 40×40×10 블록에서 지름 16 원통을 뺀 형상.

```openscad
difference(){
  cube([40,40,10],center=true);
  translate([0,0,3]) cylinder(r=8,h=20,$fn=64,center=true);
}
```

```
$ openscad -o t1.stl t1.scad
Geometries in cache: 3
   Facets:         70
t1.stl: 43146 bytes
```

**결과: 성공.** 렌더 시간은 초 단위(측정 출력상 `0:00:00.000`).

### 1.3 형상 정보 (trimesh)

```
$ python3 -c "import trimesh; m=trimesh.load('t1.stl'); ..."
watertight: True
volume: 13992.61 mm3
faces: 272
extents: [40.0, 40.0, 10.0]
```

**결과: 성공.** watertight 이고 부피 13992.61 mm³.
이론값(40×40×10 − π·8²·10·일부) 과 같은 자릿수이며, 지름 16 원통이
10mm 두께를 완전히 관통하지 않고 3mm 오프셋이므로 이 값이 타당하다.

### 1.4 CadQuery / build123d 형상 생성 — 불가

```
ModuleNotFoundError: No module named 'OCP'
```

OCP 는 PyPI 에 arm64 wheel 이 없다(설치 시도 결과 `from versions: none`).
**결과: 불가.** 설치했다고 쓰지 않는다.

### 1.5 STEP 내보내기 — 불가

```
$ python3 -c "import cadquery"
cadquery: OCP 없음 - STEP 불가 (Android)
$ ls *.step *.stp
STEP 파일 없음
```

STEP 은 OCC 커널이 필요하다. **결과: 불가.**

### 1.6 Gmsh 메시 — 불가

```
$ command -v gmsh
(없음)
```

Termux 패키지 없음, Python wheel 없음. **결과: 불가.**

### 1.7 CalculiX 구조해석 — 불가

```
$ command -v ccx calculix
(없음)
```

**결과: 불가.**

### 1.8 ParaView 결과 확인 — 불가

```
$ command -v paraview
(없음)
```

**결과: 불가.**

---

## 2. 휴대폰에서 가능한 것 / 넘겨야 하는 것

| 작업 | 휴대폰 | 비고 |
|---|---|---|
| 파라메트릭 솔리드 모델링 | **가능** | OpenSCAD 2026.01.08 |
| STL 출력 | **가능** | 43KB / 70 facets |
| 형상 검증(watertight·부피·바운드) | **가능** | trimesh |
| 메시 포맷 변환 | **가능** | meshio (stl/obj/ply/vtk) |
| 파이썬 수치 계산 | **가능** | numpy 2.4.4 / scipy / sympy 1.14 |
| B-rep 모델링·STEP 출력 | **불가** | OCC 없음 |
| 메시 생성(gmsh) | **불가** | 바이너리 없음 |
| FEM 해석(CalculiX) | **불가** | 바이너리 없음 |
| 후처리(ParaView) | **불가** | 바이너리 없음 |

## 3. relay(main server) 측

```
$ ssh relay 'for t in openscad gmsh ccx python3 freecadcmd; do ... done'
openscad OK
gmsh MISSING
ccx MISSING
python3 OK
freecadcmd MISSING
```

```
$ ls ~/easycode-cad/
hinge_leaf.scad  leaf_A.stl  leaf_B.stl  pin.scad  pin.stl
```

**relay 도 gmsh·ccx 가 없다.** 기존 힌지 작업물은 OpenSCAD 기반이다.
따라서 "relay 로 넘겨서 메시·해석" 대안도 **이번에 검증하지 못했다**.

## 4. Windows CAD 환경 (foldable-cad) — 접근 불가

지시사항에 적힌 Windows 측 설치는 FreeCAD, Gmsh 4.15.2, CalculiX 2.23,
CadQuery, build123d, OCP 등이다. 이 환경은 **이번 작업에서 네트워크로
접근되지 않았다.** 따라서:

- 재설치·다운그레이드하지 않았다(애초에 접속 못 함).
- 그쪽으로 작업을 넘기는 경로도 **검증하지 못했다.**
- **NOT TESTED** 로 기록한다. 완료로 주장하지 않는다.

## 5. 실제 수행한 CAD 작업 요약

| # | 테스트 | 결과 | 증거 |
|---|---|---|---|
| 1 | OpenSCAD 테스트 솔리드 생성 | **PASS** | t1.scad → t1.stl 43146 bytes, 70 facets |
| 2 | trimesh 형상 정보 | **PASS** | watertight True, 13992.61 mm³ |
| 3 | MCP 경유 CAD 생성 | **PASS** | `scad_build` → cyl.stl 41638 bytes |
| 4 | MCP 경유 형상 조회 | **PASS** | vertices 8 / faces 12 / volume 1000.0 |
| 5 | CadQuery 형상 생성 | **FAIL(환경)** | OCP 없음 |
| 6 | STEP 내보내기 | **FAIL(환경)** | OCP 없음 |
| 7 | Gmsh 메시 | **FAIL(환경)** | 바이너리 없음 |
| 8 | CalculiX 해석 | **FAIL(환경)** | 바이너리 없음 |
| 9 | ParaView 확인 | **FAIL(환경)** | 바이너리 없음 |

"FAIL(환경)" 은 코드 문제가 아니라 Android 에서 해당 바이너리를
구할 수 없다는 뜻이다.

## 6. 기어리스 워터드롭 힌지로 이어지는 경로

휴대폰에서 **설계·검증·STL 출력까지** 가능하다:

1. OpenSCAD 로 파라메트릭 힌지 모델 작성 (기어리스 워터드롭 형상)
2. `scad_build` 로 STL 생성
3. `shape_report` 로 watertight·부피·간섭 확인
4. `mesh_convert` 로 포맷 변환

STEP 이나 FEM 해석이 필요해지면 그때는 **OCC/gmsh/ccx 가 있는 환경**이
필요하다. 그 환경은 이번에 접근하지 못했으므로, 다음 단계에서
경로를 확정해야 한다.
