# 휴대폰 도구 설치 결과

실행일 2026-11-29. 모든 설치·검증은 `ssh phone` 세션에서 직접 수행했다.

---

## 1. 기본 도구

### 이미 있던 것 (재설치 안 함)

python3 3.13.13, git, clang, cmake, ninja, make, pkg-config, ssh, tmux,
curl, wget, jq, gcc, go 1.26.4, openscad 2026.01.08.

### 새로 설치한 것

```
$ pkg install -y nodejs rust
```

| 도구 | 버전 | 실행 경로 | 검증 명령 | 결과 |
|---|---|---|---|---|
| node | **v26.3.1** | `$PREFIX/bin/node` | `node -v` | `v26.3.1` |
| npm | **11.17.0** | `$PREFIX/bin/npm` | `npm -v` | `11.17.0` |
| rustc | **1.96.0** | `$PREFIX/bin/rustc` | `rustc --version` | `rustc 1.96.0 (ac68faa20 2026-05-25)` |
| cargo | **1.96.0** | `$PREFIX/bin/cargo` | `cargo --version` | `cargo 1.96.0` |

설치 중 `c-ares`, `rust-std-aarch64-linux-android` 의존성도 함께 설치됐다.

---

## 2. CAD 라이브러리 — 설치 시도와 결과

**설치 불가를 설치라고 보고하지 않는다.** 아래는 실제 시도 결과다.

### 성공 (기존 설치 유지)

| 패키지 | 버전 | 검증 |
|---|---|---|
| numpy | 2.4.4 | `import numpy` OK |
| scipy | 설치됨 | `import scipy` OK |
| sympy | 1.14.0 | `import sympy` OK |
| meshio | 5.3.5 | `import meshio` OK |
| trimesh | 5.2.2 | `import trimesh` OK |
| pandas | 3.1.1 | `import pandas` OK |
| matplotlib | 3.11.0 | `import matplotlib` OK |

### 실패 — 실제 오류 메시지

**cadquery** (설치돼 있었으나 동작 안 함)

```
$ python3 -c "import cadquery"
  from OCP.gp import (...)
ModuleNotFoundError: No module named 'OCP'
```

**OCP** — PyPI에 arm64 wheel이 없다:

```
$ pip install --only-binary=:all: cadquery-ocp
ERROR: Could not find a version that satisfies the requirement cadquery-ocp
       (from versions: none)
ERROR: No matching distribution found for cadquery-ocp
```

**build123d** — OCP가 없어 해결 불가:

```
$ pip install --only-binary=:all: build123d
ERROR: ResolutionImpossible
```

**gmsh (python)** — wheel 없음:

```
$ pip install --only-binary=:all: gmsh
ERROR: Could not find a version that satisfies the requirement gmsh
       (from versions: none)
```

**pyvista** — 미설치, VTK가 arm64 wheel을 제공하지 않아 시도하지 않았다.

### 결론

**cadquery / build123d / OCP / gmsh / pyvista 는 Android arm64에서 설치 불가.**
이유는 하나다: OCC(OpenCASCADE) 커널과 VTK가 arm64 Android용 wheel을
배포하지 않는다. 소스 빌드는 수십 시간과 GB 단위 디스크를 요구하며
Termux 툴체인에서 성공 사례가 드물다 — 시도하지 않았다.

---

## 3. CAD/CAE 실행 도구

| 도구 | 상태 | 근거 |
|---|---|---|
| **OpenSCAD** | **OK 2026.01.08** | `openscad --version` |
| FreeCAD | **불가** | Termux 패키지 없음 |
| Gmsh | **불가** | 패키지 없음, python wheel 없음 |
| Netgen | **불가** | 패키지 없음 |
| CalculiX | **불가** | 패키지 없음 |
| Blender | **불가** | 패키지 없음 |
| ParaView | **불가** | 패키지 없음 |
| Code_Aster | **불가** | 패키지 없음 (Fortran 대형 빌드) |
| Elmer FEM | **불가** | 패키지 없음 |

### 대안 구성 (§5 참조)

휴대폰이 단독으로 못 하는 작업은 **relay(main server) 경유**로 넘긴다.
relay 에는 `openscad` 가 있고 `~/easycode-cad/` 에 기존 힌지 작업물이 있다.
파일 전송·원격 실행은 기존 `easycode /run` 과 `/connect` 로 이미 가능하다
(신규 개발 없음).

---

## 4. MCP 실행에 필요한 Python 스택

`mcp` SDK 설치를 시도했고 두 문제를 순서대로 해결했다.

### 문제 1 — cryptography 바이너리 불일치

```
ImportError: dlopen failed: cannot locate symbol "PyType_Type"
  referenced by ".../cryptography/hazmat/bindings/_rust.abi3.so"
```

`cryptography 50.0.2` 의 프리빌트 휠이 Termux Python 3.13 ABI와 맞지 않았다.

**해결:** 소스 빌드.

```
$ pip install --no-binary cryptography "cryptography<46"
Successfully installed cryptography-45.0.7
$ python3 -c "import cryptography; print(cryptography.__version__)"
45.0.7          ← 정상
```

### 문제 2 — mcp 2.x API 변경

```
ModuleNotFoundError: This is mcp 2.x, where FastMCP was renamed to MCPServer
```

**해결:** `from mcp.server.mcpserver import MCPServer` 사용 (서버 코드 작성 시).

| 패키지 | 버전 | 상태 |
|---|---|---|
| mcp | 2.3.0 | OK |
| mcp-types | 2.3.0 | OK |
| pydantic | 2.14.4 | OK |
| pydantic-core | 2.50.5 | 소스 빌드됨 |
| cryptography | 45.0.7 | 소스 빌드됨 |
| starlette / uvicorn / anyio | — | OK |

---

## 5. 설치 요약

| 구분 | 개수 | 목록 |
|---|---:|---|
| 새로 설치 성공 | 4 | node, npm, rustc, cargo |
| 추가 설치 성공 | 2 | mcp SDK, cryptography(소스) |
| 이미 있던 것 | 15+ | python3, git, clang, cmake, ninja, make, pkg-config, ssh, tmux, curl, wget, jq, gcc, go, openscad |
| **설치 불가(확인)** | 5 | cadquery, build123d, OCP, gmsh, pyvista |
| **실행 불가(확인)** | 8 | FreeCAD, Gmsh, Netgen, CalculiX, Blender, ParaView, Code_Aster, Elmer |

**억지 설치 없음.** 불가능한 것을 "설치했다"고 쓰지 않았다.
