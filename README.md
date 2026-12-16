# trailvault

Search, read and sync your coding-agent sessions (Claude Code, Codex) from the terminal, on Linux, macOS and Windows.

![trailvault tui: searching sessions and reading one](docs/demo.gif)

Claude Code and Codex keep every session as JSONL files on the machine where it ran. I kept wanting to find "that session where I fixed the auth bug", copy a prompt out of an old session, or look at something I did on my other machine. trailvault indexes those files, gives you a fast search and a TUI over them, exports a session as Markdown, and syncs sessions between your own machines, encrypted, through a folder or a private git repo you already have.

It's one static binary. No server, no account, no telemetry.

## What it does

- `trailvault index` reads `~/.claude/projects/**` and `~/.codex/sessions/**` into a local SQLite full-text index. Re-indexing only reads files that changed.
- `trailvault search "auth bug" --agent codex --since 7d` searches every session. `--json` gives you something to pipe into `jq`.
- `trailvault tui` lets you search as you type (`agent:`, `project:`, `since:` filters), preview a session, read it full screen and export it.
- `trailvault show <id>` prints a session in the terminal.
- `trailvault export <id> --md` writes a session as Markdown, with secrets redacted by default.
- `trailvault sync init|push|pull|status` copies sessions between your machines. They're redacted first, then encrypted with [age](https://age-encryption.org), and go through a shared folder (Syncthing, Dropbox, OneDrive, a network share) or a private git repo. Sessions from other machines show up in search, show, export and the TUI.

What it doesn't do: it doesn't write synced sessions back into `~/.claude` or `~/.codex`, so you can't `claude --resume` a session from another machine. You can find it, read it and export it. It also doesn't talk to any agent or API.

## Install

Grab an archive for your OS and arch from the releases page, check it against `checksums.txt`, and put `trailvault` on your PATH. On Windows there's a Scoop manifest attached to each release. With Go 1.23+:

```
go install github.com/kundan121/trailvault/cmd/trailvault@latest
```

Details: [docs/install.md](docs/install.md).

## Quick start

```
trailvault index
trailvault search "jwt expiry"
trailvault tui
trailvault export 7c1e4b2a --md > session.md
```

IDs can be shortened to any unique prefix. `trailvault <command> -h` lists each command's flags.

## Sync between machines

On the first machine:

```
trailvault sync init --folder ~/Sync          # or: --git git@github.com:me/my-sessions.git
trailvault sync push
```

`init` makes a key file, `identity.txt`, in the trailvault home directory. Copy it to your other machines privately (USB stick, password manager, `scp`), never through the shared folder. Then on each other machine:

```
trailvault sync init --folder ~/Sync --identity /path/to/identity.txt
trailvault sync pull
```

Paths from another OS can be mapped when you set up a machine, e.g. `trailvault sync init ... --remap /home/me/code=C:\Users\me\code`, and every pull applies the mapping. You can use a passphrase instead of a key file. Each machine only ever adds new files to the folder or repo, so two machines pushing at once can't overwrite each other.

Full guide, including what an observer can and can't see: [docs/sync.md](docs/sync.md).

## Privacy

- Everything stays local unless you set up sync. There's no telemetry and no network access, except the `git` commands the git backend runs.
- The index lives in your OS cache dir (or `$TRAILVAULT_DB`). The sync config, key and pulled sessions live in the trailvault home dir (`~/.config/trailvault`, `%AppData%\trailvault`, `~/Library/Application Support/trailvault`, or `$TRAILVAULT_HOME`). [docs/sync.md](docs/sync.md) lists every file.
- Before a session is synced or exported, it's run through a pattern-based redactor: 21 known token formats (API keys for Anthropic, OpenAI, GitHub, AWS, Slack, Stripe and others), JWTs, private keys, passwords in URLs, `password = ...` style assignments, and long random-looking strings. Sync then encrypts the redacted copy. Redaction happens first, so even if the key leaks, the secrets it caught were never in the folder.
- The redactor will miss secrets that have no recognisable shape. Treat the sync folder and exports as sensitive anyway. What it catches and misses, and how I measured that: [docs/redaction.md](docs/redaction.md).
- In the shared folder or repo, someone without your key can see how many machines you have, when each one pushed, and roughly how much. Not the content, project names or machine names.

## How it compares

There are a lot of tools in this space, and some of them do things trailvault doesn't. The table below is from each project's README as of December 2026. If I've got something wrong, please open an issue.

| | runs on | agents | search | sync | resume on another machine |
|---|---|---|---|---|---|
| **trailvault** | Linux, macOS, Windows; terminal, works over SSH | Claude Code, Codex | full-text index, TUI, `--json` | folder or git; redacted, then age-encrypted | no (read, search, export) |
| [jazzyalex/agent-sessions](https://github.com/jazzyalex/agent-sessions) | macOS 14+ app | Codex, Claude Code, Cursor and many more | yes, plus quota and cost tracking | no, it's local to the Mac | resumes locally in your terminal |
| [latark/sessync](https://github.com/latark/sessync) | macOS | Claude Code | `sessync find` | S3, R2, B2 or any rclone remote; encrypted on the Mac | yes, with `claude -r` |
| [echojfree/sessync](https://github.com/echojfree/sessync) | Windows, macOS, Linux; Python 3.9+ and git | Claude Code, Codex, Antigravity | — | private git repo, path remapping | yes, with `--resume` |

If you're on a Mac and want a polished GUI with many agents, use agent-sessions. If you want to carry on a Claude Code conversation on another Mac, latark/sessync does that. If you want to resume sessions across Windows, Linux and macOS and don't need search, echojfree/sessync does that through git. trailvault is for people who live in a terminal on more than one OS and want one search across all their machines, with secrets stripped before anything leaves the laptop.

## Status and testing

This is v0.1. The session formats aren't documented by Anthropic or OpenAI. My notes on what I've seen are in [docs/formats.md](docs/formats.md), and the readers skip lines they can't parse instead of failing. If an update breaks something, please open an issue.

What's tested:

- Unit and golden tests run on Linux, Windows and macOS in CI. Every fixture is synthetic, written by hand. No real session data is used anywhere.
- Search on 10,000 generated sessions (210 MB index) averages under 100 ms for every query type I tried. The slowest query type, two common words, averages about 40 ms on an idle machine, and more under heavy CPU load. That was measured on Linux in Docker on one machine. I haven't measured on Windows or macOS.
- The redactor catches all 6,300 synthetic secrets in its corpus (21 rules), and the fallback rule catches 99.6% of its random tokens.
- Sync was tested with two Docker containers sharing a folder and through a bare git repo. The tests check that the second machine finds the first one's session, the fake token is redacted, and no plaintext is in the folder.

Not tested yet: real Syncthing, Dropbox or OneDrive in between, a hosted git server (GitHub over SSH or HTTPS), or the TUI driven by hand in Windows and macOS terminals.

## License

MIT. See [LICENSE](LICENSE).
