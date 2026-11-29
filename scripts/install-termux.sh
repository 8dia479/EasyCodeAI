#!/data/data/com.termux/files/usr/bin/bash
# ============================================================================
#  EasyCodeAI — Termux installer
#
#  Go 컴파일을 하지 않는다. GitHub Release 에 미리 빌드된
#  Android ARMv7 바이너리를 내려받아 설치만 한다.
#
#  사용법
#    curl -fsSL https://raw.githubusercontent.com/8dia479/EasyCodeAI/Alpha0.1/scripts/install-termux.sh | bash
#
#  환경변수
#    EASYCODE_VERSION   설치할 릴리스 태그 (기본: termux-alpha0.1)
#    EASYCODE_PREFIX    설치 경로 (기본: $PREFIX)
#    EASYCODE_NO_VERIFY 1 이면 체크섬 검증을 건너뛴다 (권장하지 않음)
# ============================================================================
set -eu

REPO="8dia479/EasyCodeAI"
RELEASE_TAG="${EASYCODE_VERSION:-termux-alpha0.1}"
ASSET="easycode"
PREFIX_DIR="${EASYCODE_PREFIX:-${PREFIX:-}}"
TARGET="$PREFIX_DIR/bin/easycode"
TMPDIR_EASY="$(mktemp -d 2>/dev/null || mktemp -d -t easycode)"

cleanup() { rm -rf "$TMPDIR_EASY" 2>/dev/null || true; }
trap cleanup EXIT INT TERM

say()  { printf '%s\n' "$*"; }
fail() { printf 'error: %s\n' "$*" >&2; exit 1; }

# ── 1. Termux 환경 확인 ─────────────────────────────────────
if [ -z "$PREFIX_DIR" ] || [ ! -d "$PREFIX_DIR" ]; then
  fail "This installer must run inside Termux on Android.
       \$PREFIX is not set. If you are on a desktop Linux, build from source instead."
fi
if [ ! -d "$PREFIX_DIR/bin" ]; then
  fail "$PREFIX_DIR/bin not found. Is this a working Termux installation?"
fi

case "$(uname -m)" in
  armv7l|armv8l|arm) : ;;
  *) fail "Unsupported CPU: $(uname -m). This build targets 32-bit ARM (armeabi-v7a)." ;;
esac

# ── 2. 최소 명령어 확인 (go 는 필요 없다) ───────────────────
DOWNLOADER=""
if command -v curl >/dev/null 2>&1; then
  DOWNLOADER="curl"
elif command -v wget >/dev/null 2>&1; then
  DOWNLOADER="wget"
else
  fail "Neither curl nor wget is available. Install one:
       pkg install curl"
fi

HASHER=""
if command -v sha256sum >/dev/null 2>&1; then
  HASHER="sha256sum"
elif command -v shasum >/dev/null 2>&1; then
  HASHER="shasum -a 256"
fi

fetch() {  # fetch <url> <output>
  if [ "$DOWNLOADER" = "curl" ]; then
    curl -fsSL --retry 3 --retry-delay 2 -o "$2" "$1"
  else
    wget -q -O "$2" "$1"
  fi
}

say "EasyCodeAI installer"
say "  release : $RELEASE_TAG"
say "  target  : $TARGET"
say ""

# ── 3. 릴리스에서 바이너리 내려받기 ─────────────────────────
BASE="https://github.com/$REPO/releases/download/$RELEASE_TAG"

say "Downloading binary …"
if ! fetch "$BASE/$ASSET" "$TMPDIR_EASY/$ASSET"; then
  fail "Could not download the binary.

  Possible reasons
    - The release '$RELEASE_TAG' does not exist yet.
      Open https://github.com/$REPO/actions and confirm the
      'Go CI' workflow succeeded on the Alpha0.1 branch.
    - The asset was removed or the tag was renamed.
    - Network is blocked.

  Manual fallback
    Open https://github.com/$REPO/releases/tag/$RELEASE_TAG
    and download '$ASSET' yourself, then run:
      install -m 755 $ASSET \"$TARGET\""
fi

[ -s "$TMPDIR_EASY/$ASSET" ] || fail "Downloaded file is empty."

# ── 4. 무결성 검증 ──────────────────────────────────────────
if [ "${EASYCODE_NO_VERIFY:-0}" != "1" ] && [ -n "$HASHER" ]; then
  say "Verifying checksum …"
  if fetch "$BASE/$ASSET.sha256" "$TMPDIR_EASY/$ASSET.sha256" 2>/dev/null; then
    expected=$(awk '{print $1}' "$TMPDIR_EASY/$ASSET.sha256" | head -1)
    actual=$($HASHER "$TMPDIR_EASY/$ASSET" | awk '{print $1}')
    if [ "$expected" != "$actual" ]; then
      fail "Checksum mismatch — refusing to install.
  expected: $expected
  actual  : $actual
  Retry the install. If it keeps failing, download manually from
  https://github.com/$REPO/releases/tag/$RELEASE_TAG"
    fi
    say "  checksum ok ($actual)"
  else
    say "  warning: checksum file not published for this release — skipping"
  fi
elif [ -z "$HASHER" ]; then
  say "  warning: no sha256 tool found — skipping verification"
fi

# ── 5. 아키텍처 확인 (ELF32 / ARM / Android linker) ─────────
if command -v readelf >/dev/null 2>&1; then
  if ! readelf -h "$TMPDIR_EASY/$ASSET" 2>/dev/null | grep -q 'ARM'; then
    fail "Downloaded file is not an ARM binary. Refusing to install."
  fi
  if ! readelf -l "$TMPDIR_EASY/$ASSET" 2>/dev/null | grep -q '/system/bin/linker'; then
    fail "Downloaded file is not linked for Android. Refusing to install."
  fi
  say "  architecture ok (ELF32 ARM, Android linker)"
fi

# ── 6. 기존 설치 교체 (안전하게: 임시 파일 → rename) ────────
BACKUP=""
if [ -f "$TARGET" ]; then
  BACKUP="$TARGET.bak.$(date +%Y%m%d-%H%M%S)"
  cp -p "$TARGET" "$BACKUP" || fail "Could not back up the existing binary."
  say "Backed up existing install → $BACKUP"
fi

install -m 755 "$TMPDIR_EASY/$ASSET" "$TARGET.tmp.$$" \
  || fail "Could not write to $TARGET (permission denied?)"
mv -f "$TARGET.tmp.$$" "$TARGET" || {
  rm -f "$TARGET.tmp.$$"
  fail "Could not replace $TARGET"
}
say "Installed: $TARGET"

# ── 7. 실행 확인 ────────────────────────────────────────────
say ""
if ! "$TARGET" --help >/dev/null 2>&1; then
  fail "Installed binary does not run.

  Restore the previous version:
    mv \"$BACKUP\" \"$TARGET\"
  Then report the issue with the output of:
    $TARGET --help"
fi
say "Installation OK — 'easycode --help' responded."

# ── 8. NIM 환경변수 안내 ────────────────────────────────────
if [ -z "${NIM_API_KEY:-}" ]; then
  say ""
  say "NIM_API_KEY is not set. Add it to your shell profile (~/.bashrc):"
  say ""
  say "  export NIM_API_KEY=\"nvapi-...\""
  say "  export NIM_MODEL=\"nvidia/llama-3.3-nemotron-super-49b-v1\""
  say ""
  say "Then reload: source ~/.bashrc"
else
  say "NIM_API_KEY is already set."
fi

say ""
say "Run: easycode --doctor"
