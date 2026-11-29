# CAD 환경 최종 정리

작성일 2026-11-29.

---

## 1. 세 계층

| 계층 | 위치 | 할 수 있는 것 | 없는 것 |
|---|---|---|---|
| **휴대폰** | Termux arm64 | OpenSCAD 모델링, STL, trimesh 검증, meshio 변환, numpy/scipy/sympy | OCC(B-rep), gmsh, ccx, ParaView |
| **relay** | 192.168.219.21 | OpenSCAD, Python, 기존 힌지 작업물(`~/easycode-cad/`) | gmsh, ccx, FreeCAD |
| **Windows foldable-cad** | **이번에 접근 불가** | (보고된 바로는 FreeCAD·Gmsh 4.15.2·CalculiX 2.23·CadQuery·build123d·OCP) | — |

## 2. 실제 설치 현황

### 휴대폰

| 구분 | 도구 |
|---|---|
| 설치·동작 | OpenSCAD 2026.01.08, Python 3.13.13, numpy 2.4.4, scipy, sympy 1.14.0, trimesh 5.2.2, meshio 5.3.5, pandas 3.1.1, matplotlib 3.11.0, node 26.3.1, rust 1.96.0, go 1.26.4, git, clang, cmake, ninja, make |
| 설치 불가 | cadquery, build123d, OCP, gmsh(py), pyvista |
| 실행 불가 | FreeCAD, Gmsh, Netgen, CalculiX, Blender, ParaView, Code_Aster, Elmer |

### relay

| 구분 | 도구 |
|---|---|
| 동작 | openscad, python3, easycode3 데몬(9445/9446) |
| 없음 | gmsh, ccx, freecadcmd |

## 3. 작업 배분 (현재 검증된 범위)

| 작업 | 담당 | 검증 |
|---|---|---|
| 형상 설계(파라메트릭) | 휴대폰 OpenSCAD | **PASS** |
| STL 생성 | 휴대폰 | **PASS** (43146 bytes) |
| 형상 검증 | 휴대폰 trimesh | **PASS** (watertight, 13992.61 mm³) |
| 포맷 변환 | 휴대폰 meshio | 도구 등록됨 |
| STEP 출력 | **미확정** | OCC 있는 환경 필요 — 미검증 |
| 메시 생성 | **미확정** | gmsh 있는 환경 필요 — 미검증 |
| FEM 해석 | **미확정** | CalculiX 있는 환경 필요 — 미검증 |

## 4. MCP 구성

| 서버 | 도구 수 | 경로 |
|---|---:|---|
| phone-cad | 9 | `~/easycode_phone_mcp.py` |
| phone-files | 16 | `$PREFIX/bin/mcp-server-filesystem` |
| **합계** | **25** | `~/.easycode/mcp.json` |

## 5. 기어리스 워터드롭 힌지 작업을 위한 준비 상태

| 준비 항목 | 상태 |
|---|---|
| 휴대폰에서 파라메트릭 모델 작성 | **가능** |
| STL 뷰어/검증 | **가능** (trimesh) |
| MCP 로 모델 생성 자동화 | **가능** (`scad_build`) |
| MCP 로 형상 수치 확인 | **가능** (`shape_report`) |
| 서버로 파일 전달 | **가능** (`/run`, `/sandbox`) |
| STEP/해석이 필요할 때 | **경로 미확정** |

## 6. 남은 결정 사항

기어리스 워터드롭 힌지를 **어디까지 이 휴대폰에서** 처리할지 정해야 한다.

- STL 까지면 **지금 바로 시작 가능하다.**
- STEP·메시·해석이 필요하면 OCC/gmsh/ccx 가 있는 환경이 필요하고,
  그 환경은 이번에 접근하지 못했다(Windows foldable-cad).

이 점을 실제 검증 결과와 함께 명확히 남긴다.
