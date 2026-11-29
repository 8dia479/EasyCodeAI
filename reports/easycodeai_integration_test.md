# EasyCodeAI 통합 테스트

실행일 2026-11-29.

---

## 1. 휴대폰 단독

| # | 테스트 | 명령 | 결과 |
|---|---|---|---|
| 1 | Python 실행 | `python3 -c "print(2**10)"` | `1024` |
| 2 | Git 명령 | `git --version` / `mcpcheck phone-cad git_status` | git 동작, 저장소 아닌 경로는 exit 128 정확 보고 |
| 3 | CAD 라이브러리 import | `import numpy, scipy, sympy, trimesh, meshio` | 전부 성공 |
| 4 | CAD 라이브러리 import(불가) | `import cadquery, build123d, OCP, gmsh` | ModuleNotFoundError — **예상된 결과** |
| 5 | 테스트 파일 생성 | `write_file README_MCP.txt` | `Successfully wrote` |
| 6 | 테스트 파일 읽기 | `read_text_file` | `written by easycode mcp` |
| 7 | MCP 서버 실행 | `./mcpcheck` | 도구 25개 발견 |
| 8 | MCP Tool Call 응답 | 8종 호출 | 전부 `CALL OK` |

## 2. 서버 연결

| # | 테스트 | 결과 |
|---|---|---|
| 1 | 휴대폰 연결 상태 | `connected ... arm64 4 cores RAM 4273 MB` |
| 2 | 양방향 파일 전달 | 서버→폰 / 폰→서버 모두 확인 |
| 3 | 원격 작업 실행 | `PHONE-OK / aarch64 / 1024`, exit 0 |
| 4 | 작업 결과 반환 | stdout 회수 확인 |
| 5 | 중단·재연결 | 도달불가→0 cores, 정상→즉시 복구 |

상세: `reports/phone_server_connection.md`

## 3. EasyCodeAI MCP

| # | 테스트 | 결과 |
|---|---|---|
| 1 | 도구 목록 조회 | 25개 (phone-cad 9 + phone-files 16) |
| 2 | 도구 호출 | 8종 전부 성공 |
| 3 | 파일 생성 | PASS |
| 4 | Python 실행 | PASS (`42`) |
| 5 | CAD 작업 요청 | PASS (`scad_build` → 41638 bytes) |
| 6 | 반환 결과 검증 | PASS (JSON 파싱·수치 확인) |

## 4. EasyCodeAI 저장소 변경

| 파일 | 변경 | 목적 |
|---|---|---|
| `cmd/mcpcheck/main.go` | **신규** | EasyCodeAI MCP 클라이언트로 폰에서 직접 도구 호출·검증 |
| `reports/*.md` | 신규 7개 | 이번 작업 보고서 |

`internal/mcp`의 동작 로직은 손대지 않았다. `mcpcheck` 는 기존
`LoadRegistry` / `Tools` / `Call` 을 그대로 부른다.

### `cmd/mcpcheck` 에서 발견한 것

Termux 는 실행 시 **argv 를 재작성**한다:

```
DEBUG argv=["./mcpcheck" "/data/data/com.termux/files/home/mcpcheck"
            "phone-cad" "run_python" "./args1.json"]
```

`os.Args[1]` 이 사용자가 준 첫 인자가 아니라 실행 경로다.
이를 감지해 오프셋을 보정하도록 만들었다 — 데스크톱에서는 발생하지
않으므로 조건을 확인해 적용한다.

## 5. 검증 게이트

| 게이트 | 내용 | 결과 |
|---|---|---|
| 1 | 휴대폰 환경 조사 | 통과 (`phone_environment_inventory.md`) |
| 2 | 휴대폰 도구 설치 | 통과 — node/npm/rust/cargo 설치, 불가 13종 명시 |
| 3 | 서버 연결 | **통과** — 원격 실행·파일 양방향·재연결 |
| 4 | MCP 설치·설정 | **통과** — 2 서버, 도구 25개 |
| 5 | EasyCodeAI 등록 | **통과** — 실제 8종 호출 성공 |
| 6 | 통합 테스트 | 통과 (CAD 9항목 중 4 PASS / 5 환경불가) |
| 7 | 최종 보고서 | 이 문서 포함 7개 |

## 6. 완료 조건 대조

| 조건 | 상태 | 근거 |
|---|---|---|
| 휴대폰에 필요한 개발 도구 설치 | **완료** | node/npm/rust/cargo 신규 |
| 설치한 도구의 실제 실행 확인 | **완료** | 버전 출력 4종 |
| 휴대폰과 메인서버 연결 성공 | **완료** | `/connect` → arm64/4cores |
| 기존 샌드박스로 작업 실행 성공 | **완료** | `/run` exit 0 |
| 휴대폰 측 MCP 설치 및 설정 | **완료** | 2 서버, mcp.json |
| EasyCodeAI에 MCP 등록 | **완료** | `~/.easycode/mcp.json` |
| 실제 MCP Tool Call 성공 | **완료** | 8종 호출 |
| CAD/CAE 테스트 수행 | **부분** | 로컬 CAD PASS, CAE는 환경 불가 |
| 전체 결과 보고서 생성 | **완료** | 7개 파일 |

**부분 완료 항목:** gmsh 메시 생성, CalculiX 해석, STEP 출력, ParaView 확인,
Windows foldable-cad 연동. 전부 "Android/네트워크에 해당 도구가 없다"가
이유이며, 설치했다고 주장하지 않는다.
