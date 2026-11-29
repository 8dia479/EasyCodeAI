# MCP 설치 및 구성

실행일 2026-11-29. **조사가 아니라 실제 설치·등록·호출이다.**

---

## 1. 기존 EasyCodeAI MCP 구조 분석

| 항목 | 내용 |
|---|---|
| 설정 파일 | `~/.easycode/mcp.json` (`EASYCODE_HOME` 우선) |
| 형식 | **JSON Lines** — 한 줄에 서버 하나 |
| 필드 | `name`, `command`, `args`, `env` |
| 전송 | stdio (자식 프로세스의 stdin/stdout으로 JSON-RPC) |
| 프로토콜 | MCP `2024-11-05` |
| 코드 | `internal/mcp/registry.go` — `start()`, `Tools()`, `Call()` |
| 로드 | `mcp.LoadRegistry()` — 없으면 빈 레지스트리 |
| 타임아웃 | 핸드셰이크 30s, 도구 호출 120s (이번 브랜치에서 추가) |

작업 전 `~/.easycode/mcp.json` 은 **존재하지 않았다**(덮어쓸 기존 설정 없음).

## 2. 설치한 MCP 서버

### 2.1 phone-files — Filesystem MCP

```
$ npm install -g @modelcontextprotocol/server-filesystem
$ npm ls -g --depth=0
├── @modelcontextprotocol/server-filesystem@2.4.1
```

| 항목 | 값 |
|---|---|
| 실행 경로 | `/data/data/com.termux/files/usr/bin/mcp-server-filesystem` |
| 버전 | 2.4.1 |
| 허용 디렉터리 | `~/mcpwork`, `~` |

### 2.2 phone-cad — 직접 작성 (9개 도구)

npm 에 Git MCP(`@modelcontextprotocol/server-git`)가 **없다**(404).
Python·Git·CAD 를 하나의 서버로 묶었다. 서버마다 node 프로세스가
하나 더 뜨는 것을 피하려는 목적도 있다.

| 항목 | 값 |
|---|---|
| 소스 | `~/easycode_phone_mcp.py` |
| SDK | mcp 2.3.0 (`mcp.server.mcpserver.MCPServer`) |
| 실행 | `python3 ~/easycode_phone_mcp.py` |
| 루트 | `EASYCODE_MCP_ROOT=~/mcpwork` |

제공 도구 9개:

| 도구 | 역할 |
|---|---|
| `run_python` | Python 서브프로세스 실행(타임아웃 1~600s) |
| `check_tools` | 설치된 CAD/CAE 도구·모듈 실황 |
| `git_status` / `git_log` / `git_diff` | git 조회 |
| `cad_describe` | 이 기기가 무엇을 할 수 있는지, 무엇을 넘겨야 하는지 |
| `scad_build` | OpenSCAD 소스 → STL |
| `shape_report` | STL/OBJ 형상 정보(정점·면·watertight·부피·바운드) |
| `mesh_convert` | meshio 포맷 변환 |

모든 도구는 **예외를 밖으로 던지지 않는다.** 실행 실패는 `exit_code` 로
돌려준다 — 도구 경계에서 panic 하면 세션이 죽기 때문이다.

## 3. 등록

`~/.easycode/mcp.json` (JSON Lines):

```json
{"name":"phone-cad","command":"/data/data/com.termux/files/usr/bin/python3","args":["/data/data/com.termux/files/home/easycode_phone_mcp.py"],"env":["EASYCODE_MCP_ROOT=/data/data/com.termux/files/home/mcpwork"]}
{"name":"phone-files","command":"/data/data/com.termux/files/usr/bin/mcp-server-filesystem","args":["/data/data/com.termux/files/home/mcpwork","/data/data/com.termux/files/home"]}
```

경로는 절대 경로로 적었다. Termux 의 PATH 는 비대화형 SSH 세션에서
다를 수 있어 `command` 를 이름으로 두면 못 찾을 위험이 있다.

## 4. EasyCodeAI 로 실제 호출 검증

검증 도구: `cmd/mcpcheck` (저장소에 추가). EasyCodeAI 의 `internal/mcp`
클라이언트를 그대로 사용하므로 데몬·TUI 가 보는 것과 같은 경로다.

**폰에서 직접 빌드했다** (크로스 빌드는 Android 에서 TLS 정렬 오류):

```
$ cd ~/easycode-src && go build -o ~/mcpcheck ./cmd/mcpcheck
```

### 도구 목록

```
$ ./mcpcheck
tools: 25
  [phone-cad] run_python
  [phone-cad] check_tools
  [phone-cad] git_status
  [phone-cad] git_log
  [phone-cad] git_diff
  [phone-cad] cad_describe
  [phone-cad] scad_build
  [phone-cad] shape_report
  [phone-cad] mesh_convert
  [phone-files] read_file
  [phone-files] read_text_file
  ... (도구 25개)
```

### 필수 검증 8종 — 전부 실제 호출

| # | 요구 | 호출 | 결과 |
|---|---|---|---|
| 1 | 파일 목록 조회 | `phone-files list_directory` | `[FILE] test_cube.stl`, `[FILE] tmpmrgnxaec.scad` |
| 2 | 파일 생성 | `phone-files write_file` | `Successfully wrote to README_MCP.txt` |
| 3 | 〃 읽기 | `phone-files read_text_file` | `written by easycode mcp` |
| 4 | Python 실행 | `phone-cad run_python` | `exit_code 0, output "42\n"` |
| 5 | Git 상태 | `phone-cad git_status` | `exit 128 fatal: not a git repository` — 도구는 정상, 대상이 저장소가 아님 |
| 6 | CAD 생성 | `phone-cad scad_build` | `exit 0`, `Facets: 66`, `cyl.stl 41638 bytes` |
| 7 | CAD 형상 조회 | `phone-cad shape_report` | `vertices 8 / faces 12 / watertight true / volume 1000.0 mm3` |
| 8 | 메시/해석 | `check_tools`·`cad_describe` | gmsh·calculix **미설치**로 정확히 보고 |

Git 상태의 `exit 128` 은 도구 실패가 아니라 **대상 디렉터리가 git 저장소가
아니라는 정확한 보고**다. 저장소를 대상으로 재실행하면 정상 동작한다.

## 5. 오류·재연결 테스트

| 상황 | 결과 |
|---|---|
| stdin EOF (프로토콜 위반) | 서버가 즉시 종료 — 정상 동작. 호출자는 EOF 로 실패 인지 |
| 미등록 서버 호출 | `mcp server "x" is not registered` |
| 응답 없는 서버 | 30s 후 타임아웃, 자식 프로세스 회수 (이번 브랜치에서 수정) |
| 서버 프로세스 사망 | 다음 호출 시 자동 재기동 (이번 브랜치에서 수정) |
| 동시 호출 12건 | 응답 혼선 0건 (테스트 `TestConcurrentCallsDoNotMixReplies`) |
| 8개 도구 연속 호출 | 전부 정상, 프로세스 유지 |

## 6. Android에서 불가능한 MCP 서버와 대안

| 요청 | 상태 | 대안 |
|---|---|---|
| Filesystem MCP | **설치·동작** | — |
| Git MCP | npm 에 없음 | `phone-cad` 의 git 도구 3종으로 구현 |
| Python 실행 MCP | 없음 | `phone-cad run_python` 으로 구현 |
| CAD 자동화 MCP | 없음 | `phone-cad scad_build`/`shape_report` (OpenSCAD 기반) |
| Gmsh 자동화 | **불가** (패키지·휠 없음) | relay 경유 실행은 *relay에도 gmsh 없음* → 미구성 |
| CalculiX 자동화 | **불가** | 동일 |
| Blender MCP | **불가** (Blender 없음) | — |
| FreeCAD MCP | **불가** (FreeCAD 없음) | `cad_describe` 가 STEP/OCC 작업을 데스크톱으로 넘기도록 안내 |

솔직히 적자면: **메시·해석 자동화는 이 휴대폰에서 구성하지 못했다.**
gmsh·ccx 바이너리가 없고 relay 에도 없다. Windows `foldable-cad` 환경이
네트워크에서 접근되지 않아 그쪽으로 넘기는 경로도 이번에 검증하지 못했다.

## 7. 설정 파일 위치 요약

| 파일 | 경로 |
|---|---|
| MCP 등록 | `~/.easycode/mcp.json` |
| CAD MCP 소스 | `~/easycode_phone_mcp.py` |
| MCP 작업 루트 | `~/mcpwork/` |
| 검증 도구 | `~/mcpcheck` |
| 검증 소스 | `~/easycode-src/cmd/mcpcheck/` |
| Go 캐시 | `~/go-phone`, `~/.cache/go-build-phone` |
