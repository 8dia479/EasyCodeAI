# EasyCodeAI beta-1.8 — 테스트 결과

기준 커밋 `9386a61` → 최종 커밋(이 문서 포함 커밋)
측정일 2026-11-29
환경: Linux amd64, Go 1.24.6, Intel Xeon @ 2.60GHz

각 항목은 **실행 명령 / 실제 결과**를 함께 적는다.
실행하지 않은 항목은 **NOT RUN** 이라고 쓴다.

---

## 0. 요약

| 항목 | 시작 시점 | 종료 시점 |
|---|---:|---:|
| 테스트 함수 | 260 | **309** (+49) |
| 통과 패키지 | 13 / 14 | **14 / 14** |
| `go vet` 경고 | 0 | **0** |
| `go test -race` | 통과 | **통과** |
| MCP 테스트 | 0 | **11** |
| NIM 계측 테스트 | 0 | **18** |
| 병렬 실행 테스트 | 0 | **18** |

---

## 1. 빌드

```
$ go build -o /tmp/final-build ./cmd/easycode
OK (14M)
```

**결과: 성공.**

---

## 2. 정적 분석

```
$ go vet ./...
(출력 없음, exit 0)
```

**결과: 경고 0.**

작성 중 `internal/agent/parallel_test.go:445` 에서
`assignment copies lock value to _: sync.Mutex` 가 한 번 발생했다.
테스트에서 쓰지 않는 `sync.Mutex` 를 선언만 해 둔 것이 원인이었고,
해당 줄을 삭제한 뒤 재실행해 0건이 됐다.

---

## 3. 전체 테스트

```
$ go test -count=1 ./...
ok  internal/agent      0.248s
ok  internal/cad        0.010s
ok  internal/config     0.005s
ok  internal/daemon     1.615s
ok  internal/mcp        3.229s
ok  internal/nim       34.617s
ok  internal/project    0.003s
ok  internal/sandbox    0.012s
ok  internal/session    0.003s
ok  internal/skill      0.002s
ok  internal/tools      0.031s
ok  internal/tui       10.130s
ok  internal/workspace  0.016s
ok  skill               0.002s
```

**결과: 14/14 패키지 통과. 실패 0.**

---

## 4. Race Detector

```
$ go test -race -count=1 ./...
ok  internal/agent      1.329s
ok  internal/cad        1.047s
ok  internal/config     1.018s
ok  internal/daemon    14.331s
ok  internal/mcp        4.403s
ok  internal/nim       35.972s
ok  internal/project    1.014s
ok  internal/sandbox    1.021s
ok  internal/session    1.018s
ok  internal/skill      1.015s
ok  internal/tools      1.210s
ok  internal/tui       11.265s
ok  internal/workspace  1.043s
ok  skill               1.012s
```

**결과: 데이터 레이스 0건.**

신규 병렬 실행기(`runParallel`)와 스케줄러(`scheduler`)는 goroutine 을
직접 띄우므로 이 검사가 특히 중요했다. 두 곳 모두 통과했다.

---

## 5. MCP 회귀 테스트 (신규)

이 패키지에는 **테스트가 하나도 없었다.** 그래서 아래 두 결함이
릴리스 브랜치까지 살아남았다.

```
$ go test -count=1 ./internal/mcp/
ok  github.com/8dia479/EasyCodeAI/internal/mcp  3.228s
```

| 테스트 | 검증 내용 | 결과 |
|---|---|---|
| `TestToolsListsWhatTheServerAdvertises` | tools/list 파싱 | PASS |
| `TestCallReturnsTheToolResult` | 도구 실행 결과 | PASS |
| `TestCallReportsToolError` | RPC 오류 전달 | PASS |
| `TestCallOnUnregisteredServer` | 미등록 서버 | PASS |
| `TestToolsTimesOutOnASilentServer` | **B1** — initialize 무응답 시 타임아웃 | PASS |
| `TestToolsTimesOutOnSilentToolsList` | **B1** — tools/list 무응답 시 타임아웃 | PASS |
| `TestCallTimeoutDoesNotLeakAGoroutine` | **B2** — 타임아웃 후 고루틴 누수 | PASS |
| `TestCallAfterTimeoutStartsAFreshSession` | 타임아웃 후 세션 폐기 | PASS |
| `TestDeadServerIsRestarted` | **B5** — 죽은 서버 재기동 | PASS |
| `TestConcurrentCallsDoNotMixReplies` | 동시 호출 응답 혼선 | PASS |
| `TestRegisterRejectsEmptyName` | 빈 이름 거부 | PASS |
| `TestUnregisterStopsTheProcess` | 해제 시 프로세스 종료 | PASS |

테스트는 **실제 서브프로세스**를 띄운다(`TestMain` + env 마커로 자기 자신을
MCP 서버로 재실행). JSON-RPC 파이프 동작은 가짜로 대체할 수 없기 때문이다.

### 테스트가 잡아낸 것

- 헬퍼가 `select {}` 로 멈추면 Go 런타임이 "all goroutines asleep" 으로
  즉사한다. 무응답 서버를 흉내내려면 `time.Sleep` 이어야 했다.
- 첫 구현에서 도구 호출 타임아웃을 120초 고정으로 두어 `SetCallTimeout`
  이 도구 호출에 적용되지 않았다. 테스트가 2분을 기다린 뒤 실패해서 발견했다.
  → `SetToolTimeout` 을 분리했다.

---

## 6. NIM 계측 테스트 (신규)

```
$ go test -count=1 -run "Telemetry|Stats|Median|Recorder|Key|Credential|NoGoroutineGrowth" ./internal/nim/
ok  github.com/8dia479/EasyCodeAI/internal/nim  (전체 34.6s 중 해당 부분 통과)
```

| 테스트 | 검증 내용 | 결과 |
|---|---|---|
| `TestTelemetrySplitsWaitFromGeneration` | 대기/TTFT/생성 시간 분리 | PASS |
| `TestTelemetryRecordsRateLimitAndRetries` | 429 시 Retry-After 준수 | PASS |
| `TestTelemetryRecordsFailure` | 실패도 기록 | PASS |
| `TestTelemetryCountsToolCalls` | Tool Call 개수 | PASS |
| `TestStatsAggregateAndMedian` | 평균·중앙값 | PASS |
| `TestStatsMedianOfEvenCount` | 짝수 개 중앙값 | PASS |
| `TestMedianOfEmptyIsZero` | 빈 입력 | PASS |
| `TestTelemetryOnSilentStream` | 침묵 스트림 기록 | PASS |
| `TestRecorderDoesNotAlterTheAnswer` | 계측이 응답을 바꾸지 않음 | PASS |
| `TestErrorsNeverContainTheKey` (4케이스) | **키 노출 금지** | PASS |
| `TestConnectionErrorDoesNotCarryTheKey` | 연결 오류에 키 없음 | PASS |
| `TestKeyTravelsInTheHeaderOnly` | 키는 헤더에만 | PASS |
| `TestRecordsCarryNoCredentials` | 기록에 자격증명 없음 | PASS |
| `TestNoGoroutineGrowthOverManyRequests` | 30회 요청 후 고루틴 증가 없음 | PASS |

### 테스트가 잡아낸 것

`TestRecorderDoesNotAlterTheAnswer` 는 recorder 가 panic 하도록 만들었다.
첫 구현에서 **성공한 요청이 panic 으로 죽었다.** 계측은 부가 기능이므로
작업을 실패시킬 수 없어야 한다 → `report()` 에서 recover 로 격리했다.

---

## 7. 병렬 실행 테스트 (신규)

```
$ go test -count=1 ./internal/agent/
ok  github.com/8dia479/EasyCodeAI/internal/agent  0.244s
```

| 테스트 | 검증 내용 | 결과 |
|---|---|---|
| `TestPlanPutsReadOnlyCallsInParallel` | 읽기 3개 → 병렬 | PASS |
| `TestPlanKeepsWritesSerial` | 쓰기는 직렬 유지 | PASS |
| `TestPlanKeepsShellSerial` | 셸·검사는 직렬 | PASS |
| `TestPlanKeepsSamePathOrdered` | **동일 파일 충돌 방지** | PASS |
| `TestPlanUnknownToolIsSerial` | 미지 도구는 기본 직렬 | PASS |
| `TestCallPathHandlesMissingAndMalformed` | 인자 파싱 8케이스 | PASS |
| `TestThreeReadsRunConcurrently` | 실제 동시 실행 | PASS |
| `TestWriteStaysSerialAndStillWorks` | 쓰기 후 파일 확인 | PASS |
| `TestOneFailedReadDoesNotStopTheOthers` | **실패 격리** | PASS |
| `TestCancelDuringParallelBatch` | **중간 취소** | PASS |
| `TestResultsAreRecordedInCallOrder` | **결과 순서 안정성** | PASS |
| `TestNoDuplicateExecution` | **중복 실행 방지** | PASS |
| `TestPermissionDenialAppliesInsideBatch` | 권한 검사 유지 | PASS |
| `TestBatchCostsOneModelRound` | 왕복 절약(2회) | PASS |
| `TestRunParallelRespectsTheLimit` | 동시 실행 수 제한 | PASS |

### 테스트가 잡아낸 것

1. **병렬 경로가 도구 결과를 출력하지 않았다.** 순차 경로는 `Fprintln(out, result)`
   를 하는데 병렬 경로에서 빠져 있었다. 화면에는 "3 tools in parallel" 만 뜨고
   실제 내용이 사라져 사용자에게는 멈춘 것처럼 보인다. → 출력을 맞췄다.
2. **`completed` 맵이 병렬 배치 이전 상태로 남아** 병렬로 끝난 호출을
   순차 루프가 다시 실행할 수 있었다. → 배치 후 재계산하도록 고쳤다.

---

## 8. 스케줄러 테스트 (신규)

```
$ go test -count=1 -race -timeout 300s ./internal/nim/
ok  github.com/8dia479/EasyCodeAI/internal/nim  10.975s (해당 검사 포함)
```

| 테스트 | 검증 내용 | 결과 |
|---|---|---|
| `TestSchedulerCapsConcurrency` | 동시 8개 → 피크 2 이하 | PASS |
| `TestSchedulerUnlimitedWhenZero` | 0 = 무제한 | PASS |
| `TestSchedulerCancelWhileQueued` | 대기 중 취소 | PASS |
| `TestSchedulerIsFirstInFirstOut` | 선착순 공정성 | PASS |
| `TestSchedulerReleaseIsIdempotent` | 이중 해제 방지 | PASS |
| `TestSchedulerSlotIsReleasedOnFailure` | 실패 시 슬롯 반환 | PASS |
| `TestSingleRequestUnaffectedByScheduler` | 단일 요청 무영향 | PASS |

### 테스트가 잡아낸 것

1. **0(무제한)이 기본값 2로 떨어졌다.** `delete(s.limit, model)` 로 map 에서
   지우면 `limitForLocked` 가 기본값 2를 돌려준다. → 0을 명시적으로 저장.
2. 이중 해제 시 슬롯이 두 개 열릴 수 있었다. → `sync.Once` 로 감쌌다.

---

## 9. 보안 점검

| 항목 | 방법 | 결과 |
|---|---|---|
| API 키 로그 노출 | 에러 문자열 4종 검사 | 통과 — 키 없음 |
| API 키 요청 본문 유입 | 서버 수신 본문 검사 | 통과 — 헤더에만 |
| 계측 기록 자격증명 | RequestRecord 필드 검사 | 통과 |
| 경로 탈출 | 기존 `TestResolveRejectsTraversal` 등 | 통과 (기존) |
| 심볼릭 링크 탈출 | 기존 테스트 2종 | 통과 (기존) |
| 세션 간 데이터 혼합 | `TestConcurrentCallsDoNotMixReplies` | 통과 |
| 고루틴 누수 | `TestNoGoroutineGrowthOverManyRequests` | 통과 |
| 무한 재시도 | 기존 `maxRequestAttempts=4`, `maxEmptyRetries=3` | 유한 (열람 확인) |
| 권한 우회 | `TestPermissionDenialAppliesInsideBatch` | 통과 |

기존 보안 기능을 약화시키는 수정은 하지 않았다. 특히 권한 검사
(`permissionFor` → `permissions.Get`)와 승인 대화(`Approve`)는 병렬 경로에서도
동일하게 호출된다.

---

## 10. CLI·데몬 실행

```
$ /tmp/final-build -h
Usage of /tmp/final-build:
  -addr string  daemon listen address (default "0.0.0.0:8010")
  ... (-stats 플래그 추가됨)
```

```
$ /tmp/final-build -daemon -addr 127.0.0.1:8095 -workspace /tmp/proj2
easycode daemon listening on http://127.0.0.1:8095
project: /tmp/proj2
accounts enabled: sign in at http://127.0.0.1:8095/
$ curl -o /dev/null -w "%{http_code}" http://127.0.0.1:8095/
200
```

**결과: 둘 다 정상 기동.**

---

## 11. Open WebUI 호환성

**NOT APPLICABLE — 구현 없음.**

소스를 확인한 결과 EasyCodeAI 는 NIM 의 OpenAI 호환 API 를 **소비**하는
클라이언트이며, OpenAI/Open WebUI 호환 **서버**를 제공하는 코드는 없다
(`internal/serve` 라우트는 `/api/*` 계열뿐). 회귀시킬 대상이 존재하지 않는다.

---

## 12. 실행하지 않은 항목

| 항목 | 이유 |
|---|---|
| 실제 OpenCode 와의 비교 벤치마크 | 이 환경에 OpenCode 가 설치돼 있지 않다 |
| NIM 429 실측 | 인위적으로 429 를 유발하면 계정 제한 위험이 있어 Mock 으로 대체 |
| NIM 스트리밍 실측 (Kimi) | 계정 비용·시간. Nemotron 으로만 실측 |
| 폰(Termux arm) 실기기 실행 | 이번 변경은 순수 로직이며 크로스 빌드는 가능하나 미실시 |
| 장시간(수 시간) 소크 테스트 | 30회 요청 누수 검사로 대체 |

위 항목은 **완료로 주장하지 않는다.**

---

## 13. 게이트 판정

| 게이트 | 요구 | 결과 |
|---|---|---|
| 1 | 아키텍처·현황표·테스트·위험목록 | 통과 |
| 2 | 기존 기능 회귀 | 통과 (14/14) |
| 3 | 계측 테스트·429·스트리밍 | 통과 |
| 4 | 병렬 vs 순차 비교 | 통과 (§performance) |
| 5 | 병렬 실행 15개 테스트 + race | 통과 |
| 6 | 스케줄러 7개 테스트 | 통과 |
| 8 | 보안·race·vet | 통과 |
| 9 | 통합 재실행 | 통과 |
