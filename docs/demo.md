# Demo GIF

`docs/demo.gif` is recorded from `docs/demo.tape` with [VHS](https://github.com/charmbracelet/vhs).
It only uses the synthetic sessions in `testdata/sessions`, never real ones.

To re-record it (Docker only, nothing installed locally):

```sh
docker run --rm -v "$PWD":/src -w /src -e CGO_ENABLED=0 golang:1.25-bookworm \
  go build -o dist/demo/trailvault ./cmd/trailvault
docker run --rm -v "$PWD":/vhs -w /vhs ghcr.io/charmbracelet/vhs docs/demo.tape
```

The current GIF was made with VHS v2.0.0 from the `trailvault` binary at the
v0.1 README change. The README shows it.
