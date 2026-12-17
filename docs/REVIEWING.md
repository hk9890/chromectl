# Reviewing

Project-specific review rules. The generic review is the `code-review` and
`project-review-*` skills'; this file holds only what they cannot know, and wins
where the two disagree.

## Quality rules

Each rule is a condition to check on the diff, with the correct form.

- **Chrome's error text**: Chrome's error text is the caller's error, unchanged:
  `No tab with id: 99.` reaches the CLI as-is with exit code 1. Flag a wrap or a
  reword of `reply.Error` between the extension and the caller; the correct form is
  `errors.New(reply.Error)`, as in `client.Call`. Two rewords are correct.
  The stale reply, `unknown command <x>` or `proto.StaleExtension`, which
  `client.Call` returns as `StaleError`
  ([decision 0012](decisions/0012-the-cli-reads-an-unknown-command-as-an-extension-to-reload.md)).
  The prefix `internal/hostd` puts before the extension's failed `identify`:
  that error answers the host's own request, not the caller's, and the prefix
  tells the caller why the host refuses every call.
  The `chromectl:` prefix that
  `main` prints before each error is the CLI's own and is no finding, and so
  are the browser and profile `tab list` prints before one host's error, because
  it asks several; the text after them stays Chrome's.
- **Sentinel errors**: `client.ErrNoHost` is the one sentinel: the socket is
  absent, or it refuses the connection.
  Flag a second package-level error variable; the correct form is an error made
  where it occurs, as `fmt.Errorf("read reply: %w", err)` in `client.Call`.
- **`ErrNoHost` message**: the message of `client.ErrNoHost` lists the three causes,
  in the order to check them: Chrome is not running, the extension is not loaded,
  `chromectl install` was not run. Flag a message that drops a cause or changes
  the order.
- **Doc text**: a new, changed or moved Markdown file meets
  [DOCUMENTING.md](DOCUMENTING.md) and the standard it names; its delta wins.
  Call the Skill tool with `instruction-writing:writing-project-docs` and an
  argument that says the review only reads its standard, even where it loaded
  earlier in this session. Apply every rule of the files it names as its
  standard to the lines the change wrote and to the name and place of each doc
  it creates or moves.
