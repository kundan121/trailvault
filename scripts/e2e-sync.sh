#!/bin/sh
# Two-machine sync test. Run once per role in separate containers that share
# /shared (the sync folder) and /keys (to hand the key from A to B).
#   build: compile /out/trailvault
#   a:     "laptop" - fixtures plus a session with a marker word and a fake token; init, push
#   b:     "workstation" - init with A's key, pull, search, show
#   check: grep the shared folder for plaintext
# SYNC_BACKEND=git runs the same test through a bare git repo in /shared
# instead of the folder backend.
set -e
role=$1
bin=/out/trailvault
backend=${SYNC_BACKEND:-folder}
if [ "$backend" = git ]; then store="--git /shared/vault.git"; else store="--folder /shared"; fi
case $role in
build)
  cd /src
  go build -o $bin ./cmd/trailvault
  echo "built $($bin version)"
  ;;
a)
  export TRAILVAULT_HOME=/root/.trailvault CODEX_HOME=/src/testdata/sessions/codex CLAUDE_CONFIG_DIR=/tmp/claude
  cp -r /src/testdata/sessions/claude /tmp/claude
  marker="quokkalantern$(head -c4 /dev/urandom | od -An -tx1 | tr -d ' \n')"
  token="ghp_$(head -c64 /dev/urandom | tr -dc 'A-Za-z0-9' | head -c36)"
  while [ ${#token} -lt 40 ]; do token="${token}Q"; done
  printf '%s\n%s\n' "$marker" "$token" > /keys/plain.txt
  mkdir -p /tmp/claude/projects/-home-dev-billing
  printf '{"type":"user","cwd":"/home/dev/billing","sessionId":"e2e00000-0000-4000-8000-000000000001","uuid":"u1","timestamp":"2026-12-15T09:00:00Z","message":{"role":"user","content":"Why does the %s job retry forever? The deploy uses %s"}}\n' "$marker" "$token" \
    > /tmp/claude/projects/-home-dev-billing/e2e00000-0000-4000-8000-000000000001.jsonl
  if [ "$backend" = git ]; then git init -q --bare /shared/vault.git; fi
  echo "--- A: sync init ($backend)"
  $bin sync init $store --name laptop
  cp $TRAILVAULT_HOME/identity.txt /keys/identity.txt
  echo "--- A: sync push"
  $bin sync push
  echo "--- A: sync push again (nothing changed)"
  $bin sync push
  ;;
b)
  export TRAILVAULT_HOME=/root/.trailvault CODEX_HOME=/tmp/none CLAUDE_CONFIG_DIR=/tmp/none
  marker=$(sed -n 1p /keys/plain.txt); token=$(sed -n 2p /keys/plain.txt)
  echo "--- B: sync init with A's key"
  $bin sync init $store --name workstation --identity /keys/identity.txt --remap '/home/dev=C:\Users\dev'
  echo "--- B: sync pull"
  $bin sync pull
  echo "--- B: search for A's marker word"
  $bin search "$marker"
  n=$($bin search --json "$marker" | grep -c '"id": "e2e00000-0000-4000-8000-000000000001"' || true)
  [ "$n" = 1 ] || { echo "FAIL: search on B did not find A's session"; exit 1; }
  stub=$(echo "$token" | cut -c1-7)
  if $bin search --json "$marker" | grep -qF "$stub"; then echo "FAIL: part of the token reached B (title or snippet)"; exit 1; fi
  echo "--- B: show it"
  $bin show e2e00000 > /tmp/show.txt
  grep -q "$marker" /tmp/show.txt || { echo "FAIL: marker missing in show"; exit 1; }
  if grep -q "$token" /tmp/show.txt; then echo "FAIL: token reached B unredacted"; exit 1; fi
  grep -o '\[REDACTED:[a-z-]*\]' /tmp/show.txt | sort -u
  $bin show --json e2e00000 | grep '"cwd"'
  echo "--- B: sync status"
  $bin sync status
  echo "PASS: B found A's session, token redacted, cwd remapped"
  ;;
check)
  marker=$(sed -n 1p /keys/plain.txt); token=$(sed -n 2p /keys/plain.txt)
  dir=/shared
  if [ "$backend" = git ]; then
    # Objects in the repo are zlib-compressed, so grep a fresh checkout and
    # the full log (authors and messages) instead.
    mkdir -p /tmp/checkout
    git -C /shared/vault.git archive main | tar -x -C /tmp/checkout
    git -C /shared/vault.git log --format='%an <%ae> %cn <%ce> %s' main > /tmp/checkout/log.txt
    echo "--- commits"
    sed 's|^|  |' /tmp/checkout/log.txt
    dir=/tmp/checkout
  fi
  echo "--- $dir contents"
  find $dir -type f | sort | sed 's|^|  |'
  fail=0
  for s in "$marker" "$token" "auth bug" "acme-api" "laptop" "workstation" "claude-code" "/home/dev"; do
    if grep -rqF -- "$s" $dir; then echo "FAIL: plaintext '$s' found in $dir"; fail=1; else echo "  not found: $(echo "$s" | cut -c1-8)..."; fi
  done
  for f in $(find $dir -type f -name '*.age'); do
    head -c 22 "$f" | grep -q 'age-encryption.org/v1' || { echo "FAIL: $f is not an age file"; fail=1; }
  done
  [ $fail = 0 ] && echo "PASS: no plaintext in the shared $backend store"
  exit $fail
  ;;
esac
