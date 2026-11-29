# 배포 기록 — 2026-11-29

## 배포한 곳

| 기기 | 아키텍쳐 | 바이너리 | 상태 |
|---|---|---|---|
| 메인서버(relay) | armv8l (32비트) | `~/easycode` 12MB | TUI·`/list`·`/run` 확인 |
| 휴대폰 | aarch64 | `~/easycode` 12MB | TUI·리스너 확인 |

`easycode` 명령이 **PATH에 없어서** 안 되는 것처럼 보였다. `$PREFIX/bin/easycode` 로
심볼릭 링크를 걸어 비대화형 SSH 에서도 잡히게 했다.

```
ln -s "$HOME/easycode" "$PREFIX/bin/easycode"
```

## 왜 이전 배포가 안 됐나

1. **relay 에 Go 가 없다** — 소스를 보내 빌드하는 방식이 불가능했다.
   대신 32비트 ARM(`GOARCH=arm GOARM=7`) 크로스 빌드가 **실행되는 것**을 확인하고 그대로 올렸다.
2. **`~/easycode` 가 PATH 에 없었다** — 두 기기 모두. `$PREFIX/bin` 심볼릭 링크로 해결.
3. **`pkill -f "easycode /serve"` 가 자기 셸까지 죽였다** — 패턴이 실행 중인 명령줄에
   들어 있어서 kill 이 자기 자신을 맞았다. 그 뒤로는 `ps | awk` 로 PID 를 골라 kill 한다.

## Android 시스콜 문제 (중요)

relay 에서 리스너가 `/probe` 요청마다 `SIGSYS: bad system call` 로 죽었다.

원인은 **`faccessat2`** — Android 의 seccomp 필터가 이 시스콜을 막는다.
Go 의 `os/exec.LookPath` 가 실행 파일을 찾을 때 이걸 부르므로, `exec.Command("df", ...)`
한 줄이 프로세스를 죽인다.

게다가 Termux 의 `df` 는 바이너리가 아니라 **셸 래퍼**다:

```
#!/data/data/com.termux/files/usr/bin/sh
unset LD_LIBRARY_PATH LD_PRELOAD
PATH=/system/bin exec /system/bin/df "$@"
```

절대경로를 넘겨도 이 스크립트 안에서 다시 PATH 를 훑는다.

**해결**: 외부 프로세스를 아예 부르지 않는다.
- 저장공간 → `syscall.Statfs` (커널에 직접)
- 파이썬 버전 → 파일 존재 확인
- 셸 실행 → `exec.Command(shellPath(), "-c", ...)` 절대경로 고정

## 확인한 것

```
$ curl http://127.0.0.1:8044/probe     → json (arch, cpus, disk, ram)
$ curl -X POST .../exec -d '{"command":"uname -m"}'  → armv8l / EXEC_OK
```

| 확인 | 결과 |
|---|---|
| relay `easycode /list` | ✓ |
| relay `easycode /run` | ✓ armv8l |
| relay TUI 실행 | ✓ |
| 폰 `easycode /list` | ✓ |
| 폰 TUI 실행 | ✓ |
| 폰 리스너 `/probe`·`/exec` | ✓ |
| 외부에서 `125.182.134.165:9022` | ✓ aarch64 연결 |
| `go test ./...` | ✓ 13개 패키지 |
