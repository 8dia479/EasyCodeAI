# 샌드박스 사용법 — 헷갈리기 쉬운 두 가지

## 왜 헷갈렸나

`/serve` 가 두 가지 일을 했다. 그래서 웹서버를 끄려고 `/serve 중지` 를 쳤는데
샌드박스 리스너가 켜진 것처럼 보였다. 이제 갈라놓았다.

| 명령 | 하는 일 |
|---|---|
| `/serve` | **이 프로젝트의 웹 앱**을 브라우저로 연다 |
| `/serve 중지` | 그 웹 앱을 닫는다 |
| `/sandbox` | **다른 기기(휴대폰)** 를 다룬다 |

## 샌드박스 — `/sandbox`

```
/sandbox              기기 목록
/sandbox use phone    이 기기에서 작업
/sandbox uname -m     이 기기에서 명령 실행
/sandbox serve 8022   이 기기에 리스너 열기
```

`/list`, `/run`, `/connect` 도 그대로 있다. `/sandbox` 는 같은 것들을 한 이름 아래 모은 것이다.

## 폰에서 샌드박스를 "연다"는 뜻

두 가지 다른 일이 있다.

**1. 폰을 다른 기기에서 조종할 수 있게 하기 (리스너)**

폰에서:
```
easycode /serve sandbox 8081
```
그러면 폰이 HTTP 리스너를 연다. 다른 기기에서 `easycode /connect <폰IP> 8081`.

**2. 폰에서 다른 기기를 조종하기**

폰에서:
```
easycode /connect 192.168.219.1 22 root
easycode /sandbox
```
폰이 조종하는 쪽이 된다.

**3. 그냥 폰에서 AI를 쓰기**

리스너도 연결도 필요 없다. `easycode` 만 치면 된다.

## 크래시 — 고친 것

`/serve 중지` 뒤에 죽은 것은 명령 탓이 아니었다.

```
runtime error: slice bounds out of range [:13] with capacity 12
  tui.(*Model).inputLine  styles.go:220
```

커서(13)가 입력 길이(12)보다 커진 상태로 렌더링해서 죽었다.

**원인**: `Ctrl+K` 가 `m.input = m.input[:m.cursor]` 로 잘랐다. 이렇게 자르면
**슬라이스 용량까지 커서 위치로 줄어든다**. 이후 커서가 그보다 크면 `[:13]` 이 실패한다.

**수정**:
- `clampCursor()` — 모든 편집 경로(백스페이스·Delete·Ctrl+U·Ctrl+K·Ctrl+W·자동완성)가 커서를 범위 안으로 맞춘다
- `Ctrl+K` 는 자르지 않고 **복사**한다 (`append([]rune(nil), ...)`) — 남은 용량에 나중에 쓰는 것도 막는다
- `inputLine` 은 렌더링 직전에 한 번 더 커서를 조정한다 — 어떤 상태가 남아도 화면은 안 죽는다

**검증**: `/serve` → Ctrl+U → `/serve 중지` → Ctrl+K → Enter 를 폰에서 그대로 입력,
패닉 없음. 회귀 테스트 `cursor_test.go` 추가.
