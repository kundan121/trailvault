# Sync

`trailvault sync` copies your sessions between machines through storage you
already have. There are two backends:

- **folder**: a folder your machines already share (Syncthing, Dropbox,
  OneDrive, iCloud Drive, a network share). trailvault doesn't talk to the
  network at all here. Getting the folder from one machine to the other is the
  sync tool's job.
- **git**: a private git repo (GitHub, GitLab, your own server). trailvault
  runs your `git`, so your SSH keys and credential helpers apply as usual.

trailvault doesn't run a server. S3 may come later.

## Setup

On the first machine:

```
trailvault sync init --folder ~/Sync
trailvault sync push
```

`init` makes a key, `identity.txt`, in the trailvault home directory (see
below). Copy that file to each other machine by some private route (USB stick,
password manager, `scp`), not through the shared folder. Then on each other machine:

```
trailvault sync init --folder ~/Sync --identity /path/to/identity.txt
trailvault sync pull
trailvault search "auth bug"
```

`pull` imports what the other machines pushed and updates the search index, so
their sessions show up in `search`, `show`, `export` and `tui`.

Run `push` and `pull` whenever you like, by hand or from cron or Task
Scheduler. Both are safe to run at any time and on several machines at once.

### Through a git repo

Make an empty private repo first, then use `--git` instead of `--folder`:

```
trailvault sync init --git git@github.com:me/my-sessions.git
trailvault sync init --git git@github.com:me/my-sessions.git --identity /path/to/identity.txt   # other machines
```

`--branch` picks the branch (default `main`). If the repo already has
branches but not that one, `init` warns, since a mistyped branch would
quietly keep this machine apart from the others. Any URL `git clone` takes works,
including a path to a bare repo on a mounted drive. `init` fetches once to
check the repo can be reached and saves nothing if it can't. Don't put a
token in the URL: use SSH or a credential helper. (If you do, trailvault hides
it when it prints the URL, but it still ends up in `sync.json` and the working
copy's git config.) `git` has to be on your PATH.

### Passphrase instead of a key file

```
trailvault sync init --folder ~/Sync --passphrase
```

Use the same passphrase on every machine. trailvault reads it from
`$TRAILVAULT_PASSPHRASE`, or asks for it if that isn't set. It must be at
least 12 characters. A key file is stronger and faster: with a passphrase,
each bundle costs about a second of scrypt work to encrypt or decrypt.

### Path remapping

A session from `/home/me/code/api` on Linux points nowhere on a Windows
laptop. Tell the Windows machine how paths map:

```
trailvault sync init --folder D:\Sync --identity identity.txt --remap /home/me/code=C:\Users\me\code
```

`--remap FROM=TO` can be given more than once. The longest matching `FROM`
wins. Separators are converted to the style of `TO`. Windows-style paths match
case-insensitively. Remapping applies to the session's working directory and
to the files it touched. It happens on `pull`, so each machine keeps its own
rules. To change the rules later, edit `remap` in `sync.json` and pull again
into a fresh `synced` directory (see "Starting over" below).

## What is stored where

**On each machine**, in the trailvault home directory (`$TRAILVAULT_HOME`, or
`trailvault` under the OS config dir: `~/.config/trailvault`,
`%AppData%\trailvault`, `~/Library/Application Support/trailvault`):

| file | what |
|---|---|
| `sync.json` | the folder or git repo and branch, this machine's random id and name, key type, remap rules |
| `identity.txt` | the age key (mode 0600). Anyone with it can read your synced sessions. |
| `push-state.json` | size, mtime and a hash for each session file already pushed |
| `synced/<machine-id>/…` | sessions pulled from other machines, as JSON (already redacted by the machine that pushed them) |
| `synced/pulled.json` | which bundles have been imported |
| `git-store/` | git backend only: the working copy of your repo |

**In the shared folder or repo**, under `trailvault-sync/v1/`:

```
trailvault-sync/v1/<machine-id>/<timestamp>-<random>.age
```

Each `.age` file is a bundle: gzip-compressed JSON of the sessions that were
new or changed at that push, encrypted with [age](https://age-encryption.org).
The machine id is 16 random hex characters chosen at `init`. The machine's
name only appears inside the encrypted bundles. What someone with the folder
but without your key can see: how many machines you have, when each one
pushed, and roughly how much. In a git repo the commits show the same: every
commit is by `trailvault <trailvault@localhost>` with the message
`trailvault: add bundles`, so your name, email and host name aren't in them.

## How a push works

1. Find this machine's Claude Code and Codex session files. Sessions pulled
   from other machines are never pushed on.
2. Skip files whose size and mtime haven't changed since the last push. A file
   that changed is parsed again and skipped if the parsed session is the same.
3. Redact each session with the same rules as `export`
   ([docs/redaction.md](redaction.md)). The local file path is dropped.
4. Compress, encrypt and write a new bundle, about 16 MB of session JSON at
   most per bundle. The bundle goes to a temp file first and is renamed into
   place, so a sync tool never copies half a bundle.
5. git backend only: commit the new bundles in the working copy and push. If
   another machine pushed first, rebase onto its commits and push again (up
   to 5 times). Machines only add files in their own directory, so the rebase
   can't conflict. If the push fails (offline, auth), the bundles stay
   committed locally, `push` says so and exits 1, and the next `push` sends
   them, even if nothing new has changed.

`pull` on the git backend fetches and rebases first, then reads the working
copy. `status` only reads the working copy, so its counts are as of the last
push or pull.

Redaction happens before encryption. Even if the key leaks, the secrets the
redactor catches were never in the folder. Redaction is pattern-based and
won't catch everything, so treat the folder as sensitive anyway.

## Never overwriting

Each machine writes only to its own `<machine-id>/` directory, and only new
files. Nothing in the shared folder is ever changed or deleted by trailvault.
A session that changes is sent again in a new bundle, and `pull` keeps the
newest copy. Sync tools don't keep order, so a newer bundle can arrive before
an older one. `pull` remembers which bundle each session came from and never
replaces a copy with one from an older bundle. Bundle order comes from the
pushing machine's clock. If that clock jumps backwards (NTP fixing a fast
clock), its next bundle sorts as older and other machines keep the previous
copy until a later push, once the clock has caught up.

Two machines can push at the same moment without conflict. Files a sync tool
creates on conflict (`… (conflicted copy).age`) are ignored. With git,
trailvault never force-pushes and never rewrites a commit that is already on
the remote; only this machine's unpushed commits get rebased.

A bundle that can't be read is skipped, and `pull` imports everything else.
That covers a machine set up with another key, a file that is still half
synced, or junk that happens to have a bundle name. `pull` lists the skipped
bundles, exits with status 1 and tries them again next time. Each bundle
also records which machine wrote it, and `pull` checks that against the
directory it sits in. That check catches mistakes, such as a file copied into
the wrong place. It doesn't protect against anyone who has the key, because
they can write any machine id into a bundle.

The folder only grows. If it gets too big, you can remove a machine's old
bundles by hand. Do that only after every machine has pulled them.

## Starting over

- To pull everything again (say, after changing remap rules), move the
  `synced` directory away and run `pull`.
- To push everything again, move `push-state.json` away and run `push`. It
  writes fresh bundles, and nothing old is touched.

## Tested

- `internal/sync`: key and passphrase round-trips and wrong-key errors, remap
  rules, the folder never replacing a bundle, junk file names ignored, and
  push/pull between two simulated machines. Those tests also check that only
  new bundles are written, that old bundles stay byte-for-byte the same, that
  the fake token is redacted, and that no plaintext is in the folder.
- `internal/sync` git backend, against a local bare repo: push/pull both
  ways, no plaintext in a fresh checkout, commit author and message are the
  fixed ones, a push with nothing new makes no commit, two machines pushing
  without pulling first (the second is rebased and sent, the first machine's
  commit stays an ancestor), and a push to an unreachable repo keeping its
  bundle and sending it on the next push.
- `cmd/trailvault`: `sync init/push/pull/status` end to end with both
  backends, `init --git` refusing an unreachable repo, and search and show on
  pulled sessions.
- Two Docker containers sharing a folder, with
  [scripts/e2e-sync.sh](../scripts/e2e-sync.sh). `laptop` pushes the fixtures
  plus a session holding a marker word and a fake token. `workstation` pulls,
  searches for the marker and shows the session. A third container greps the
  folder for plaintext. To run it from the repo root (Linux or macOS shell;
  `shared`, `keys` and `out` are fresh empty directories):

  ```
  run() { docker run --rm -v "$PWD:/src:ro" -v "$PWD/scripts:/scripts:ro" -v "$OUT:/out" -v "$KEYS:/keys" "$@"; }
  run golang:1.23 sh /scripts/e2e-sync.sh build
  run --hostname laptop -v "$SHARED:/shared" golang:1.23 sh /scripts/e2e-sync.sh a
  run --hostname workstation -v "$SHARED:/shared" golang:1.23 sh /scripts/e2e-sync.sh b
  run -v "$SHARED:/shared:ro" golang:1.23 sh /scripts/e2e-sync.sh check
  ```

  Add `-e SYNC_BACKEND=git` to each `run` to do the same through a bare repo
  in the shared directory. The check then greps a `git archive` of the repo
  and the full commit log.

Not tested yet: real Syncthing, Dropbox or OneDrive in between (the tests use
a plain shared directory), a hosted git server such as GitHub over SSH or
HTTPS (the tests use local bare repos), and Windows or macOS by hand (CI runs
the unit tests there, git ones included).
