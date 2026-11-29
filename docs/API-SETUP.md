# API 키 — 왜 missing 이 떴나

## 키는 지워지지 않았다

서버의 키는 그대로 있었다. `~/easycode-env.sh` 가 다음 파일들에서 읽도록 되어 있다:

```
~/ai-study-notes/API.env
~/agent-site/backend/.env
~/ai-study-notes/.env
```

세 파일 모두 존재하고 읽기 가능했다.

## 실제 원인 세 가지

### 1. 래퍼가 옛 바이너리를 실행했다

`easycode-env.sh` 의 마지막 줄:

```
exec "$PREFIX/bin/easycode-bin" "$@"
```

`easycode-bin` 은 11/26 빌드였다. 새 바이너리(`~/easycode`)와 무관하게
키를 실은 뒤 **옛 프로그램**을 띄우고 있었다.

### 2. 프로필이 키를 안 실어줬다

새로 심은 `$PREFIX/bin/easycode` 는 래퍼를 거치지 않으므로, `~/.bashrc` 가
아무것도 export 하지 않으면 `NIM API key: missing` 이다.
→ `~/easycode-envload.sh` 를 만들어 `.bashrc`/`.profile` 에서 source 한다.

### 3. DNS 와 TLS — Android 의 구조적 문제

키를 실은 뒤에도 두 번 더 막혔다.

| 증상 | 원인 | 해결 |
|---|---|---|
| `read udp [::1]:53: connection refused` | `/etc` → `/system/etc` 심볼릭 링크라 `resolv.conf` 없음 → Go 가 `::1` 조회 | `internal/nim/resolver.go` — `$PREFIX/etc/resolv.conf` 를 읽어 직접 DNS 질의, IPv4 우선 |
| `x509: certificate signed by unknown authority` | Go 가 보는 CA 경로에 Termux 번들이 없음 | `SSL_CERT_FILE=$PREFIX/etc/tls/cert.pem` |

curl 은 둘 다 정상이었다(Bionic 이 시스템에 직접 묻기 때문). Go 만 실패했다.

## 적용한 것

| 위치 | 내용 |
|---|---|
| `~/easycode-envload.sh` (양쪽) | 키·URL·모델 로드 + `SSL_CERT_FILE` |
| `~/.bashrc`, `~/.profile` | 위 파일 source |
| `internal/nim/resolver.go` | 자체 DNS 해석 (IPv4 우선) |
| 폰 `~/.nim.env` | 키 3줄 (0600) — 폰엔 원래 없었다 |

## 확인

```
relay  easycode -doctor  → NIM API key: present
폰     easycode -doctor  → NIM API key: present
model                   → nvidia/nemotron-3-ultra-550b-a55b
effort                  → minimal
```

실제 호출:

```
relay  → "안녕하세요! 무엇을 도와드릴까요?"
폰     → "안녕하세요! 무엇을 도와드릴까요?"
```

## 모델도 바꿨다

`moonshotai/kimi-k3.1-pro` 는 90초 안에 응답이 오지 않았다.
`nvidia/nemotron-3-ultra-550b-a55b` 로 바꾸니 즉시 응답했다.
`~/.easycode/config.json` 에 저장했으므로 매번 지정할 필요 없다.
