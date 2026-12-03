# 0012: The CLI reads an unknown command from the extension as an extension to reload, and exits 5

After an upgrade the host Chrome started keeps running the old binary beside the old extension
until the user reloads it, so only the new CLI sees the skew. The CLI turns the extension's reply
`unknown command <x>` into "run `chromectl install`, then reload it at chrome://extensions", since
the installed copy is old until `install` ([0002](0002-install-copies-the-binary-and-the-extension-to-one-fixed-directory.md)),
and the host's own stale answer into "reload it": exit 5 both, as in wctl, since nothing reached Chrome.

Rejected: a version check in the host, because the old host never sees the new binary.

Rejected: a version field on the wire, because the old extension does not send it.

Rejected: a new exit code 3, because wctl's 3 means "the shell refused".
