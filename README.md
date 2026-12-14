# agenttrail

Search, read and sync your coding-agent sessions (Claude Code, Codex) from the terminal, on Linux, macOS and Windows.

Work in progress. Nothing here is usable yet.

What I'm building:

- `agenttrail index` / `search`: full-text search over every local session, with `--json` for scripts
- `agenttrail tui`: browse, filter and preview sessions
- `agenttrail export <id> --md`: Markdown export, with secrets redacted by default
- `agenttrail sync push|pull`: end-to-end encrypted sync between your own machines, through a folder or a private git repo you already have

It's local-first. No telemetry. Sync is opt-in, and secrets are redacted before anything is encrypted and leaves the machine.

## License

MIT
