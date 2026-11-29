# 휴대폰 환경 조사

조사일 2026-11-29. 모든 값은 `ssh phone` 세션에서 직접 실행해 얻었다.

---

## 1. 하드웨어·OS

| 항목 | 값 | 명령 |
|---|---|---|
| Android | 17 | `getprop ro.build.version.release` |
| ABI | arm64-v8a | `getprop ro.product.cpu.abi` |
| 커널 아키텍처 | aarch64 | `uname -m` |
| CPU 코어 | 4 | `nproc` |
| RAM 전체 | 11,114 MB | `free -m` |
| RAM 여유 | 3,470~4,273 MB | `free -m` (시점별 변동) |
| 저장공간 | 223 GB 중 111 GB 사용, **111 GB 여유** | `df -h $HOME` |
| Termux | googleplay.2026.10.09 | `termux-info` |
| 접속 | SSH 9022, 사용자 `u0_a403` | — |

## 2. 사전 설치된 도구 (조사 시점)

| 도구 | 상태 | 경로 |
|---|---|---|
| python3 | OK 3.13.13 | `$PREFIX/bin/python3` |
| git | OK | `$PREFIX/bin/git` |
| clang | OK | `$PREFIX/bin/clang` |
| cmake | OK | `$PREFIX/bin/cmake` |
| ninja | OK | `$PREFIX/bin/ninja` |
| make | OK | `$PREFIX/bin/make` |
| pkg-config | OK | `$PREFIX/bin/pkg-config` |
| ssh | OK | `$PREFIX/bin/ssh` |
| tmux | OK | `$PREFIX/bin/tmux` |
| curl / wget / jq | OK | `$PREFIX/bin/` |
| gcc | OK | `$PREFIX/bin/gcc` |
| go | OK 1.26.4 android/arm64 | `$PREFIX/bin/go` |
| **openscad** | **OK 2026.01.08** | `$PREFIX/bin/openscad` |
| node / npm | **없음** | → 설치함 |
| rust / cargo | **없음** | → 설치함 |
| pip | OK 26.1.2 | — |

`$PREFIX` = `/data/data/com.termux/files/usr`

## 3. Python 라이브러리 (조사 시점)

| 패키지 | 상태 | 버전 |
|---|---|---|
| numpy | OK | 2.4.4 |
| scipy | OK | 설치됨 |
| sympy | OK | 1.14.0 |
| meshio | OK | 5.3.5 |
| trimesh | OK | 5.2.2 |
| pandas | OK | 3.1.1 |
| matplotlib | OK | 3.11.0 |
| **cadquery** | **설치됨(2.3.0)이나 import 실패** | OCP 없음 |
| **build123d** | 없음 | OCP 필요 |
| **OCP** | **없음 — PyPI arm64 wheel 부재** | — |
| **pyvista** | 없음 | — |
| **gmsh(python)** | **없음 — wheel 부재** | — |

## 4. 실행 파일 조사

| 도구 | 상태 |
|---|---|
| openscad | **OK 2026.01.08** |
| freecad / freecadcmd | 없음 |
| gmsh | 없음 |
| ccx / calculix | 없음 |
| netgen | 없음 |
| blender | 없음 |
| paraview | 없음 |

## 5. Termux 저장소 후보 확인

```
$ apt-cache policy <pkg>
openscad  2021.01-6   (설치본이 더 최신: 2026.01.08)
nodejs    26.3.1
rust      1.96.0
gmsh      (후보 없음)
calculix  (후보 없음)
freecad   (후보 없음)
blender   (후보 없음)
```

→ **gmsh·calculix·freecad·blender 는 Termux 저장소에 패키지 자체가 없다.**

## 6. 기존 EasyCodeAI 연결 자산

| 항목 | 내용 |
|---|---|
| 폰 샌드박스 | PID 20239 `easycode /serve sandbox 6974` |
| 추가 리스너 | PID 26214 `./easycode /serve sandbox 8081` |
| 폰 easycode | `~/easycode` (arm64 PIE, Go 1.26.4 빌드) |
| MCP 설정 | `~/.easycode/mcp.json` — **작업 전 존재하지 않음** |
| NIM 키 | `~/.nim.env` (값 미기록) |
| relay | `192.168.219.21` (같은 LAN), easycode3 데몬, 9445/9446 |
| relay CAD 작업물 | `~/easycode-cad/` hinge_leaf.scad, leaf_A/B.stl, pin.stl |

## 7. go 빌드 가능 여부 (중요)

폰에 **Go 1.26.4 가 있어 직접 빌드가 가능하다.**
데스크톱 크로스 빌드는 실패한다:

| 방식 | 결과 |
|---|---|
| `GOARCH=arm64 CGO_ENABLED=0` | `underaligned TLS segment` (Android Bionic 요구 64, Go는 8) |
| `-buildmode=pie` | 같은 오류 |
| `GOARCH=arm GOARM=7` | `is 32-bit instead of 64-bit` |

→ **폰에서 직접 `go build` 해야 한다.** 실제로 그렇게 했다(§report tools).
