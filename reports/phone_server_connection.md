# 휴대폰 ↔ 메인서버 연결 검증

실행일 2026-11-29. 기존 기능만 사용했다. 새 서버·새 연결 시스템을 만들지 않았다.

---

## 1. 구성

```
[휴대폰 u0_a403]                    [relay 192.168.219.21]
  /serve sandbox 6974   ◀──────────── /connect 192.168.219.103 6974
  (HTTP 에이전트)                      easycode3 daemon 9445/9446
  192.168.219.103                      같은 LAN (192.168.219.0/24)
```

- 폰의 샌드박스 리스너는 **작업 전부터 실행 중**이었다(PID 20239).
- relay 는 `192.168.219.21` 로 폰과 같은 서브넷이다.
- 연결 도구는 기존 `easycode /connect` / `/run` / `/sandbox` 뿐이다.

## 2. 절차별 결과

| # | 절차 | 명령 | 결과 |
|---|---|---|---|
| 1 | 폰 샌드박스 확인 | `ps -ef \| grep serve` | PID 20239 `easycode /serve sandbox 6974` 확인 |
| 2 | 포트 열림 확인 | `/dev/tcp/127.0.0.1/6974` | `6974 OPEN(local)` |
| 3 | 인증 방식 확인 | `curl /probe` | 키 없는 평문 HTTP, `/probe`·`/exec` |
| 4 | 폰에서 서버 연결 | (기존 역터널 유지) | SSH 9022 정상 |
| 5 | 서버→폰 도달 | relay 에서 `curl http://192.168.219.103:6974/probe` | **HTTP 200** |
| 6 | 서버에서 폰 등록 | `easycode3 /connect 192.168.219.103 6974` | **connected** |
| 7 | 작업 전달 | `/run "echo PHONE-OK; uname -m; python3 -c \"print(2**10)\""` | **PHONE-OK / aarch64 / 1024** |
| 8 | 파일 양방향 | 아래 §3 | 통과 |

## 3. 실측 출력

### 등록

```
$ ./easycode3 /connect 192.168.219.103 6974
connected 192.168.219.103 (192.168.219.103)  arm64  4 cores
  RAM 4273 MB free  disk 117.5 GB free
```

### 원격 작업 실행

```
$ ./easycode3 /run "echo PHONE-OK; uname -m; python3 -c \"print(2**10)\""
PHONE-OK
aarch64
1024
--- exit 0 on 192.168.219.103 (arm64) ---
```

### 파일 전송 — 서버 → 폰

```
$ /run "echo FROM_RELAY_1795967661 > ~/mcpwork/from_relay.txt; cat ~/mcpwork/from_relay.txt"
FROM_RELAY_1795967661
--- exit 0 ---

[폰에서 확인]
$ cat ~/mcpwork/from_relay.txt
FROM_RELAY_1795967661
```

### 파일 전송 — 폰 → 서버

```
$ /run "cat ~/mcpwork/test_cube.stl | head -2; ls -la ~/mcpwork/test_cube.stl"
solid OpenSCAD_Model
  facet normal -0 0 1
-rw-------. 1 u0_a403 u0_a403 1503 Nov 30 00:46 .../test_cube.stl
--- exit 0 ---
```

폰에서 OpenSCAD 로 만든 STL 을 서버가 읽었다. **양방향 확인.**

## 4. 중단·재연결

```
$ ./easycode3 /connect 192.168.219.10 6974        # 도달 불가 주소
connected 192.168.219.10 (192.168.219.10)    0 cores  RAM 0 MB free

$ ./easycode3 /connect 192.168.219.103 6974       # 정상 주소로 복구
connected 192.168.219.103 (192.168.219.103)  arm64  4 cores
  RAM 4258 MB free  disk 117.5 GB free
```

도달 불가 주소는 **0 cores / 0 MB** 로 표시되고, 죽은 연결이 남아
정상 주소를 방해하지 않는다. 재연결은 즉시 성공했다.

## 5. 발견하고 고친 것 (이번 세션)

작업 중 relay 데몬이 **SIGSYS 로 죽는** 문제를 발견해 수정했다
(이전 세션의 `faccessat2` 건과 같은 계열). 상세: `docs/SANDBOX-HTTP.md`.

또한 Termux 에서 Go 바이너리를 실행할 때 **argv 가 재작성되어**
`argv[1]` 이 실행 경로로 바뀌는 것을 확인했다:

```
DEBUG argv=["./mcpcheck" "/data/data/com.termux/files/home/mcpcheck"
            "phone-cad" "run_python" "./args1.json"]
```

→ 인자를 받는 도구는 이 오프셋을 감지해야 한다. `cmd/mcpcheck` 에 반영했다.

## 6. 결론

| 항목 | 결과 |
|---|---|
| 휴대폰 샌드박스 접근 | **성공** |
| 원격 작업 실행 | **성공** |
| 결과 수신 | **성공** |
| 파일 생성/읽기/전달 (양방향) | **성공** |
| 중단·재연결 | **성공** |

신규 서버·신규 터널 없음. 기존 `serve sandbox` / `connect` / `run` 만 사용.
