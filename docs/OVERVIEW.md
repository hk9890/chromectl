# Overview

## Start here

Every structural choice follows from one constraint: only the extension can
open a connection to a native messaging host, so the CLI talks to the host
Chrome already started, never to Chrome
([decision 0001](decisions/0001-the-cli-reaches-chrome-only-through-a-native-messaging-host.md)).

```
chromectl tab list ──unix socket──▶ chromectl host ◀──stdin/stdout──▶ extension ──▶ chrome.tabs, chrome.tabGroups
                    $XDG_RUNTIME_DIR/chromectl/       native messaging
                    one socket per host
```

Every profile that loads the extension starts its own host.

## Layout

Each Go package states what it does in its package comment.

| Path | Holds |
|---|---|
| `embed.go` | The extension, embedded into the binary. |
| `cmd/chromectl/` | The CLI, the `install` and `version` commands, and the `host` entry. |
| `internal/proto/` | The message shape both protocols carry. |
| `internal/native/` | Chrome's framing. |
| `internal/hostd/` | The host. |
| `internal/client/` | The CLI's side of the sockets. |
| `internal/build/` | The version the build stamps in. |
| `extension/` | The MV3 extension. |
| `scripts/fakechrome.py` | A scripted Chrome on the host's pipes, for `mise run drive`. |
| `scripts/release-notes` | The `CHANGELOG.md` section of one version, as the release text. |

## Wire format

The fields are in `internal/proto/proto.go`; the extension reads them by the
same JSON names.

## Finding things

```bash
rg -n 'async "?[\w-]+"?\(' extension/background.js    # every command the extension implements
rg -n 'case (act == )?"' cmd/chromectl/main.go        # every CLI subcommand
rg -n 'json:"' internal/proto/proto.go                # every field on the wire
```

## Outside this repository

- Native messaging: <https://developer.chrome.com/docs/extensions/develop/concepts/native-messaging>
- Service worker lifetime: <https://developer.chrome.com/docs/extensions/develop/concepts/service-workers/lifecycle>
- A caller execs the binary and reads its output; it never imports the
  packages, as from a command target of revier
  (<https://github.com/hk9890/revier>).
- wctl (<https://github.com/carlo9890/gnome-window-control>) owns window
  management
  ([decision 0013](decisions/0013-chromectl-manages-no-window-beyond-the-focus-a-raised-tab-needs.md)).
