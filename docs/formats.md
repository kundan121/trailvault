# Session file formats

This is what trailvault reads, and what I know about each format. Neither
Claude Code nor Codex promises a stable on-disk format, so the readers ignore
fields they don't know, skip lines they can't parse, and keep a parser per
format version.

Every fixture under `testdata/sessions/` is hand-written synthetic data. None
of it is copied from a real `~/.claude` or `~/.codex` directory, because real
sessions contain private code and often secrets.

Where the information comes from:

- **Codex:** the Rust source in [openai/codex](https://github.com/openai/codex),
  read on 15 Dec 2026 (`codex-rs/history/src/lib.rs`, `rollout_payload.rs`,
  `codex-rs/rollout/src/`, `codex-rs/protocol/src/protocol.rs` and
  `models.rs`). The legacy format below is from older public examples and is
  not in the current source.
- **Claude Code:** there's no published schema. The fields below are the ones
  that show up consistently in Claude Code's JSONL and in the open-source
  viewers that read it. I haven't diffed every CLI version, so treat the
  version notes as "seen", not "complete".

I didn't generate fixtures by running the real CLIs. Both need an account and
a live model API, and stubbing the API well enough to get realistic output
would be its own project. Hand-written fixtures from the schema are enough to
drive the parsers, and a `doctor` command will flag files the parsers don't
recognise.

## Claude Code

### Where the files are

```
~/.claude/projects/<project-slug>/<session-id>.jsonl
~/.claude/projects/<project-slug>/agent-<agent-id>.jsonl   (sub-agents, some versions)
```

- `CLAUDE_CONFIG_DIR` moves `~/.claude` somewhere else.
- `<project-slug>` is the session's working directory with every character
  that isn't an ASCII letter or digit replaced by `-`:
  - `/home/dev/acme-api` becomes `-home-dev-acme-api`
  - `C:\Users\dev\acme-web` becomes `C--Users-dev-acme-web`

  The mapping is lossy (`/a/b-c` and `/a/b/c` both give `-a-b-c`), so the
  reader takes the real path from the `cwd` field inside the file, not from
  the directory name.
- `<session-id>` is a UUID and matches the `sessionId` field.
- Resuming a session (`claude --resume`) can start a new file with a new
  session id that carries the earlier messages. One logical conversation can
  therefore span several files.

### Lines

One JSON object per line, appended as the session runs. The `type` field
says what the line is.

| `type` | What it is |
|---|---|
| `user` | A user prompt, or tool results sent back to the model |
| `assistant` | One model response chunk: text, thinking or tool calls |
| `summary` | Session title: `summary` (text) and `leafUuid` (the message it summarises) |
| `system` | Notices from the CLI (hooks, compaction and so on) |
| `file-history-snapshot` | File backup bookkeeping for undo. Nothing to index |

Anything else gets ignored. The fixture
`e4f5a6b7-...a703.jsonl` has a made-up `some-future-line-type` to test that.

Fields on `user` and `assistant` lines:

| Field | Notes |
|---|---|
| `uuid`, `parentUuid` | Message tree. `parentUuid` is null for the first message |
| `sessionId` | Same as the file name |
| `timestamp` | RFC 3339, UTC, milliseconds, e.g. `2026-11-02T10:15:03.120Z` |
| `cwd` | Working directory, in the native form of the OS it ran on |
| `gitBranch` | May be empty |
| `version` | Claude Code CLI version, e.g. `1.0.98`, `2.0.14` |
| `isSidechain` | `true` for sub-agent (Task tool) messages |
| `agentId` | On sub-agent lines in `agent-*.jsonl` files |
| `userType` | `external` for normal use |
| `isMeta` | `true` for some synthetic user lines (e.g. the "Caveat: …" line before a slash command). Not set on every synthetic line; see Quirks |
| `message` | The API message. See below |
| `requestId` | On `assistant` lines |
| `toolUseResult` | On tool-result `user` lines. Structured tool output; shape depends on the tool and can be a plain string |

`message` on a `user` line:

- `{"role":"user","content":"plain text"}`, or
- `{"role":"user","content":[...blocks]}`, with blocks of type `text`
  (`text`) or `tool_result` (`tool_use_id`, `content`, optional `is_error`).
  A `tool_result`'s `content` is either a string or a list of `text` blocks.

`message` on an `assistant` line is an Anthropic Messages API response:
`id`, `model`, `role`, `content`, `stop_reason`, `usage`. Content block types:

- `text`: `text`
- `thinking`: `thinking`, `signature`
- `tool_use`: `id`, `name`, `input` (an object; `Read`, `Edit` and `Write`
  have `file_path`, `Bash` has `command`)

### Quirks

- **One response is split over several lines.** Lines that share
  `message.id` are parts of the same response (thinking on one line, text
  plus tool call on the next). Each line has its own `uuid`. The reader
  merges by `message.id` for display but indexes all the text. A user line
  between two chunks (which I haven't seen happen) would split the response
  into two messages. That's harmless.
- `usage` repeats on every chunk of a response, so don't sum it per line.
- Tool results come back as `user` lines. A `user` line whose content is
  only `tool_result` blocks isn't something the person typed.
- Slash commands come as several user lines: a "Caveat: …" line marked
  `isMeta`, then the `<command-name>…</command-name>` echo and a
  `<local-command-stdout>…</local-command-stdout>` line, which are **not**
  marked `isMeta`. The reader treats lines that start with that markup as
  context, whatever `isMeta` says.
- A missing or malformed `timestamp` doesn't drop the line. The message is
  kept with no time.
- Sub-agent transcripts sit in separate `agent-*.jsonl` files. Their
  `sessionId` is the parent's, so they get attached to the parent session.
- If the CLI dies mid-write, the last line can be cut off with no trailing
  newline.
- Files sync'd by other tools can pick up junk lines (merge markers, partial
  writes). The reader skips any line that isn't valid JSON and counts it.

## Codex CLI

### Where the files are

```
~/.codex/sessions/YYYY/MM/DD/rollout-YYYY-MM-DDThh-mm-ss-<thread-id>.jsonl
~/.codex/archived_sessions/rollout-...jsonl
```

- `CODEX_HOME` moves `~/.codex` somewhere else.
- The date directories and the file name timestamp use **local** time with no
  sub-seconds. Timestamps inside the file are UTC.
- `<thread-id>` is a UUID (v7 in recent versions). After a thread is forked or
  reverted the name can be `rollout-<ts>-<thread-id>_<rollout-id>.jsonl`.
- `archived_sessions/` is flat, with no date directories.
- The current source has hooks for compressed rollouts. I haven't checked
  what extension they use. v0.1 reads plain `.jsonl` only.

### Current format (wrapped lines)

Every line is

```json
{"timestamp":"2026-11-03T09:14:22.481Z","type":"<item type>","payload":{...}}
```

There's sometimes an `ordinal` field next to `timestamp`. The first line of a
file is always `session_meta`.

| `type` | `payload` |
|---|---|
| `session_meta` | `id`, `timestamp`, `cwd`, `originator` (e.g. `codex_cli_rs`), `cli_version`, `source` (`cli`, `vscode`, `exec`, `mcp`), `model_provider`, `git` (`commit_hash`, `branch`, `repository_url`). Newer versions add many optional fields; older ones have `instructions` |
| `turn_context` | Per-turn settings: `cwd`, `model` (e.g. `gpt-5-codex`), `approval_policy`, `sandbox_policy` or `permission_profile`, `effort`, `summary` |
| `response_item` | A model API item. Its own `type` is inside `payload` (see below) |
| `event_msg` | A UI event. Its own `type` is inside `payload` (see below) |
| `compacted` | Context compaction: `message` and optional `replacement_history` |

The current source has more item types (`dynamic_tools_updated`,
`inter_agent_communication`, `token_usage_record`, `world_state` and so on).
None of them hold conversation text, so the reader ignores them along with
anything else it doesn't know.

`response_item` payload types that matter:

| `payload.type` | Fields |
|---|---|
| `message` | `role` (`user`, `assistant`, `developer`), `content`: list of `input_text` / `output_text` (`text`) or `input_image` |
| `reasoning` | `summary`: list of `summary_text` (`text`); `encrypted_content` is opaque, so only the summary is readable |
| `function_call` | `name` (e.g. `shell`), `arguments` (**a JSON string**, not an object), `call_id` |
| `function_call_output` | `call_id`, `output`: a JSON string holding `output` and `metadata.exit_code` for the shell tool, plain text for some other tools, a list of content items in newer versions |
| `custom_tool_call` | `name` (e.g. `apply_patch`), `input` (string), `call_id` |
| `custom_tool_call_output` | `call_id`, `output` |
| `local_shell_call`, `web_search_call` | Older/other tool call shapes |

`event_msg` payload types that matter:

| `payload.type` | Fields |
|---|---|
| `user_message` | `message` (the prompt text), `images` |
| `agent_message` | `message` |
| `agent_reasoning` | `text` |
| `token_count` | `info.total_token_usage`, `info.last_token_usage`, `info.model_context_window`, `rate_limits` |
| `task_started` / `task_complete` | Turn boundaries; `task_complete` has `last_agent_message` |

### Quirks

- **Everything is said twice.** A prompt appears as a `response_item`
  `message` with role `user` *and* as an `event_msg` `user_message`. Same for
  assistant text (`agent_message`) and reasoning (`agent_reasoning`). The
  reader takes conversation text from `response_item` only and uses
  `event_msg` for metadata (token counts, turn boundaries).
- **Not every `user` message is the person.** The CLI injects
  `<environment_context>…</environment_context>` and, in some versions,
  `<user_instructions>…</user_instructions>` (AGENTS.md contents) as `user`
  messages. They're tagged as context, not prompts.
- `function_call.arguments` is JSON encoded inside a string, and so is
  `*_output.output` for the shell tool. Decode them a second time to get the
  shell command or exit code. If the output isn't JSON, use it as plain text.
- Files touched come from `apply_patch` inputs (`*** Update File: <path>`,
  `*** Add File:`, `*** Delete File:`). Newer versions send `apply_patch` as
  a `custom_tool_call`. Older ones run it through the shell tool as
  `{"command":["apply_patch","*** Begin Patch…"]}`.
- The date in the file name is local time, so it can differ from the UTC
  `session_meta` timestamp, even by a day. The reader never takes times from
  the file name.
- If the CLI is killed the last line can be cut off with no trailing newline.

### Legacy format (early 2025)

Older Codex builds wrote unwrapped lines. The first line is the meta object
on its own:

```json
{"id":"…","timestamp":"2025-05-07T17:24:21.123Z","instructions":null,"git":{…}}
```

The following lines are bare response items (`{"type":"message",…}`,
`{"type":"function_call",…}`) with no timestamp, plus
`{"record_type":"state"}` marker lines to skip. Message timestamps aren't
stored, so the reader uses the session start time for all of them.

How to tell them apart: the first line has `"type":"session_meta"` and a
`payload` in the current format, and a top-level `id` with no `type` in the
legacy one.

Earlier still, some builds wrote a single `rollout-*.json` (not `.jsonl`)
file. I haven't seen a sample I can trust, so v0.1 doesn't read those.

## Fixtures

| File | What it covers |
|---|---|
| `claude/projects/-home-dev-acme-api/7c1e4b2a-…4b01.jsonl` | Linux path; `summary` and `file-history-snapshot` lines; thinking, text and tool calls split across lines with the same `message.id`; Read and Edit tool calls with `toolUseResult` |
| `claude/projects/-home-dev-acme-api/e4f5a6b7-…a703.jsonl` | Schema drift and damage: unknown top-level field, unknown content block, unknown line type, blank line, a line with a malformed `timestamp` (kept), non-JSON line, truncated last line |
| `claude/projects/C--Users-dev-acme-web/b2d4f6a8-…3d02.jsonl` | Windows path; older CLI version; slash-command lines (`isMeta` caveat, command echo and stdout without it); failing `Bash` tool result (`is_error`); `Task` sub-agent call; `tool_result` content as a block list |
| `claude/projects/C--Users-dev-acme-web/agent-3f2a9c1d.jsonl` | Sub-agent transcript (`isSidechain`, `agentId`, parent's `sessionId`) |
| `codex/sessions/2026/11/03/rollout-…2a11.jsonl` | Current wrapped format: `session_meta` with git, `turn_context`, environment context message, duplicated `event_msg`s, reasoning, `shell` call and output, `apply_patch` custom tool call, `token_count`, `task_complete`, truncated last line |
| `codex/sessions/2025/05/07/rollout-…ae0e.jsonl` | Legacy unwrapped format with `record_type: state` lines |
| `codex/sessions/2026/11/10/rollout-…3f22.jsonl` | File name time (local, UTC+5:30) differs from the UTC meta time; `<user_instructions>` context; `apply_patch` run through `shell`; plain-text tool output; a line with an empty `timestamp` (kept) |

`internal/fixtures` has tests that check each fixture parses (except the
lines that are broken on purpose), that the file layout and ids match the
rules above, and that nothing in `testdata/` looks like a real credential.
