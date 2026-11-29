#!/data/data/com.termux/files/usr/bin/bash
# Keep the EasyCodeAI server running on a phone.
#
# The point of the daemon is that the work outlives the terminal. That only
# holds if the daemon itself comes back after a reboot, so this script is
# written to be safe from cron, from ~/.bashrc, and from a person typing it.
set -u
PREFIX=${PREFIX:-/data/data/com.termux/files/usr}
BIN="$PREFIX/bin/easycode-bin"
STATE="${EASYCODE_DAEMON_DIR:-$HOME/.easycode-daemon}"
PORT="${EASYCODE_DAEMON_PORT:-8010}"
mkdir -p "$STATE"
LOG="$STATE/daemon.log"
PIDFILE="$STATE/daemon.pid"

running() {
  [ -f "$PIDFILE" ] || return 1
  pid=$(cat "$PIDFILE" 2>/dev/null) || return 1
  [ -n "$pid" ] && kill -0 "$pid" 2>/dev/null
}

case "${1:-start}" in
  start)
    if running; then
      echo "already running (pid $(cat "$PIDFILE")) on port $PORT"
      exit 0
    fi
    if [ ! -x "$BIN" ]; then
      echo "easycode-bin is not installed at $BIN" >&2
      exit 1
    fi
    if [ -z "${NIM_API_KEY:-}" ] && [ -f "$HOME/ai-study-notes/API.env" ]; then
      # The key lives in one place on this phone; do not make the user
      # duplicate it into a service file.
      set -a; . "$HOME/ai-study-notes/API.env"; set +a
    fi
    # No token any more: the first account created in the browser becomes the
    # administrator, and everyone after that needs that administrator's say-so.
    setsid nohup "$BIN" daemon --addr "0.0.0.0:$PORT" >> "$LOG" 2>&1 &
    echo $! > "$PIDFILE"
    sleep 2
    if running; then
      echo "EasyCodeAI server started (pid $(cat "$PIDFILE"))"
      echo "  log   : $LOG"
      echo "  open  : http://$(hostname -I 2>/dev/null | awk '{print $1}'):$PORT/"
      echo "          (first visit creates the administrator account)"
    else
      echo "the server did not stay up; last lines of the log:" >&2
      tail -5 "$LOG" >&2
      exit 1
    fi
    ;;
  stop)
    if running; then
      kill "$(cat "$PIDFILE")" 2>/dev/null
      rm -f "$PIDFILE"
      echo "stopped"
    else
      echo "not running"
    fi
    ;;
  status)
    if running; then
      echo "running (pid $(cat "$PIDFILE")) on port $PORT"
      # /api/health is public on purpose: it is the liveness check a script
      # needs, and it reveals no account data.
      curl -s --max-time 3 "http://127.0.0.1:$PORT/api/health" && echo
    else
      echo "not running"
      exit 1
    fi
    ;;
  restart)
    "$0" stop; sleep 1; "$0" start
    ;;
  *)
    echo "usage: $0 start|stop|status|restart" >&2
    exit 2
    ;;
esac
