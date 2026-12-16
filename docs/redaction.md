# Redaction

`export` (and later `sync`) runs every piece of session text through
`internal/redact` before it leaves the machine. Secrets become
`[REDACTED:<rule>]`. For `name = value` style matches the name is kept so
the text still reads.

It's pattern based and catches the following.

- Known token formats: Anthropic, OpenAI, GitHub, GitLab, AWS access keys and
  secret keys, Slack tokens and webhooks, Discord webhooks, Stripe, Google API
  keys, npm, Hugging Face, PyPI, SendGrid, DigitalOcean, JWTs, PEM private
  keys, passwords in URLs, `Authorization: Bearer` headers.
- `name = value` assignments where the name says secret (`password`,
  `api_key`, `client_secret`, …). The value has to look like a literal, not
  code: `cfg.Password`, `os.Getenv("X")`, `$VAR` and hex constants are left
  alone.
- A fallback for long random-looking tokens with no known prefix (32+
  characters mixing upper case, lower case and digits). Hashes, UUIDs, paths,
  `sha512-…`/`h1:…` checksums and word-like identifiers are skipped.

It will miss a secret with no recognisable shape. Treat it as a safety net.

## Known gaps

- An unquoted letters-only value reads as code (`cfg.Password`), so
  `DB_PASSWORD = correcthorsebattery` with spaces, or YAML
  `client_secret: correcthorsebattery`, is left alone. Only a whole
  `NAME=value` line counts as a literal.
- A letters-only value with colons (`api_key: abc:defghijk`) is skipped,
  like `group:password:GID` lines.
- A bare number (`pin: 12345678`) counts only in quotes or on a `.env` line.
- In a quoted value, only the part up to the first punctuation is replaced:
  `"Sup3rS3cret;x9"` keeps `;x9`.
- A secret in a URL path is only caught for Slack and Discord webhooks.
- A password that looks exactly like a shell variable (`$NAME`) is not caught.
- The fallback skips hex, paths, hash-prefixed values and word-like
  identifiers, so it misses some real tokens.

## How it's measured

`internal/redact/corpus_test.go`:

- **Fake-secret corpus:** 300 generated secrets per known-format rule (21
  rules), each placed in one of 10 contexts (`.env` line, JSON, YAML, shell
  export, curl header, code literal, log line, Markdown table, …). The test
  requires every one to be caught. The secrets are built from a seeded random
  source at run time, so the repo holds no secret-shaped strings.
- **Fallback recall:** 5000 uniformly random base62 tokens of 32 to 64
  characters. The test requires at least 95%.
- **Normal text:** `testdata/normal.txt` is everyday agent output: git and
  test logs, lockfile integrity hashes, go.sum lines, Docker digests, UUIDs,
  stack traces, YAML and code that mention passwords and tokens without
  holding one. Nothing in it may be redacted.
- **False-positive rate:** an opt-in test that runs over a directory. I run
  it on the Go standard library source inside the Go image (non-test files
  only, `testdata` skipped):

  ```sh
  docker run --rm -v "$PWD":/src -w /src golang:1.25-bookworm sh -c \
    'AGENTTRAIL_FP_DIR=$(go env GOROOT)/src go test -run FalsePositiveRate -v ./internal/redact/'
  ```

## Results

These are from 15 Dec 2026, Go 1.25 image. I ran them again on 16 Dec after the review fixes and got the same numbers:

| Check | Result |
|---|---|
| Fake-secret corpus | 6300 / 6300 caught (100%) |
| Fallback recall on random tokens | 4982 / 5000 (99.6%) |
| `testdata/normal.txt` (92 lines) | 0 hits |
| Go std library, 5220 files, 2.16M lines, 70.5 MB | 59 hits (0.84 per MB) |

I read all 59 standard-library hits by hand. 42 are actual key material
that sits in non-test files: PEM private-key bodies in
`crypto/x509/x509_test_import.go` and `net/http/internal/testcert`,
signed-note example keys in x/mod, and an origin-trial token. Redacting
those in a session is what I'd want. The other 17 are false positives: 13
base64 lines of a public test certificate, 3 lines of minified JavaScript,
and one long Go identifier. That works out to about 0.24 false positives
per MB of source code.

Go source isn't the same as agent sessions, which also hold prose, logs and
other languages. I'll extend the normal-text sample as I find false
positives in practice.
