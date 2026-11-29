# 9443 화면 기준 재구성

## 무엇이 문제였나

9443(`nvidia-agent.kro.kr:9443`)에서 도는 화면은 **바이너리 안에만** 있었다.
소스(`~/EasyCodeAI/internal/daemon/web/index.html`, 28KB)는 옛 화면이었고,
돌고 있는 화면은 66KB 에 `모델·노력·프로젝트·명령·설정` 이 있었다.

patch 파일에도, git 히스토리에도 그 화면은 없었다.

## 한 일

9443 이 내려주는 HTML 을 그대로 꺼내(`curl`), 그 화면을 소스로 삼았다.
그리고 그 화면이 부르는 API 22개를 서버에 구현했다.

| API | 용도 |
|---|---|
| `/api/settings` GET·POST | 모델·노력 변경 |
| `/api/models` | 모델 목록 |
| `/api/permissions` GET·POST | 권한 토글 |
| `/api/timeouts` GET·POST | 대기 시간 |
| `/api/config` | 경로·모델·키 유무 |
| `/api/ports` | 열린 포트 |
| `/api/undo` GET·POST | 되돌리기·복구 |
| `/api/init` POST | 프로젝트 초기화 |
| `/api/connect` | 연결 확인 |
| `/api/sandboxes` … `/api/sandboxes/run` | **샌드박스 (새로 추가)** |
| `/api/mcp`, `/api/skills` | MCP·스킬 (새로 추가) |

## 구현하며 만난 것

**1. `daemon` 서브커맨드가 TUI 로 빠졌다**
`easycode daemon --addr …` 이 `flag` 에서 "daemon" 을 모르는 인자로 보고 TUI 를 띄우려 했다.
`subcommandRequested()` 에 `os.Args[1] == "daemon"` 을 넣어 해결.

**2. TLS 옵션이 없었다**
9443 은 `--tls --tls-cert --tls-key --tls-port` 를 받는다. 내 소스엔 없었다.
`Server.ListenTLS` 와 `daemon` 서브커맨드의 그 플래그들을 추가했다.
인증서는 이미 있는 `~/shared-tls/` 를 그대로 쓴다.

**3. `escapeHTML` 이 undefined 에서 죽었다**
서버가 안 보내는 필드(도달 불가 샌드박스의 arch 등)를 그대로 넘기면
`undefined.replace` 로 페이지 에러가 났다. `String(s ?? "")` 로 감쌌다.

**4. JSON 인코딩 실패가 조용했다**
`reg.Servers`(메서드)를 값으로 넘겨 200 헤더만 나가고 본문이 비었다.
`reg.Servers()` 로 수정.

## 결과

| 항목 | 상태 |
|---|---|
| 프로젝트 패널 | ✓ |
| 명령 패널 (되돌리기·초기화·연결·포트) | ✓ |
| 설정 패널 (권한·대기시간) | ✓ |
| **샌드박스 패널** | ✓ 목록·연결·탐색·실행·MCP·스킬 |
| 모델·노력 드롭다운 | ✓ |
| HTTPS | ✓ 9446, 인증서는 기존 것 |
| JS 에러 | 0 |

## 지금 떠 있는 것

```
relay: easycode3 daemon --addr 0.0.0.0:9445 --tls --tls-port 9446
       https://nvidia-agent.kro.kr:9446/
```

**9443(기존)은 건드리지 않았다.** 계정도 그대로다. 새 인스턴스는 별도 계정 목록을 쓴다.
