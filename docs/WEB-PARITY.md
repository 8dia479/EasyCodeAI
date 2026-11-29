# 웹 ↔ TUI 기능 대응

두 개의 웹이 있다. 사용자가 보는 것은 **데몬 웹**(8010)이었다.

| 웹 | 주소 | 성격 |
|---|---|---|
| 데몬 웹 | `-daemon -addr :8010` | 계정·대화·프로젝트. 폰에서 HTTPS 로 붙는 쪽 |
| serve 웹 | `/serve web 9999` | 샌드박스 계기판 |

데몬 웹에는 샌드박스가 **아예 없었다**. serve 웹에만 있었다. 이제 양쪽 다 있다.

## 데몬 웹에 추가한 것

| 기능 | TUI | 데몬 웹 | API |
|---|---|---|---|
| 샌드박스 목록 | `/list` | ✓ 목록 | `GET /api/sandboxes` |
| 연결 | `/connect IP 포트` | ✓ 주소·포트·사용자 입력 | `POST /api/sandboxes/connect` |
| 선택 | `/sandbox use` | ✓ 행 클릭 | `POST /api/sandboxes/active` |
| 탐색 | `/connect list` | ✓ 내 네트워크에서 찾기 | `GET /api/sandboxes/discover` |
| 실행 | `/run`, `/sandbox <명령>` | ✓ 명령 입력 | `POST /api/sandboxes/run` |
| MCP 목록·등록 | `mcp list` | ✓ | `GET/POST /api/mcp` |
| 스킬 목록 | 스킬 표시 | ✓ | `GET /api/skills` |
| 모델 선택 | `/model` | ✓ 헤더 드롭다운 | `/api/state` |
| 프로젝트 선택 | `/project` | ✓ 헤더 드롭다운 | `/api/projects` |
| 대화 | TUI | ✓ | `/api/jobs` |
| 계정 | — | ✓ | `/api/users` |

`/serve` 는 **웹에 넣지 않았다** — 요청대로 뺐다.

## 고친 버그

`GET /api/mcp` 가 **200 인데 본문이 비어** 있었다.

```go
writeJSON(w, map[string]any{"servers": reg.Servers, ...})   // 괄호 없음
```

`Servers` 는 메서드다. 함수값을 JSON 으로 인코딩하려다 실패했는데,
이미 200 헤더가 나간 뒤라 클라이언트는 빈 응답을 받았다. `reg.Servers()` 로 고쳤다.

같은 이유로 `esc()` 가 없어 목록이 렌더되지 않던 것도 고쳤다(데몬 웹은 `escapeHTML` 을 쓴다).

## 확인

브라우저(Playwright, 헤드리스 크롬)로 실제 렌더:

```
sandboxes: 2
mcp: demo python3 · 도구: echo
skills: cad-verify, circuit-design, easycode
run: [phone exit 0] aarch64
JS errors: none
```
