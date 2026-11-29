# EasyCodeAI Development Log

## 2026-11-09 — Terminal UI redesign

### Added

- `internal/config`: global (`~/.easycode/config.json`) and project (`<project>/.easycode/config.json`) settings with merge, per-scope save, and a corrupt-file fallback that warns instead of failing. Holds the model catalog, effort level, and permission set.
- `internal/project`: project registry (`~/.easycode/projects.json`), creation, switching, `.easycode/` layout, bounded language/manifest detection, and a `.git/HEAD` branch read that avoids spawning a process per render.
- `internal/session`: reads the agent's checkpoints into a list (task text, phase, round, age) and validates session keys against the agent's own rules.
- `nim.ListModels` / `nim.Ping`: live catalog sync and an honest connectivity check.
- `internal/config` model catalog (`catalog.go`): the picker is built from `GET {base}/models`, not a seed list. Non-chat ids (embeddings, guardrails, safety classifiers, vision encoders, retrievers, translators) are filtered out; the rest are named from their id (`nemotron-3-ultra-550b-a55b` → `Nemotron 3 Ultra 550B A55B`) with a generated one-line description. The result is cached as **ids only** in `<project>/.easycode/models-cache.json` and relabelled on load, so a naming fix reaches existing caches and a stale label can never survive. Background refresh on startup and whenever the picker opens with a stale cache; an open picker rebuilds itself in place. A failed fetch leaves the list intact and the header says `내장 기본값 (API 미연결)` instead of pretending the seed is a real catalog. If the selected model disappears from the endpoint it is replaced with a callable one and the swap is explained in the transcript.
- Full-screen TUI rewrite (`internal/tui`): header (project, branch, model, effort, state), transcript, activity feed, completion popup, footer hints, and eight screens (model, effort, permissions, project, sessions, help, confirm, approval).
- Slash-command completion with live filtering, grouped descriptions, `↑`/`↓`/`Tab`/`Enter`/`Esc`, argument completion for `/model`, `/effort`, `/resume`, `/project`, and edit-distance suggestions for typos.
- Blocking approval gate for `write_file` and `run_checks`, with permission checks in front of it. Denials are reported to the model as `TOOL DENIED` so it cannot claim success.
- Effort is injected into the system prompt; models may declare a restricted level list and unsupported levels are refused with an explanation.
- Agent hooks (`SetHooks`) so the TUI can render tool progress and receive approvals without the agent importing the UI.
- `/undo` and `/redo` backed by a write journal (`<project>/.easycode/journal.json`): each successful write records the target and its backup, so undo restores the previous bytes or removes a new file, and redo puts the agent's content back.

### Unattended overnight runs

- `Ctrl+Y` and the `a` / `A` dialog keys turn off approval prompts for the rest of a task, and the header marks the mode while it is on. Without it, "hand over a task and sleep" stalled at the first file write.
- The checkpoint directory was resolved from the environment first, so the TUI's per-task `EASYCODE_STATE_DIR` overrode what the agent had bound, and a resumed task could read a stale conversation. The agent's own binding now wins and the CLI binds it at startup.
- A model that accepted the request and sent no bytes hung the round silently: `moonshotai/kimi-k3.1-pro` and `google/gemma-4-31b-it` did not produce a single token in 60s against the live endpoint while `nvidia/nemotron-3.5-lightning-30b-a3b` answered in 10s. Each round banner now names the model that is answering.
- **That first fix was wrong, and it cost work.** A blanket 90s silence limit turned "the model is thinking" into "the request failed". Measured on the live endpoint with a ~7k-token prompt: `google/gemma-4-31b-it` stayed silent for **3m44s** and then answered correctly, and `moonshotai/kimi-k3.1-pro` for 20s. The 90s rule killed a perfectly good request, and there was nothing to retry around — the task was simply lost.
- **Sessions were per message, which made the agent forget everything.** `Agent.Run` built a fresh checkpoint for every task and parked the previous one in an archive, while the TUI minted a new session key on each send. Two messages meant two conversations: the second could not recall the first. The agent now appends to the open session, keeps one system prompt at the front, reopens the project's active session at startup, and `/resume` lists conversations with their message counts and continues the picked one. Verified against the live endpoint: asking "what is my favourite colour" after telling it "teal" in a previous message answers "teal", in one session file.
- The limits are now four separate things, each configurable, each with its own error: connect 30s, first token 5m, stream idle 3m, whole task unlimited by default. A long wait is normal and is shown as a live clock; only the configured budget ends it. See "Waiting policy" in the README.

### Project creation

- `/project` → `＋ 새 프로젝트 만들기` used to close the picker and print `/project new <이름>`: creating a project meant reading a usage line and retyping the command. It now opens a one-line text input (Enter creates, Esc cancels, empty names are refused) and creates `<current project>/<name>` with `.easycode/` inside.
- The create row was only shown when no project was registered, which made it disappear exactly when someone wanted a second project. It is now always the last row.
- Switching projects changed the header only. The agent's workspace, tool registry and checkpoint directory stayed on the folder it started in, so the agent could write into the project the user thought they had left. `Engine.SetWorkspace` now moves all three; a failed move is reported instead of the old "restart to apply" note.
- The name input validates characters, refuses duplicates, and rejects traversal (`../escape`) before anything is created.

### Fixed while testing on a real device

- The header could show one model while requests went out for another: the engine only learned about a model when it changed, never for the value the TUI had already resolved from config, flag or catalog. The first resolved value is now pushed at startup and every later change funnels through one helper. The old model in this case had been retired, so every task failed with HTTP 410.
- A greeting spent the whole 20-round budget on `search_files`: the system prompt described only coding work and never said to answer a question directly.
- The agent read its own `.easycode/sessions/<hash>.json`, which holds the entire message history including tool arguments, and the transcript filled with raw JSON. Tools now refuse the state directory.
- The activity feed printed the first line of a tool's output, so `read_file` showed the file body. Each tool now summarises itself from its arguments (path, query).
- `run_checks` refused by a permission was recorded as `verification=failed`, so the completion gate demanded a check that could never run and the task burned every remaining round. A refusal is now `unavailable`.
- Naming from ids mangled real entries: `kimi-k3.1` lost its version dot, `starcoder2` and `reason2` were upper-cased into `STARCODER2`/`REASON2`, and `super-vl` read as `Super Vl`. Size and attention suffixes (`550B`, `A55B`) stay upper-case; words with a trailing version keep their casing.
- A dropped model was replaced by whatever sorted first, which handed a code-completion model to a normal chat session. Selection now scores candidates on shared name tokens, general-purpose use, and size.

### Fixed during this work

- Korean text overflowed every row because wrapping and truncation counted runes, not display cells. Both now use `go-runewidth`.
- The panel scrolled by entry but rendered two rows per entry, so entries near the end were unreachable. The window now counts rows.
- `Ctrl+C` while an approval dialog was open left the agent goroutine blocked forever. It now denies and cancels.
- Starting a task with a leftover interrupted checkpoint dead-ended on "session already contains an unfinished task". The old task is now archived and the new one proceeds.
- The session state directory was nested as `.easycode/sessions/sessions`; `SessionsDir` and the agent's own `sessions` suffix are now distinguished.
- Settings for a newly created project rendered an empty model name; the previous choice now carries over.
- Terminal sizes below 80x24 were silently laid out for 80x24, overflowing small phone windows. The real size is now used, down to 30x10.
- The help screen truncated the command list and dropped the shortcut list entirely.
- Running a command by pressing Enter on a completion left the text in the input box, so the next command was concatenated onto it (`/undo` then `/redo` became `/undo /redo`) and ran the wrong thing.

## 2026-11-23 — Alpha0.1 reliability milestone

### Implemented

- Added versioned checkpoints that persist the complete NIM conversation, including assistant tool calls and tool results.
- Added interactive `/resume` and `/status` commands, plus the one-shot `--resume` flag.
- Resume validates that the saved task belongs to the current workspace and refuses to restart a completed task.
- Pending tool calls are recovered on resume; already persisted tool results are not executed again.
- A resumed task receives another bounded execution window instead of immediately hitting the previous round limit; `--max-rounds` configures each invocation (1–200).
- Added NIM retry handling for HTTP 429, 502, 503, and 504 responses, honoring short Retry-After values without retrying ahead of long server delays and using bounded exponential fallback delays.
- Made workspace writes atomic, preserved existing file permissions, and limited individual writes to 4 MiB.
- Added per-command verification timeouts and output caps, and filtered sensitive environment variables from test/build subprocesses.
- Added five-minute timeouts and 1 MiB output limits to each fixed Go verification command.
- Filtered project-check environment variables so NIM API credentials and model settings are not inherited by test/build processes.
- Added regression tests for checkpoint serialization, resume workspace isolation, retry behavior, output limits, secret filtering, atomic workspace writes, project discovery, source search, and overwrite permissions.
- Added project inspection and bounded source search, plus syntax-only checks for Python and JavaScript.
- Added bounded line-range reads for inspecting large files without loading entire files into model context.
- Added isolated named sessions, session status/help commands, and protection against replacing unfinished tasks.
- Added context compaction that preserves the original task and avoids cutting through pending tool-call turns.
- Added verification-state tracking: edits must be checked or explicitly reported as uncheckable before task completion.
- Added a Termux installer, Makefile targets, secret/binary ignore rules, and a local `--doctor` diagnostic that does not contact NIM.
- Added explicit `--allow-overwrite` and `--allow-project-execution` permissions; Go tests/build are unavailable unless explicitly enabled.
- Existing files are backed up with owner-only permissions before allowed replacement; backups are kept per session and limited to 16 MiB per file.
- Added request/response size limits and a 15-minute overall NIM request timeout; sparse SSE tool-call indices are preserved.

### Verification state

- Regression tests were added but have **not** been executed in this environment.
- A local clone/build attempt could not reach GitHub because network name resolution was unavailable.
- The latest commit's GitHub combined status endpoint returned no status entries; this is not evidence of a passing CI run.
- No live NVIDIA NIM request has been made.
- Do not treat this milestone as build-verified until `go test -race ./...`, `go vet ./...`, and `go build ./...` complete successfully.

### Known limitations / next work

- Each named session stores one active task; session listing and deletion are not implemented yet.
- Filesystem path checks still cannot eliminate all TOCTOU races.
- Verification runs trusted-project Go tests/build code as the local user; environment filtering reduces credential exposure but is not an OS sandbox.
- File replacement and project-code execution now require explicit CLI opt-ins; this is a permission gate, not an OS sandbox.
- Add deeper TypeScript/Java/Kotlin/Rust/C/C++/.NET checks and more NIM compatibility tests.
- Add session listing/deletion, richer terminal UX, and configurable per-session execution budgets.
