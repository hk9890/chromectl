# Coding

```bash
mise run build      # ./bin/chromectl
mise run fmt
```

## Two files must agree

`internal/proto/proto.go` and `extension/background.js` are the two ends of
one wire. A field renamed on one side is a silent failure on the other: the
extension acts on `undefined`. A command renamed on one side shows as exit 5,
an extension to install and reload, with `it answered: unknown command <cmd>`
in the message
([decision 0012](decisions/0012-the-cli-reads-an-unknown-command-as-an-extension-to-reload.md)).
Change them in the same commit, and add the case to
`internal/hostd/hostd_test.go`. `proto.HostName` and `HOST` in
`background.js` are one name too. `embed_test.go` checks that Go sets `Cmd`
only to a `Cmd` constant of `internal/proto`, that each is a key of
`commands`, and the host name; it sees no field.

## The host owns stdout

In `chromectl host`, stdout is Chrome's pipe. One stray byte there desyncs the
framing and Chrome drops the host. Log to stderr, via `log`, and nothing else.
`native.Write` is the only writer.

## Adding a command

1. Add the async function to `commands` in `extension/background.js`.
2. Add its name as a `Cmd` constant in `internal/proto/proto.go`, and the
   fields it reads to `proto.Request`, flat, with the JSON name the extension
   reads.
3. Add the action to the `actions` map and a `case act ==` to the object's
   function (`tab` or `group`) in `cmd/chromectl/main.go`, and its handler to
   `cmd/chromectl/tabs.go`, its line to `usage` in `main.go`, and its line to
   the command list in `README.md`. Read a tab or window id with `parseID`,
   and route the call to the host it names with `hostFor`.
4. Add a case to `internal/hostd/hostd_test.go` with the fake extension.

Use only the permissions `extension/manifest.json` asks for. A command that
needs another is the user's call
([decision 0008](decisions/0008-the-extensions-permission-set-is-closed.md)).

Return a usage mistake as `badUsage(...)`; `exitCode` in
`cmd/chromectl/tabs.go` maps it to 2, and holds every other exit code.

## Identity

- The extension id `mpnpeobidlmllklmdpnkhhhblkbhpmcp` is derived from the
  `key` in `extension/manifest.json`. The `key` never changes; every installed
  native messaging manifest allows that id and nothing else.
- The CLI prints a tab, window or group id as `<profile>:<number>` and reads a
  tab or window id in that form. It alone adds and strips the profile; the
  host and the extension see only the number
  ([decision 0003](decisions/0003-an-id-is-the-profile-plus-the-chrome-id-in-full.md)).
- A host's identity is its socket name, which `client.Hosts` parses. Change
  the name in `internal/hostd` and `internal/client` together.
