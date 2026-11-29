# EasyCodeAI beta-1.8 — 변경 내역

기준 `9386a61` → 최종. 커밋 5개, 파일 13개 변경, +2,796 / -32줄.

---

## 커밋

| 커밋 | 내용 |
|---|---|
| `6b3398f` | 감사 문서 + 기준선 기록 |
| `e3240d8` | MCP 타임아웃·세션 복구, NIM 계측 |
| `6d4ec20` | 독립 읽기 병렬 실행 |
| `1df4971` | 모델별 동시 요청 상한 |
| (최종) | 보안 테스트, `--stats`, 보고서 |

---

## 신규 파일

| 파일 | 줄 | 역할 |
|---|---:|---|
| `internal/nim/telemetry.go` | 251 | 요청 3구간 계측, 통계 집계 |
| `internal/nim/scheduler.go` | 249 | 모델별 동시 요청 상한 + FIFO 큐 |
| `internal/agent/parallel.go` | 244 | 병렬 실행 대상 판정 + 실행기 |
| `internal/mcp/registry_test.go` | 434 | MCP 회귀 테스트 11개 |
| `internal/nim/telemetry_test.go` | 285 | 계측 테스트 9개 |
| `internal/nim/scheduler_test.go` | 219 | 스케줄러 테스트 7개 |
| `internal/nim/security_test.go` | 148 | 자격증명 노출 테스트 5개 |
| `internal/nim/leak_test.go` | 74 | 고루틴 누수 테스트 |
| `internal/agent/parallel_test.go` | 452 | 병렬 실행 테스트 15개 |
| `internal/agent/bench_par_test.go` | 44 | 순차/병렬 벤치마크 |
| `reports/*.md` | 5개 | 감사·테스트·성능·아키텍처·변경 |

---

## 수정한 파일

### `internal/mcp/registry.go`

| 변경 | 이유 |
|---|---|
| `Registry.callTimeout`, `toolTimeout` 추가 | 핸드셰이크와 도구 호출은 다른 예산이 필요하다 |
| `SetCallTimeout`, `SetToolTimeout` 추가 | 테스트·느린 서버 대응 |
| `session.mu` 추가 | 요청/응답이 파이프에서 위치로 짝지어지므로 동시 쓰기는 응답을 뒤바꾼다 |
| `session.call` 에 데드라인 | `ReadBytes` 는 자체 타임아웃이 없다 |
| 타임아웃 시 자식 프로세스 kill | 파이프가 닫혀야 park 된 리더가 풀린다 = 고루틴 회수 |
| `session.dead`, `isDead`, `close` | 죽은 세션을 map 에 남기면 이후 모든 호출이 실패한다 |
| `start()` 에서 죽은 세션 교체 | 위와 같은 이유 |
| `Call()` 의 고루틴 경합 제거 | 기존 구현은 타이머가 이기면 고루틴이 영구히 남았다 |

**동작 변화:** 없음(성공 경로). 무응답 서버에서만 블록 대신 실패한다.

### `internal/nim/client.go`

| 변경 | 이유 |
|---|---|
| `recorder`, `stats`, `sched` 필드 | 계측·스케줄러 연결점 |
| `Complete` 에 타이머·슬롯 | 요청 시작 시점과 동시성 제어 |
| `attempt` 에 `*timer` 전달 | 재시도·429·헤더 시각 기록 |
| `readStream`/`readWhole` 에 `*timer` | 첫 토큰 시각 기록 |
| 실패 경로마다 `report` | 실패한 요청도 지표에 남아야 한다 |

**동작 변화 없음:** 반환값·에러 타입·재시도 정책 불변.
기존 테스트 44개가 그대로 통과한다.

### `internal/agent/agent.go`

| 변경 | 이유 |
|---|---|
| `executePendingTools` 에 배치 계획 수립 | 병렬 대상/직렬 대상 분리 |
| 병렬 배치 후 `completed` 재계산 | 병렬로 끝난 호출을 순차 루프가 재실행하는 것을 막는다 |

직렬 경로는 **한 줄도 바뀌지 않았다.** 병렬 대상이 2개 미만이면
기존 코드가 그대로 돈다.

### `cmd/easycode/main.go`

| 변경 | 이유 |
|---|---|
| `--stats` 플래그 | 계측값을 사용자가 볼 수 있어야 의미가 있다 |
| `printStats` | 구간별 중앙값·평균 출력 |

---

## 신규 기능

1. **요청 계측** — `wait`/`ttft`/`generate` 3구간, 429·재시도 횟수,
   Retry-After 대기 합계, Tool Call 개수, 상태 코드. `--stats` 로 출력.
2. **병렬 도구 실행** — 읽기 전용·경로 비충돌 호출을 최대 4개 동시 실행.
3. **모델별 동시 요청 상한** — 기본 2, FIFO 큐, 취소 안전.
4. **MCP 세션 복구** — 죽은 서버 재기동, 타임아웃 시 프로세스 회수.

---

## 건드리지 않은 것 (지시사항 7)

체크포인트, 재개, 권한 검사, 컨텍스트 압축, 기존 재시도 정책,
기존 Open WebUI 소비 경로 — **중복 구현하지 않았다.**
이들은 이미 있었고 테스트도 있었으므로 그대로 뒀다.

---

## 제거한 것

없다. 테스트를 삭제하거나 비활성화한 적이 없다.
환경 기인 실패 테스트도 없었다(기존 260개 전부 통과).
