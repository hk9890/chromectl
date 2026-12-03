# Testing

## Layers

| Layer | Needs | Location | Command |
|---|---|---|---|
| Go tests | nothing | `*_test.go` next to the source | `mise run test` |
| The built binary on real pipes | Python 3 | `scripts/fakechrome.py` | `mise run drive` |
| Real Chrome | the user's browser and display | none automated | by hand, [RUNNING.md](RUNNING.md) |

The fake extension in `internal/hostd/hostd_test.go` plays Chrome's side of the pipe: it reads
framed requests and answers with the same `seq`. It is the pattern for any new
command: one test per command, asserting what the extension received and what
the client got back. It answers `identify` first; the host opens no socket
before.

Give a test that starts a host a directory from `os.MkdirTemp("", "cc")`, not
`t.TempDir()`: a host's socket name is long, and a Unix socket path holds 108
bytes.

Start every test that calls `install` with `isolate(t)` from
`cmd/chromectl/install_test.go`. It points `HOME` and the XDG directories at temporary directories, so the test
cannot overwrite the manifest of the user's real Chrome.

## Gate

`mise run quality` is the bar for "green"; a plain `go test` is not. Its steps
are the `depends` of `[tasks.quality]` in `.mise.toml`.

CI runs the same checks on every push in `.github/workflows/ci.yml`, plus
`mise run vuln`, which needs the network, and `mise run drive`.

`mise run drive` passes with exit code 0, and `PASS` is the last line the
script prints. On a failure the exit code is 1; the `$ chromectl ...` line
above `FAIL:` is the call that failed, with its result.

For a race run outside the gate, use `mise run test:race`, or put
`CGO_ENABLED=1` directly in front of `go test -race`: `.mise.toml` sets
`CGO_ENABLED=0`, and the race detector needs cgo.

## Before reporting a change as green

- `mise run quality` passes.
- `mise run drive` passes when the change touched a Go file, `go.mod`,
  `.mise.toml` or `scripts/fakechrome.py`; it is the only layer that runs the
  real binary.
- A change to `extension/background.js` has been loaded into a real Chrome and
  `chromectl tab list` answered, or the report says it was not. The Go tests
  check only the command names and `HOST` in it; they run none of it.
- A command the change adds or alters in `extension/background.js` has run
  once against that Chrome, on tabs the user confirmed, through each branch it
  has, or the report says which did not; `tab list` answering does not reach it.
