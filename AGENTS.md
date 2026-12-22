# Agent Guidelines

## Files Outside This Repository

- **NEVER edit, create, delete, move or chmod any file outside this repository
  without asking the user first.** This includes home-directory scripts
  (`~/bin`, `~/.local/bin`), systemd user units (`~/.config/systemd/user`),
  dotfiles, `.env`-style config in other projects, and anything under `~` or
  `/etc`.
- The same applies to changing outside state: enabling, disabling, starting or
  stopping systemd user services, removing containers, and killing processes
  that were not started for this task. Report the problem and propose the exact
  command instead; let the user approve or run it.
- Downgrade only if the user explicitly asks you to change that file or state.
  A helper script, systemd unit or service the user set up is the user's file,
  even when it points at this repository's compose file.
- Proposed changes to outside files belong in your report (file path, current
  text, proposed text), never applied directly.

## Before Finishing Any Task

1. **Always make sure there are tests to cover every use case you are asked to implement**
2. **Always run ALL tests before finalizing changes**: `make test-unit` (plus `make test-cli` and `make test-js` when relevant)
3. **Always build the binary**: `make build` or `make build-bin`
4. **Verify the changes work** by testing the specific functionality that was modified

## Changelog and Decision Records

- **Keep `CHANGELOG.md` current.** Every landed change must be represented there.
  Release sections are generated from conventional-commit subjects by
  `scripts/bump.sh` / `scripts/publish.sh` (see [RELEASING.md](RELEASING.md));
  commit with a conventional subject (`feat:`, `fix:`, `docs:`, `test:`,
  `chore:`, …) so the change is classified correctly. Do not hand-edit a
  published release section — fix the commit or the drift.
- **Record architecture decisions in `docs/adrs/`.** One numbered markdown file
  per decision (`docs/adrs/NNNN-short-title.md`) using the template in
  [docs/adrs/README.md](docs/adrs/README.md), and add it to the index there.
  Supersede instead of deleting.

## After Finishing Any Task
- Commit landed changes

## Testing and Development

- **Do NOT run tests on the host machine** - even during development, run tests in Docker
- **Do NOT write temporary files to `/tmp/`** - use `mktemp -d .tmp.XXXXXXXXXX` in the project directory instead
- **Use Docker for building binaries**: `make build-bin` (uses the Dockerfile which has all build dependencies)

See the Makefile for available test targets (`test-unit`, `test-integration`, `test-e2e`, `test`, `test-host`). Prefer `test-host` only if whisper.cpp and sherpa-onnx are already built locally.


<!-- BEGIN DINGLES INTEGRATION -->

## Issue Tracking

This project uses **dingles** for issue tracking. Read [.dingles/README.md](.dingles/README.md) for full instructions.

**IMPORTANT**: Do NOT use markdown TODOs, task lists, or external issue trackers.

**NEVER read, grep, or parse the `.dingles/` store directly** — enumerate and
search only via the CLI (`dingles list` / `ready` / `show`). The store's file
layout is an implementation detail; hand-handling it corrupts state.

**State changes:** `claim` moves an issue to in_progress, `close` closes it,
and every other transition — including reopening and blocking — is
`dingles update --status <open|in_progress|blocked|closed>`. Set the holder with
`dingles assign <id> [user]` (or `dingles unassign <id>`), set priority with
`dingles update --priority`.
A ticket another assignee holds is refused, not silently taken over: use
`--force` to take it over deliberately.

**Installed CLI help is authoritative.** These instructions and the generated
`.dingles/README.md` may describe a different dingles version than the one on PATH.
Before using an unfamiliar command or option, run `dingles <command> --help` and follow
that synopsis. After a syntax error, consult the named command's help and correct that
invocation instead of guessing a neighbouring command or positional argument.

**The issue working copy is a cache.** `.dingles/issues/` and
`.dingles/state.json` mirror the storage branch; never commit them. If they
appear in `git status`, the ignore entries are missing — `dingles doctor --fix`
repairs it, and `dingles status` reports it.

<!-- END DINGLES INTEGRATION -->
