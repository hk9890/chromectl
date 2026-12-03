# Releasing

Dispatch `.github/workflows/release.yml` by hand against a release tag; it vets,
tests, and publishes with GoReleaser (`.goreleaser.yaml`).

- Keep cosign at v2 in `release.yml`; the comment there says why.
- Keep the archive `name_template`: `mise use -g github:hk9890/chromectl` picks
  the asset by it, and `README.md` names the archive in its download and `tar`
  lines.
- Change `archives.files` together with the archive contents step 7 checks.

## Cut a release

1. Pick `vX.Y.Z` and confirm it is free: `git tag --list "v*"`.
2. Land a PR ([CHANGE-WORKFLOW.md](CHANGE-WORKFLOW.md)) that adds the
   `## vX.Y.Z` section to `CHANGELOG.md` and sets `"version"` in
   `extension/manifest.json` to `X.Y.Z`.
3. On `main` at `origin/main`, with a clean tree, run the gate and confirm
   the manifest version and the CHANGELOG section; release.yml checks both
   only after the tag is pushed.

   ```bash
   git switch main && git pull --ff-only && git status --porcelain
   mise run quality && mise run drive
   grep '"version"' extension/manifest.json   # must show X.Y.Z
   scripts/release-notes vX.Y.Z >/dev/null    # fails without the section
   ```

4. Check the build on the live Chrome ([RUNNING.md](RUNNING.md)): run
   `mise run install`, the user reloads the chromectl card, then
   `./bin/chromectl tab list` answers. The Go tests check only the command
   names and `HOST` in the extension; they run none of it.
5. Tag and push as a repository admin; the `v*` tag ruleset rejects a tag
   created, moved or deleted by anyone else.

   ```bash
   git tag -a vX.Y.Z -m "chromectl vX.Y.Z"
   git push origin vX.Y.Z
   ```

6. Dispatch the workflow and watch the run whose URL it prints; on a
   re-dispatch, a lookup by tag can return the previous run. A tag with no
   `CHANGELOG.md` section, or with a different version in
   `extension/manifest.json`, fails before anything is published.

   ```bash
   gh workflow run release.yml --ref vX.Y.Z
   gh run watch <run id, the last part of that URL> --exit-status
   ```

7. Verify: two archives, `_linux_x64` and `_linux_arm64`, each holding
   `chromectl` and `LICENSE`; two `.sbom.json`; `…_checksums.txt` with its
   `.sig` and `.pem`; and a body that is the output of
   `scripts/release-notes vX.Y.Z`. An empty body is repaired with that output
   and `gh release edit vX.Y.Z --notes-file`, no re-dispatch.

   ```bash
   gh release view vX.Y.Z --json assets,body -q '.body, (.assets[].name)'
   dir=$(mktemp -d)
   gh release download vX.Y.Z -p '*.tar.gz' -D "$dir"
   for archive in "$dir"/*.tar.gz; do
     tar -tzf "$archive"
     gh attestation verify "$archive" -R hk9890/chromectl && echo attested
   done
   ```

## Fix a failed release

Leave a pushed tag where it is. proxy.golang.org keeps the first commit it
sees for a version, so a moved tag breaks `go install …@vX.Y.Z` with a
checksum error.

After a run that failed on a network or GitHub error, run steps 6 and 7 of
*Cut a release* again; a re-dispatch replaces the assets
(`release.replace_existing_artifacts`). After any other failure, ship the fix
as the next version:

1. Land the fix by PR. In it, rename the `## vX.Y.Z` section of
   `CHANGELOG.md` to the next version, so its entries ship there, and set that
   version in `extension/manifest.json`.
2. Delete the GitHub release the failed run published, if any, and keep the
   tag: `gh release delete vX.Y.Z --yes`.
3. Run *Cut a release* from step 3 for the next version.

## What goes in the CHANGELOG section

The section is the release text on GitHub. Write it for the person who runs
`chromectl` and has never opened the source:

- Features, changed behaviour and fixes; never a commit list.
- State the symptom, not the cause. No package, function or test names.
- No entry for a change with no visible effect: a refactor, a test, a doc fix.
- A change that breaks an existing setup leads with **Action required** and
  names the fix, for example a reload of the extension card.
- No indented code block, and no table row without a leading `|`:
  `scripts/release-notes` joins their lines.
