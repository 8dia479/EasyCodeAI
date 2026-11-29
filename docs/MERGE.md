# 메인 서버 TUI 병합 기록

## 발견

메인 서버(relay, `u0_a81@125.182.134.165:8022`) `~/EasyCodeAI/` 에 전체 소스가 있었다.
`git log` 5개 커밋, 76개 Go 파일, `internal/tui` 포함.

## 문제

Go 1.23.4 로는 빌드 불가 — `internal/daemon/accounts.go` 가 `crypto/pbkdf2` 를 쓰는데
이 패키지는 Go 1.24 에서 표준 라이브러리에 들어왔다. **Go 1.24.6** 을 설치해 해결.

## 병합 결과

원본을 기준으로 삼고, 내가 만든 샌드박스 계층만 얹었다.

| 원본에 있던 것 | 내가 더한 것 |
|---|---|
| TUI (bubbletea), 에이전트, 세션·대화기록 | `internal/sandbox` 샌드박스 연결·probe·exec |
| 도구 14종 (read/write/shell/cad/scad/fit/ports) | `internal/mcp` MCP 등록 |
| `/serve` (웹앱 서버), `/connect` (모델 확인) | `internal/skill` 스킬 플러그인 |
| daemon, 웹 UI, 계정·인증 | `internal/serve` 샌드박스 리스너·웹 API |
| config, cad, project, workspace | `easycode`·`run_on_sandbox`·`sandboxes` 도구 |

### 이름 충돌 정리

원본의 `/connect` 는 **모델 엔드포인트 확인**, 내 `/connect` 는 **샌드박스 연결**이었다.
하나로 합쳤다: 인자가 없으면 모델 확인, 호스트가 있으면 샌드박스 연결.
`/serve` 도 같다 — `sandbox` 인자가 있으면 리스너, 없으면 웹앱 서버.

## 명령 5개 — TUI 와 CLI 양쪽

| 명령 | TUI | CLI (터미널 없이) |
|---|---|---|
| `/connect <IP> <포트> [사용자]` | ✓ 패널 | ✓ `-n` `-J` 지원 |
| `/connect list` | ✓ | ✓ |
| `/list` | ✓ 표 | ✓ 표 |
| `/serve sandbox [포트]` | ✓ | ✓ |
| `/serve web [포트]` | ✓ | ✓ |
| `/run <명령>` | ✓ | ✓ |

CLI 경로는 main 의 `init()` 에서 TUI 초기화 **전에** 디스패치한다.
Bubble Tea 초기화가 `/dev/tty` 를 열기 때문에 nohup·ssh 환경에서는 먼저 빠져나와야 한다.

## AI 도구

| 도구 | 동작 |
|---|---|
| `run_on_sandbox` | 샌드박스에서 명령 실행, exit code·출력 반환 |
| `sandboxes` | 목록 조회 / 활성 샌드박스 전환 |

## 검증

- `go test ./...` — 13개 패키지 전부 통과 (tui 10.1s 포함)
- TUI `/list` → 3개 샌드박스 표시
- TUI `/run` → 폰에서 `aarch64`, `test` 반환
- 에이전트 실행 → `run_on_sandbox` 를 스스로 호출, 실측값 보고
- 폰 네이티브 빌드 (Go 1.26.4) → 12MB, `-doctor` 정상

## 폰 배포

크로스 빌드는 여전히 불가(PIE TLS 정렬). 폰에서 직접 빌드한다:

```
tar czf ecsrc.tgz cmd internal go.mod go.sum
scp ecsrc.tgz phone:~/
ssh phone 'mkdir ecsrc && cd ecsrc && tar xzf ~/ecsrc.tgz && go build -o ~/easycode ./cmd/easycode'
```

리스너는 `nohup ... & disown` 으로 띄워야 살아남는다 (`setsid` 는 죽는 경우가 있었다).
