# 샌드박스 연결이 "unable to fetch" 로 실패하던 문제

## 증상

폰에서 `/serve sandbox 6974` 를 띄우고, 웹에서 `192.168.219.103:6974` 로
연결하면 브라우저에 **unable to fetch** 가 떴다.

## 원인은 셋이었다

### 1. ssh 가 HTTP 포트에 물려 멈췄다

`Probe` 는 무조건 ssh 를 먼저 시도했다. 6974 는 ssh 가 아니라 easycode
샌드박스 리스너(평범한 HTTP)라, TCP 핸드셰이크는 성공하고 그 뒤 배너 교환에서
**영원히 대기**했다. HTTP 폴백은 ssh 가 *실패*해야 도는데 실패하지 않았다.

`ConnectTimeout` 은 TCP 연결만 덮는다. 인증 단계의 정지는 막지 못한다.
→ `ServerAliveInterval=3 ServerAliveCountMax=2` 와 `cmd.WaitDelay` 를 넣고,
   포트가 22 가 아니면 **HTTP 를 먼저** 시도하도록 순서를 바꿨다.

### 2. relay 에서 데몬이 SIGSYS 로 죽었다

이게 진짜 "unable to fetch" 였다. 요청이 30 초를 넘기자 브라우저가 끊었고,
그 사이 서버는 죽어 있었다.

```
PC=0x1b2f8 sigcode=1  (SIGSYS)
  syscall.faccessat2
  os/exec.findExecutable
  os/exec.LookPath
  os/exec.Command("ssh", ...)
  internal/sandbox.sshCmd
```

Android 의 seccomp 정책이 `faccessat2` 를 **거부가 아니라 즉사**로 처리한다.
`exec.Command("ssh", …)` 가 내부에서 `LookPath` 를 부르고, 그게 `Eaccess` 를
부르고, 그게 `faccessat2` 를 부른다.

→ `exec.LookPath` 를 쓰지 않는다. `/usr/bin/ssh` 등 후보를 `os.Stat`(openat)
   으로 확인하고 절대 경로로 실행한다. 없으면 ssh 는 건너뛰고 HTTP 로 간다.

이 실패는 Termux 에서 돌아가는 데몬 전체에 해당한다 — 샌드박스를 한 번
연결하려다 서버가 통째로 죽는 문제라, SSH 를 안 쓰는 사용자에게도 영향이 있었다.

### 3. `root` 라는 사용자명이 박혔다

폰 사용자는 `u0_a403` 인데 저장된 항목은 `root@192.168.219.103:6974` 였다.
HTTP 경로에서는 쓰이지 않지만 ssh 경로에서는 곧바로 실패한다.
웹에서 사용자 칸을 비우면 들어가지 않도록 고칠 여지가 있다(미수정).

## 결과

relay 에서 실측:

```
$ ./easycode3 /connect 192.168.219.103 6974
connected 192.168.219.103 (192.168.219.103)  arm64  4 cores
  RAM 3546 MB free  disk 119.6 GB free

$ ./easycode3 /run "echo HTTP-EXEC-OK; uname -m"
HTTP-EXEC-OK
aarch64
--- exit 0 on 192.168.219.103 (arm64) ---
```

저장된 항목에 `arch: arm64`, `ram_free_mb: 3546`, `kind: easycode` 가 들어갔다.
9445/9446 둘 다 응답하고, 크래시 로그는 0건이다.

## 남은 것

- 웹 UI 에서 **사용자 칸을 비우면** `USER` 환경변수(Termux 는 `u0_a81`)가
  들어간다. HTTP 샌드박스에는 무해하지만 표시가 지저분하다.
- `/connect` 는 저장 전에 프로브한다. 응답이 없으면 여전히 저장되므로
  같은 주소를 다시 넣으면 중복 항목이 생긴다.
