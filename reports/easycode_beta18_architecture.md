# EasyCodeAI beta-1.8 — 아키텍처 분석

작성 기준: 커밋 `9386a61` (beta-1.8)
분석 방법: 소스 직접 열람. 측정값과 추정을 구분해 표기한다.

---

## 1. 규모

```
Go 파일      100개
Go 코드      26,035줄
테스트 파일   38개
테스트 함수  260개
```

| 패키지 | 파일 | 줄 | 테스트 파일 | 역할 |
|---|---:|---:|---:|---|
| `internal/agent` | 7 | 1,605 | 5 | 에이전트 루프, 체크포인트, 재개, 압축 |
| `internal/nim` | 6 | 1,581 | 2 | NIM HTTP 클라이언트, 스트리밍, 재시도 |
| `internal/tools` | 12 | 2,658 | 4 | 도구 14종 레지스트리 |
| `internal/mcp` | 1 | 324 | **0** | MCP 서버 프로세스 관리 |
| `internal/serve` | 2 | 733 | **0** | 9999 웹, 샌드박스 리스너 |
| `internal/daemon` | 13 | 2,674 | 3 | 인증·세션·웹 UI 서버 |
| `internal/tui` | 27 | 8,971 | 11 | Bubble Tea 터미널 UI |
| `internal/config` | 7 | 1,806 | 3 | 설정·모델·권한·타임아웃 |
| `internal/sandbox` | 2 | 881 | 1 | 원격 실행(ssh/HTTP) |
| `internal/session` | 3 | 565 | 2 | 대화 세션 저장 |
| `internal/cad` | 5 | 819 | 3 | OpenSCAD/CAD |
| `internal/project` | 2 | 500 | 1 | 프로젝트 검사 |
| `internal/workspace` | 2 | 424 | 1 | 경로 해석·격리 |
| `internal/skill` | 2 | 350 | 1 | 스킬 로딩 |
| `internal/boot` | 1 | 43 | 0 | 기동 |

---

## 2. 에이전트 실행 경로

```
CLI/TUI/데몬
   └─ Agent.Run(ctx, task, out)
        └─ runLoop(ctx, cp, out)
             ├─ client.SetWaits(firstToken, streamIdle, onWait)
             ├─ [Task 예산 있으면 context.WithTimeout]
             ├─ executePendingTools()   ← 이전 실행에서 남은 호출 완료
             └─ for round := 1..maxRound:
                  ├─ saveCheckpoint
                  ├─ compactMessages()          (압축 시 원본 아카이브)
                  ├─ client.Complete(ctx, msgs, specs, onDelta)
                  │     └─ attempt() → readStream() → readWhole()
                  ├─ append(assistant)
                  ├─ len(reply.ToolCalls) > 0 → executePendingTools() → continue
                  ├─ "<easycode-done>" → canComplete 확인 → 종료
                  └─ 아니면 "계속하라" internal 메시지 추가 → 다음 라운드
```

### 도구 실행 (`executePendingTools`)

- 마지막 assistant 메시지의 `ToolCalls`를 **순차** 처리한다.
- 이미 `tool` 메시지가 있는 `ToolCallID`는 건너뛴다(중복 실행 방지).
- 각 호출마다 권한 확인 → 승인 대화 → `tools.Execute(ctx, name, args)` → 체크포인트 저장.
- **동기 실행.** 병렬 경로가 없다.

이 구조 덕분에 재개가 정확하다: 툴 콜 하나가 끝날 때마다 `saveCheckpoint`가
일어나므로 중간에 죽어도 완료된 호출은 다시 실행되지 않는다.
그 대가로 순차 실행이 강제된다.

---

## 3. NIM 클라이언트

```
Complete()
  └─ for attempt in 0..maxEmptyRetries:     ← 빈 응답 재시도
       attempt()
         └─ for retry in 0..maxRequestAttempts:   ← 429/5xx 재시도
              http.Do()
              isRetryableStatus? → retryDelay(Retry-After) → 대기 → 재시도
         └─ Content-Type 이 event-stream? readStream : readWhole
```

| 항목 | 구현 | 비고 |
|---|---|---|
| 스트리밍 | O (`readStream`) | SSE 파싱 |
| 429 재시도 | O | `Retry-After` 준수 |
| 5xx 재시도 | O | `isRetryableStatus` |
| 지수 백오프 | O (구현 있음) | `retryDelay` |
| 최대 재시도 | O | `maxRequestAttempts` |
| 빈 응답 재시도 | O | `maxEmptyRetries` |
| 다중 Tool Call | O | 한 응답에서 여러 개 수용 |
| TTFT 측정 | **부분** | `SetWaits`로 *대기 중* 콜백은 있으나 **기록하지 않음** |
| 요청 통계 | **없음** | 요청 수·429 횟수·지연 누적 없음 |

**핵심 격차:** 첫 토큰 대기와 재시도 대기는 *감지*되지만 *기록*되지 않는다.
사용자는 "1~2분 걸린다"고 느끼지만 어디서 걸렸는지 데이터가 남지 않는다.

---

## 4. MCP

```
Registry.start(name)  → exec.Command(srv.Command) + stdin/stdout 파이프
session.call(id, method, params) → JSON-RPC 한 줄 쓰고 한 줄 읽기
```

| 항목 | 상태 |
|---|---|
| 서버 시작 | O |
| tools/list | O |
| tools/call | O |
| 타임아웃 | **부분** — `Call`에만 120초, `Tools()`/`initialize`엔 없음 |
| 고루틴 정리 | **X** — 타임아웃 시 고루틴이 `ReadBytes`에서 영구 블록 |
| 재연결 | X (프로세스가 죽으면 `r.procs`에 죽은 세션이 남음) |
| 테스트 | **0개** |

---

## 5. 발견한 문제 목록

우선순위는 "사용자가 체감하는 손상" 순.

| # | 위치 | 문제 | 심각도 |
|---|---|---|---|
| B1 | `mcp/registry.go:245` `Tools()` | `initialize`/`tools/list`에 타임아웃 없음. MCP 서버가 응답을 안 하면 에이전트 기동이 영구 블록 | **높음** |
| B2 | `mcp/registry.go:304` `Call()` | 타임아웃 시 고루틴 누수. 세션에 락이 없어 동시 호출 시 응답이 뒤바뀔 수 있음 | **높음** |
| B3 | `nim/client.go` | 요청 계측 없음. TTFT·429·재시도·큐 대기를 사후에 알 수 없음 | **높음**(측정 불가) |
| B4 | `agent/agent.go:552` | 도구 순차 실행. 독립적인 읽기 여러 개도 왕복 1회씩 소모 | 중간 |
| B5 | `mcp/registry.go` | 죽은 서버 세션이 `procs`에 남아 재시작 불가 | 중간 |
| B6 | `nim/client.go` | 모델별 동시 요청 제한 없음. 병렬 도구가 늘면 429 폭주 위험 | 중간(선행 조건) |
| B7 | `agent/agent.go` | `OnTool` 콜백이 순차 실행을 전제. 병렬화 시 상태 갱신 경합 | 낮음(설계) |
| B8 | `mcp/registry.go` | 테스트 0개 | 중간 |

### 확인했으나 문제 아님

- `go vet ./...` — 경고 0
- `go test -race ./...` — 데이터 레이스 0
- MCP `Call`의 120초 상한은 존재한다(B2의 누수는 별개 문제).
- 도구 권한 검사는 `permissionFor` → `permissions.Get` 경로로 일관되게 적용된다.
- 체크포인트·재개·컨텍스트 압축은 이미 구현돼 있고 테스트도 있다. **중복 구현하지 않는다.**

---

## 6. "Open WebUI 호환성"에 대한 사실 확인

지시사항 6번은 기존 "Open WebUI 호환성"을 보존하라고 한다. 코드를 확인한 결과:

- EasyCodeAI는 **NIM의 OpenAI 호환 API를 소비하는 클라이언트**다
  (`/chat/completions`로 요청을 보낸다).
- EasyCodeAI가 **OpenAI/Open WebUI 호환 서버를 제공**하는 코드는 **없다**.
  `internal/serve`의 라우트는 `/api/status`, `/api/sandboxes`, `/api/mcp`,
  `/api/run`, `/api/serve/sandbox` 뿐이다. `/v1/chat/completions` 서버는 없다.

따라서 "Open WebUI 호환성 보존"은 **검증할 대상이 존재하지 않는다.**
이번 작업에서 이 기능을 새로 만들지 않는다(범위 밖). 보고서에는 이 사실을
명시하고, 회귀 테스트 목록에서 "NOT APPLICABLE — 구현 없음"으로 표기한다.

---

## 7. 측정 가능성 판단

지시사항 3번은 "서버 큐 대기 시간을 추측하지 말고 관측 가능한 것만 기록하라"고 한다.

관측 가능:
- 요청 시작 시각 (클라이언트 기준)
- HTTP 응답 헤더 수신 시각 → **요청~헤더 = 대기+TTFT 상한**
- 첫 토큰 시각 → TTFT
- 마지막 토큰 시각 → 생성 시간
- 상태 코드, 429 횟수, 재시도 횟수, Retry-After 값
- 도구 실행 시간

관측 불가:
- NIM 서버 내부 큐 위치, 대기열 길이
- 서버가 토큰을 생성 시작한 정확한 시각 (헤더 수신과 첫 토큰 사이에 포함)

따라서 보고서는 `TTFT = 헤더수신 - 요청시작` + `첫토큰 - 헤더수신`으로
**나눠서** 기록하고, "큐 대기"라는 이름은 쓰지 않는다.
대신 `pre-header`(헤더까지)와 `header-to-first-token`(첫 토큰까지)으로 부른다.
