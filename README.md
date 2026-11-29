# EasyCodeAI

A Termux-first, OpenAI-compatible coding agent powered by NVIDIA NIM.

**Alpha0.1** provides a Termux-first Go CLI coding agent with streamed NVIDIA NIM tool-calling, resumable conversations, workspace-aware project discovery and source search, guarded file modification, and bounded verification.

## Design goals

- Run directly in Termux; no desktop runtime or hosted agent server.
- Use NVIDIA NIM's OpenAI-compatible API.
- Stream each inference response, batch multiple tool calls into one model turn where supported, and retry transient 429/502/503/504 responses with bounded backoff.
- Persist the full model conversation, assistant tool calls, and tool results so interrupted tasks can be resumed.
- Keep file access inside the selected workspace.
- Iterate through inspect → plan → edit → test → repair.

## Queueing strategy and limitations

EasyCodeAI batches all tool calls returned in one assistant response, executes them locally, then sends the collected tool results together in the next inference request. This avoids a separate model request for every individual tool. It does **not** bypass NVIDIA's queue: each new inference request can be queued again. A completed response is not treated as a persistent server-side session, and streaming is not described as queue-free execution.

## Requirements

- Go 1.22+
- Termux: `pkg install golang git`
- NVIDIA NIM API key and an OpenAI-compatible NIM endpoint

## Build and run

On Termux, install the prerequisites and run the included installer:

```sh
pkg install git golang
git clone --branch Alpha0.1 https://github.com/8dia479/EasyCodeAI.git
cd EasyCodeAI
bash scripts/install-termux.sh
```

The installer builds the CLI and installs it to `$PREFIX/bin/easycode`. Run `easycode --doctor` to check the local Go/Python/Node tools and NIM configuration without sending an API request. For a manual build:

```sh
go mod tidy
go build -trimpath -o easycode ./cmd/easycode
```

Run `make check` to execute the race-enabled tests, vet, and build checks locally. To cross-compile a Termux Android ARMv7 binary on a Linux build machine with Android NDK r27c installed, run `make build-android-armv7`; set `ANDROID_NDK_HOME` if the NDK is not under `$ANDROID_HOME/ndk/27.2.12479018`. The output is `dist/easycode-android-armv7`.

## Environment variables

- `NIM_API_KEY` — required; keep it out of source control
- `NIM_BASE_URL` — defaults to `https://integrate.api.nvidia.com/v1`
- `NIM_MODEL` — model to start with; `--model` wins, then `config.json`, then the first catalog entry
- `EASYCODE_WORKSPACE` — workspace path; defaults to current directory
- `EASYCODE_STATE_DIR` — checkpoint directory; defaults to `~/.easycode`, and the TUI points it at `<project>/.easycode`
- `EASYCODE_SESSION` — optional named task session; can also be set with `--session`. The TUI assigns a fresh timestamped session to each new task

New flag: `--effort minimal|low|medium|high|maximum` overrides the stored level for one invocation.

## Run the agent

Set your NVIDIA NIM credentials and model ID:

```sh
export NIM_API_KEY="your-api-key"
export NIM_MODEL="your-nim-model-id"
export NIM_BASE_URL="https://integrate.api.nvidia.com/v1"
```

Start the OpenCode-inspired full-screen terminal UI in the project directory:

```sh
cd /path/to/your/project
easycode --workspace . --session my-project --allow-overwrite --allow-project-execution
```

Or submit a one-shot task:

```sh
easycode --workspace . --session my-project --allow-overwrite --allow-project-execution --max-rounds 40 --prompt "Inspect the project, implement the requested change, and verify it."
```

Resume that same task later with the same session name:

```sh
easycode --workspace . --session my-project --allow-overwrite --allow-project-execution --max-rounds 40 --resume
```

Omit `--allow-overwrite` to prevent replacement of existing files. Omit `--allow-project-execution` to keep Go tests/build disabled; Python and JavaScript syntax-only checks remain available.

## Current tools

- `list_files` — list workspace entries
- `read_file` — read a workspace file (up to 1 MiB) or a bounded line range in larger files
- `write_file` — create or replace a workspace file (existing-file replacement requires `--allow-overwrite`)
- `inspect_project` — detect project languages and common manifests without executing project code
- `search_files` — bounded case-insensitive source search, skipping dependency/build folders
- `run_checks` — Python AST and JavaScript syntax checks; Go test/vet/build only when explicitly enabled

Use `--max-rounds N` (1–200) to set the model-round budget for each invocation; `/resume` or `--resume` continues the same task with a fresh budget.

The model does not receive arbitrary shell access. Existing files are backed up under the EasyCodeAI state directory before an allowed replacement (up to 16 MiB per source file). Large files can be inspected in line ranges of up to 1000 lines per call. Python and JavaScript checks are syntax-only; Go tests/build can execute project code and require `--allow-project-execution`. All verification subprocesses have a five-minute timeout and a 1 MiB output cap.

## Interactive terminal UI

Run `easycode` in a project directory (no `--prompt`) to open the full-screen TUI. It uses the alternate screen, redraws on resize, and adapts down to a 30x10 window.

```
 ◆ EasyCodeAI  📁 my-project · ⎇ main · model Nemotron 3 Ultra · effort medium · ○ 대기
 ────────────────────────────────────────────────────────────────────────────
  …conversation and tool activity…
 ────────────────────────────────────────────────────────────────────────────
 › type a task, or / for commands▌
 Ctrl+C 취소/종료  ·  Tab 자동완성  ·  PgUp/PgDn 스크롤  ·  /help
```

The header always shows the active project, git branch (read from `.git/HEAD`), model display name, effort level, and whether a task is running.

### Slash-command completion

Typing `/` opens a listed popup directly under the input, grouped and described. It filters live as you type, `↑`/`↓` move the selection, `Tab` completes, `Enter` accepts and runs, `Esc` closes without clearing what you typed, and `Ctrl+O` reopens it. Commands that take an argument (`/model`, `/effort`, `/resume`, `/project`) also complete their arguments from the real catalog and session list. An unknown command prints the closest matches instead of failing silently.

### Commands

| Command | What it does |
| --- | --- |
| `/project` | Project picker: open a registered project and switch to it, or create a new one. The `＋ 새 프로젝트 만들기` row is always last and asks for a name in a text box. Sub-commands: `list`, `info`, `new [name]`, `open <path>`, `reset`, `name <name>` |
| `/init` | Analyse the project and create `.easycode/` (config + sessions). Never touches source files |
| `/model` | Model picker built from what the endpoint actually serves: display name, provider, description, current selection. Applying it updates the header and saves the setting |
| `/models` | Show the catalog; `/models sync` (or `refresh`, `동기화`) forces a refetch from `GET /models` |
| `/effort` | Picker over minimal → maximum with per-level descriptions, grouped by whether the active model supports the level |
| `/connect` | Shows the endpoint and whether a key is set (never the key), then pings the endpoint |
| `/permissions` | Toggle read / write / delete / shell / network with `Enter`; saved immediately |
| `/config` | Show global and project config paths, model, effort and permission state; `/config reset` restores defaults |
| `/sessions` | Picker over this project's saved sessions with task text, age and phase |
| `/resume` | Resume the most recent unfinished session, or `/resume <name>` |
| `/new` | Start a new session (auto-named by timestamp unless given a name) |
| `/compact` | Compact the visible transcript (the checkpoint keeps full history) |
| `/clear` | Clear the visible conversation only |
| `/undo` | Restore the most recent file the agent wrote (deletes it if it was new) |
| `/redo` | Put back what `/undo` reverted |
| `/status`, `/agents`, `/help`, `/exit` | Checkpoint status, agent list, full help, exit |

`/undo` and `/redo` work from a write journal at `<project>/.easycode/journal.json`. Every successful `write_file` is recorded with its backup path, so an edit can be reverted byte for byte and a newly created file can be removed and recreated. Nothing is inferred: if the journal is empty or unreadable the command says so instead of pretending.

### Keys

`Tab`/`Enter` complete · `↑`/`↓` move in lists · `PgUp`/`PgDn` scroll the transcript · `Ctrl+O` completion · `Ctrl+A`/`Ctrl+E` line start/end · `Ctrl+U`/`Ctrl+K` delete before/after cursor · `Ctrl+W` delete word · `Ctrl+L` clear screen · `Esc` clear input or close a panel.

`Ctrl+C` has exactly two meanings. While a task is running it cancels it (the checkpoint is kept, so `/resume` continues). When idle it asks for confirmation before exiting and restores the terminal. The same is true while an approval dialog is open: the dialog is denied so the agent goroutine is released, and the task is cancelled.

### Approval and permissions

Writing files and running project checks are gated. Before either happens a dialog appears with the tool name, the reason, and the arguments, and the agent goroutine blocks until you answer `y` or `n`. Permissions are checked first: with write permission off the agent receives `TOOL DENIED` and cannot write, and it reports that limitation instead of claiming the work was done.

### Chats

The terminal UI behaves like a chat app, because that is what it is.

- Starting it opens the last conversation **with its messages on screen**.
- `/chats` is the sidebar: each row is a conversation's title (the first thing
  you asked), the last answer, and how long ago it was. Arrow keys and Enter
  open one; it draws the history and the next message continues it.
- `/new` starts a new conversation; the old one is still in the list.
- `/chats delete` removes one, after asking.
- Sending a message never creates a new conversation. That was the old bug.

Old name: `/sessions` still works and does the same thing.

### Sessions are conversations

A session is one continuous conversation with the agent, not one message. Sending
a second message appends to the conversation that is already open: the model
receives everything said before, so "now add login" knows what the analysis
found. The session id is shown in the header (⧉) and does not change until you
ask for a new session.

| command | effect |
| --- | --- |
| (starting the program) | reopens the project's active session, with its history |
| message | appended to the current session — never a new one |
| `/new` | starts a separate conversation; the old one stays on disk |
| `/resume` | lists this project's conversations (task, message count, last reply, age) and continues the one you pick |
| `/sessions` | same list as a browser; `/sessions delete <key>` asks before deleting |
| `/clear` | asks, then empties the conversation — the session id and file stay |

History lives in `<project>/.easycode/sessions/`, one file per session, so it
survives quitting the program. When the conversation outgrows the model's
context, the request is compacted, and the complete transcript is written beside
the checkpoint before anything is dropped — the record is never destroyed.
The agent still re-reads the files on disk rather than trusting the
conversation about what a file contains.

### Waiting policy

A large model on a long prompt can be silent for minutes before its first
token. On the live endpoint `google/gemma-4-31b-it` was measured at three
minutes forty-four seconds of silence before answering correctly, so silence is
never treated as failure on its own — the four limits below are, and each one
says which it is when it trips.

| phase | default | what it bounds | change with |
| --- | --- | --- | --- |
| `connect` | 30s | TCP/TLS dial to the endpoint | `/timeout connect 45s` |
| `first_token` | 5m | from an accepted request to the first byte | `/timeout first 10m` |
| `stream_idle` | 3m | the gap between tokens once the stream started | `/timeout idle 5m` |
| `task` | none | the whole task, wall clock | `/timeout task 30m` |
| `model_list` | 20s | `GET /models` and other metadata | `/timeout list 30s` |

`/timeout` with no arguments prints the policy; the same values live in
`~/.easycode/config.json` under `"timeouts"` and accept `300`, `90s`, `5m`, or
`0` for "no limit". While a request is waiting the input line shows a live
clock (`모델 응답 대기 중 · 대기 01:42`), Ctrl+C cancels only that wait, and
`/retry` re-sends the last request by resuming the checkpoint — tool calls that
already ran are not run again.

Errors are reported by cause, because "request failed" explains nothing:
connection refused, no token after the first-token budget, stream stalled
mid-answer, the server's own HTTP error, the socket dying, and the whole-task
limit each get their own message and their own suggested fix.

### Configuration

Settings live in two JSON files, and the project file overrides the global one:

- `~/.easycode/config.json` — global defaults
- `<project>/.easycode/config.json` — project overrides (`model`, `effort`, `permissions`, `models`)

A missing file, a partial file, or a corrupt file all fall back to defaults with a warning rather than failing to start.

### The model list comes from the endpoint

`/model` is not a fixed menu. On startup the TUI fetches `GET {base}/models` in the background, filters out anything that cannot hold a chat (embeddings, guardrails, safety classifiers, vision encoders, retrievers, translators), and turns the remaining ids into names — `nvidia/nemotron-3-ultra-550b-a55b` becomes **Nemotron 3 Ultra 550B A55B**. A picker that is already open rebuilds itself when the fetch lands.

The result is cached in `.easycode/models-cache.json` next to the project, so the next start shows the real list even offline. The cache stores **ids only**: names and descriptions are re-derived on load, which means a naming fix reaches caches that already exist. The picker title always says which situation you are in — `API 17개 · 방금` when the list came from the endpoint, `내장 기본값 (API 미연결)` when it did not. A failed fetch never empties the list and never claims the built-in seed is real.

If the model you had selected is no longer served, it is replaced with a callable one and the change is explained in the transcript rather than failing later at request time. The replacement is chosen by name-token overlap, then "is a general chat model", then parameter count — so a dropped `llama-3.3-nemotron-49b` becomes `nemotron-3.5-lightning-30b`, not a code-completion model and not a 550B one. The request path is told about the swap at the same moment the header changes; the two cannot drift apart.

Two behaviours learned from real device runs and pinned by tests: a request that is conversational ("say hello") is answered in one round instead of triggering project inspection, and `run_checks` refused by a permission is recorded as *unavailable*, not *failed*, so the agent states the limitation once instead of retrying a tool that can never run.

The effort level is not decoration: it is injected into the system prompt (`config.EffortHint`), so minimal and maximum actually change how much the agent inspects, plans, and verifies. A model that declares a restricted `effort` list in the catalog refuses unsupported levels with an explicit message instead of pretending to apply them.

## OpenCode reference

The CLI interaction and agent architecture are informed by the public OpenCode project. EasyCodeAI is an independent Go implementation. OpenCode is MIT-licensed; any future direct code adaptation must retain the applicable copyright and license notices.

## Development status

Alpha0.1 now includes the core Termux CLI workflow (NIM streaming/tool calls, project discovery, source search, guarded file writes, resumable named sessions, bounded context compaction, verification-state tracking) and the redesigned terminal UI described above: live slash-command completion, model and effort pickers backed by persisted configuration, project creation and switching, a session browser, a permission editor, and a blocking approval gate with an activity feed.


### Handing over a task and walking away

Two keys make an overnight run possible:

- In a write/run dialog, `a` allows that tool for the rest of the task and `A` allows everything for the rest of the task.
- `Ctrl+Y` toggles the same unattended mode at any time; the header shows `🔓 무인` while it is on, so it is never silently active.

Unattended mode never survives as a setting: it applies to the task in front of you and is off on the next start.

`Ctrl+C` parks the current task as `interrupted` with its full conversation saved. Closing the TUI and running `easycode --workspace <project>` later, then `/resume` (or `easycode --resume`), continues from the exact round it stopped at — model, tool calls and tool results intact.

A model that accepts a request and then sends nothing is the one thing that can waste a night. The stream fails after 90 seconds of silence with a message naming the model, instead of climbing through rounds with no output.

### Projects

`/project` opens the picker; the last row, `＋ 새 프로젝트 만들기`, asks for a name in a text box and creates `<current project>/<name>/.easycode/`. Nothing else on disk is touched and existing source files are never rewritten. `/project new` with no name opens the same box instead of printing usage.

Switching projects moves the **agent**, not just the header: the tool registry is rebuilt against the new root, containment checks follow, and the session checkpoint directory moves with it, so `/sessions` and `/resume` never mix two projects. The transcript says plainly that the working folder moved.

Tools cannot touch `.easycode/`: it holds the session checkpoint, the undo journal, and the model cache, none of which is project content. Reading the checkpoint would dump the whole message history into the transcript.

The test suite covers the completion popup and every key binding on it, model selection and persistence, effort application and honest refusal, permission toggling and enforcement, project create/switch without touching source files, session listing and resume, Ctrl+C in all three states (idle, working, dialog open), layout at 30x10 through 120x40, and the original CLI behaviour. An end-to-end test drives the real agent against a fake OpenAI-compatible server through a tool call, an approval, a file write, and a permission denial. The model catalog is tested against the shape of the real response: filtering, naming, cache round-trips including caches written by older builds, in-place refresh, offline start, fetch failure, and replacement selection.

Remaining work: deeper TypeScript/Java/Kotlin/Rust/C/C++/.NET checks, stronger filesystem race resistance (current path checks cannot eliminate all TOCTOU races), session deletion, side-by-side diff rendering in the TUI, and queue telemetry/adaptive scheduling based on measured NIM behaviour.
