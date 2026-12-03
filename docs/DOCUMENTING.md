# Documenting

The standard is the `instruction-writing:writing-project-docs` skill. Below is
this repository's delta, which wins where the two disagree.

## Deliberately absent

Create these only when there is something to record. Each would cost a load
and return nothing:

| File | Create when |
|---|---|
| `docs/MONITORING.md` | the host writes a log file; today its stderr is Chrome's, see [RUNNING.md](RUNNING.md) |
| `CONTRIBUTING.md` | someone other than the author builds from source |
| `docs/design/` | a design is planned that the code does not hold yet; the reason for a choice already made goes in a record under `docs/decisions/` |
