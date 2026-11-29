# EasyCodeAI beta-1.8 — 전체 감사

기준 커밋 `9386a61`. 분석일 2026-11-29.

## 검증 게이트 1 — 통과

| 요구 | 산출물 |
|---|---|
| 아키텍처 문서 | `reports/easycode_beta18_architecture.md` |
| 기능별 구현 현황표 | 이 문서 §2 |
| 주요 실행 경로 분석 | 아키텍처 문서 §2~4 |
| 기존 테스트 전체 실행 | 이 문서 §3 |
| 버그·위험 목록 | 이 문서 §4 |

---

## 1. 저장소 상태

```
브랜치  beta-1.8 (origin/beta-1.8 추적)
작업트리 변경 0건
최근 커밋 9386a61 Document the sandbox HTTP connection fix
Go       go1.24.6 linux/amd64
```

기존 변경 사항 보존: 작업 시작 시점에 변경 0건이었고, 이번 작업은
전부 새 커밋으로 쌓는다. 기존 커밋을 재작성하지 않는다.

---

## 2. 기능별 구현 현황

범례: O 완전 / △ 부분 / X 없음 / N/A 해당 없음

| 영역 | 기능 | 구현 | 테스트 | 비고 |
|---|---|---|---|---|
| 에이전트 | 에이전트 루프 | O | O | `runLoop` |
| | 단일/복수 Tool Call | O | O | 순차 실행 |
| | 연속 Tool Call (라운드 반복) | O | O | |
| | 체크포인트 | O | O | `checkpoint.go` |
| | 재개 | O | O | `executePendingTools`가 미완료 호출 마무리 |
| | 컨텍스트 압축 | O | O | 원본 아카이브 |
| | 권한 검사 | O | O | `permissionFor` |
| | 승인 대화 | O | O | `AskApproval` |
| | 도구 병렬 실행 | **X** | X | 이번 작업 대상 |
| NIM | 스트리밍 | O | O | SSE |
| | 429/Retry-After | O | O | |
| | 지수 백오프 | O | O | `retryDelay` |
| | 빈 응답 재시도 | O | O | |
| | **계측(telemetry)** | **X** | X | 이번 작업 대상 |
| | 모델별 동시 제한 | **X** | X | 이번 작업 대상 |
| MCP | 서버 시작 | O | **X** | |
| | tools/list | O | X | **타임아웃 없음 (B1)** |
| | tools/call | O | X | 120s 상한, 고루틴 누수 (B2) |
| | 재연결 | **X** | X | |
| 서버 | 데몬(9443 UI) | O | O | 22 라우트 |
| | 9999 웹 | O | **X** | |
| | 샌드박스 리스너 | O | O | HTTP/exec |
| | Open WebUI 호환 | **N/A** | N/A | **구현 없음** (§5) |
| CLI | 서브커맨드 | O | O | |
| 설정 | 모델·노력·권한·타임아웃 | O | O | |

---

## 3. 기존 테스트 실행 결과 (실측)

명령: `go test -count=1 ./...`

```
ok  internal/agent       0.008s
ok  internal/cad         0.013s
ok  internal/config      0.005s
ok  internal/daemon      1.712s
ok  internal/nim         5.438s
ok  internal/project     0.003s
ok  internal/sandbox     0.012s
ok  internal/session     0.002s
ok  internal/skill       0.002s
ok  internal/tools       0.037s
ok  internal/tui        10.116s
ok  internal/workspace   0.013s
ok  skill               0.002s
```

13개 패키지 전부 ok. 테스트 함수 260개.

명령: `go vet ./...` → 경고 0 (exit 0)

명령: `go test -race -count=1 ./...` → 13개 패키지 ok, 데이터 레이스 0

```
ok  internal/agent       1.026s
ok  internal/cad         1.035s
ok  internal/config      1.019s
ok  internal/daemon     14.566s
ok  internal/nim         6.834s
ok  internal/project     1.028s
ok  internal/sandbox     1.041s
ok  internal/session     1.013s
ok  internal/skill       1.014s
ok  internal/tools       1.181s
ok  internal/tui        11.301s
ok  internal/workspace   1.068s
ok  skill                1.013s
```

**미실행:** 실제 NIM API 호출 테스트(키 소모·비용). Mock/가짜 서버로만 검증한다.

---

## 4. 발견한 버그 및 위험

| # | 위치 | 문제 | 심각도 | 조치 |
|---|---|---|---|---|
| B1 | `mcp/registry.go` `Tools()` | `initialize`·`tools/list`에 타임아웃 없음 → MCP 서버가 멈추면 에이전트 기동 영구 블록 | 높음 | **수정** |
| B2 | `mcp/registry.go` `Call()` | 타임아웃 시 고루틴 누수. 세션 락 없음 → 동시 호출 응답 혼선 | 높음 | **수정** |
| B3 | `nim/client.go` | 계측 없음. TTFT·429·재시도 기록 불가 | 높음 | **수정** |
| B4 | `agent/agent.go` | 도구 순차 실행 → 독립 읽기도 왕복 1회씩 | 중간 | **수정(병렬)** |
| B5 | `mcp/registry.go` | 죽은 세션이 `procs`에 남아 재시작 불가 | 중간 | **수정** |
| B6 | `nim/client.go` | 모델별 동시 요청 제한 없음 | 중간 | **수정** |
| B7 | `agent/agent.go` | `OnTool` 콜백이 순차 전제 | 낮음 | 병렬화 시 보완 |
| B8 | `internal/mcp` | 테스트 0개 | 중간 | **테스트 추가** |

환경 기인 실패 테스트: **없음.** 기존 260개는 이 환경에서 전부 통과한다.

---

## 5. Open WebUI 호환성 — 사실 확인

코드에 OpenAI/Open WebUI **서버** 호환이 없다. EasyCodeAI는 NIM의
OpenAI 호환 API를 **소비**하는 클라이언트이고, `internal/serve`의 라우트는
`/api/*` 계열뿐이다. `/v1/chat/completions` 서버는 존재하지 않는다.

→ 회귀 테스트 목록에서 **N/A (구현 없음)** 으로 표기한다.
이번 범위에서 새로 만들지 않는다. 지시사항 6번의 "보존"은 해당 없음.

---

## 6. 이번 작업 범위 결정

지시사항 7번(중복 구현 금지)에 따라 다음은 **손대지 않는다**:
체크포인트, 재개, 권한 검사, 컨텍스트 압축, 기존 재시도 정책.

새로 만드는 것:
1. NIM 계측(telemetry) — B3
2. 도구 병렬 실행기 — B4 (읽기 전용만)
3. 모델별 동시 요청 제한 — B6
4. MCP 타임아웃·재시작·테스트 — B1·B2·B5·B8

---

## 6.5 최종 결과 (작업 완료 후 추가)

| # | 문제 | 상태 | 근거 |
|---|---|---|---|
| B1 | MCP `Tools()` 타임아웃 없음 | **수정** | `TestToolsTimesOutOnASilentServer` |
| B2 | MCP `Call()` 고루틴 누수·동시성 | **수정** | `TestCallTimeoutDoesNotLeakAGoroutine`, `TestConcurrentCallsDoNotMixReplies` |
| B3 | NIM 계측 없음 | **구현** | `--stats`, 18 테스트 |
| B4 | 도구 순차 실행 | **병렬화** | 4.0x, 15 테스트 |
| B5 | 죽은 MCP 세션 재사용 불가 | **수정** | `TestDeadServerIsRestarted` |
| B6 | 모델별 동시 제한 없음 | **구현** | 7 테스트 |
| B7 | `OnTool` 순차 전제 | **유지(문제 없음)** | 병렬에서도 호출 순서대로 발화 |
| B8 | MCP 테스트 0개 | **11개 추가** | — |

추가로 작업 중 발견해 고친 것:

| # | 문제 | 발견 경로 |
|---|---|---|
| B9 | 병렬 경로가 도구 결과를 화면에 출력하지 않음 | `TestResultsAreRecordedInCallOrder` |
| B10 | 병렬 배치 후 `completed` 미갱신 → 재실행 위험 | 코드 검토 |
| B11 | 계측 콜백 panic 이 성공한 요청을 죽임 | `TestRecorderDoesNotAlterTheAnswer` |
| B12 | 스케줄러 `0`(무제한)이 기본값 2로 동작 | `TestSchedulerUnlimitedWhenZero` |
| B13 | 도구 호출 타임아웃이 120s 고정이라 설정 무시 | `TestCallAfterTimeoutStartsAFreshSession` |

## 7. 게이트 1 판정

- 아키텍처 문서 작성: 완료
- 구현 현황표: 완료
- 실행 경로 분석: 완료
- 기존 테스트 전체 실행: 완료 (13/13 ok, 260 테스트)
- 버그·위험 목록: 8건 등록

**통과.** 2단계(회귀 테스트)로 진행한다.
