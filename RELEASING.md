# Release Process

This document describes how versions and releases of zop are made. It describes
what the tooling actually does and checks; where a guarantee is weaker than it
sounds, it says so.

## The gate

```bash
make gate        # scripts/gate.sh
```

`make gate` is the single definition of "green" and runs in the Docker `test`
image from the `Dockerfile`:

1. `gofmt` — no Go file may need formatting
2. `go vet -tags "whisper tts" ./...`
3. the JS tests (`node --test internal/webui/jstests/*.test.mjs`)
4. `go test -tags "whisper tts" -count=1 -json ./... | go run ./tools/testjson`
   — a skipped test that is not in `scripts/test-skip-allowlist.txt` fails the
   gate, and a run that produced no test events fails too
5. the binary build, which must then run and report the injected version

Missing prerequisites are hard failures with instructions: the gitignored voice
trees are never fetched silently, and there is no host-toolchain fallback.

## The publisher

```bash
scripts/publish.sh                 # cut and publish everything pending
scripts/publish.sh --plan          # print what would happen; changes nothing
scripts/publish.sh --check         # report pending work and drift (exit 0/1/2)
scripts/publish.sh --repair        # create missing tags, complete missing releases
scripts/publish.sh --retrofit      # record the completion manifest for an older release
scripts/publish.sh --only vX.Y.Z   # publish one already-cut version
scripts/publish.sh --prebuilt      # publish from artifacts staged in dist/vX.Y.Z/
scripts/publish.sh --no-publish    # cut, gate and push refs; stop before the host
scripts/publish.sh --no-fetch      # inspect local refs only (remote is unknown)

scripts/bump.sh                    # changelog section + release commit + tag, nothing pushed
scripts/release.sh vX.Y.Z          # publish one already-cut version (tag must be on origin)
```

`make publish`, `make release-plan`, `make release-check`, `make bump` and
`make hooks` wrap the same scripts.

It converges rather than stepping through a script: **git refs and the GitHub
API are the only state.** Running it again after a crash, a missing token, an
interrupted upload or a failed gate continues where the last run stopped and
never publishes anything twice.

`--check` and `--plan` are used by the pre-push hook and by CI, so their exit
statuses are a stable contract:

| Exit | Meaning |
|------|---------|
| `0` | every requested check completed and everything is synchronized |
| `1` | every check completed and found pending work or drift |
| `2` | at least one check could not be completed, so the result is unknown |

## Remote state is present, absent or unknown

Only a **confirmed absence** authorizes a create or an upload. Every remote
question has three answers:

- **present** — a successful response was validated (a release must have an
  integer `id` and a well-formed `assets` array; each asset must have a name and
  an integer size).
- **absent** — GitHub specifically said `404`.
- **unknown** — anything else: auth failure, DNS/network error, timeout,
  unexpected status, truncated or invalid JSON, missing fields.

Publishing stops before the relevant mutation when state is unknown.

## Commit convention, enforced at commit time

One policy, implemented once in `scripts/lib/commit-policy.sh` and shared by the
commit hook and the release planner. `scripts/hooks/commit-msg` rejects anything
the tooling cannot classify, so publishing never has to guess or ask. Install it
once per clone:

```bash
scripts/install-hooks.sh        # sets core.hooksPath=scripts/hooks
```

| Subject | Bump |
|---------|------|
| `feat:` / `feat(scope):` | minor |
| `fix:` / `fix(scope):` | patch |
| `chore:` `docs:` `refactor:` `test:` `ci:` `build:` `perf:` `style:` `revert:` | patch |
| any recognised type with `!` (e.g. `feat!:`, `docs!:`) | major, and it requires a `BREAKING CHANGE:` paragraph |

A scope must be non-empty when parentheses are present; `feat(): x` is malformed.
Merge commits, `Revert …`, `fixup!`, `squash!` and `amend!` are skipped, and so is
the exact `chore: release vX.Y.Z` form. Anything else is an error at commit time
and a fatal error at release time — never a guessed patch.

The installer also adds a **warn-only `pre-push` hook**: pushing `main` prints
what is still unpublished. It never blocks, whatever the check's exit status.

## Version baseline

The next version is derived from the highest stable `vX.Y.Z` tag **reachable from
`origin/main`**, compared component by component:

- malformed release-looking tags are reported and ignored;
- a local-only tag that is not a valid resumable candidate is drift;
- a tag on an unrelated branch is reported and stops the run;
- `PUBLISH_FLOOR` (default `v0.5.0`) is the oldest version the automation
  governs; older history (`v0.1.0`–`v0.4.1`) is reported, never rewritten.

A local tag is a resumable candidate only when it is not on the remote, points
at a `chore: release vX.Y.Z` commit reachable from `origin/main`, and its
changelog section exists. Two candidates require an explicit `--only`.

## Credentials

The token is the GitHub API token, resolved in this order:

1. `GITHUB_TOKEN` from the environment
2. `GH_TOKEN` from the environment
3. `gh auth token`

When none gives a token the publisher says so and stops before any build. `./.env`
is parsed as data (`KEY=VALUE` lines), never executed, and holds no secret. The
token is written to a `0600` curl config file passed with `--config`; it never
appears in an argv, a child's environment, a URL, a log line or an error.

## Artifacts

Fourteen files plus the completion manifest:

| Asset | What it is |
|-------|------------|
| `zop-linux-{amd64,arm64}` | static whisper+tts binary |
| `zop-linux-{amd64,arm64}-whisperonly` | static whisper-only binary |
| `zop-linux-{amd64,arm64}-novoice` | cgo-free binary with neither engine |
| `zop-android-arm64.apk` | Android APK |
| `<each>.sha256` (7) | checksum of that one file |
| `zop-manifest.json` (1) | completion record: version, commit, gate, toolchain, and name/size/sha256 of the fourteen assets |

Every asset is staged in `dist/vX.Y.Z/`. The manifest is deterministic, written
**before the first upload**, and uploaded last. Every published asset is then
downloaded, hashed and compared against it — including assets that were skipped
because they already existed. A `.sha256` file must name its own artifact and
match its bytes. Existing assets are immutable: a mismatch is drift to report,
never something to overwrite.

Each Linux binary is run before it enters the manifest: it must report the
injected version and `(linux/<arch>)`, and a `-novoice` artifact must not contain
the whisper or sherpa-onnx library markers. The APK cannot run here and is
checked structurally (non-empty file + checksum).

## How a release is made

Because the CGO voice libraries cannot cross-compile, a full release needs both
`amd64` and `arm64` machines. The release workflow (`.github/workflows/release.yml`)
does the whole thing:

1. **resolve-tag** — a pushed `v*` tag, or a `workflow_dispatch` input naming an
   existing tag.
2. **gate** — `make gate` on the tag commit.
3. **build matrix** — `ubuntu-latest` builds the three `amd64` targets,
   `ubuntu-24.04-arm` builds the three `arm64` targets, and `ubuntu-latest`
   builds the APK; each job calls `scripts/build-dist.sh vX.Y.Z dist/vX.Y.Z
   --targets …` and uploads its files as workflow artifacts.
4. **publish** — downloads every artifact into `dist/vX.Y.Z/` and runs
   `scripts/publish.sh --only vX.Y.Z --prebuilt` with the workflow's
   `GITHUB_TOKEN`. That audits the tag/changelog, verifies the staged set and
   checksums, writes the manifest, creates or reconciles the release with the
   `## vX.Y.Z` changelog section as notes, uploads missing assets (manifest
   last), and re-reads and hashes the complete published set.

The normal human flow is therefore:

```bash
scripts/install-hooks.sh
# commit with conventional subjects ...
scripts/bump.sh                       # changelog + release commit + annotated tag
git push --atomic origin main "refs/tags/vX.Y.Z"
# the tag push runs the workflow: gate -> build matrix -> publish
```

Or trigger the workflow manually with the tag name. `scripts/publish.sh` still
works locally for `--check`, `--plan`, `--repair`, `--retrofit`, and for a
single-architecture `--prebuilt` publish when both architecture sets were staged
into `dist/vX.Y.Z/`; a plain local `scripts/publish.sh` gates and builds in an
isolated worktree but cannot build the other architecture's CGO binaries, so it
stops at the missing artifact rather than publishing an incomplete release.

## Releases that predate the manifest

`v0.1.0`–`v0.4.1` were published before this tooling and are below
`PUBLISH_FLOOR`; they are reported as ungoverned. `--retrofit` completes a
governed release that has its assets but no manifest by adopting the published
bytes, verifying every checksum, and recording `"provenance": "retrofit"`
without claiming a gate or toolchain. It refuses a set that is missing an asset
or carries one nothing accounts for.

## Tests for the release tooling

`integration/` holds hermetic tests that run as part of the gate: a temporary
repository, a local bare `origin`, and a fake GitHub API implemented as a
`curl` shim. They cover the commit-policy hook/planner parity, the `--check`
exit contract, tri-state remote answers, asset immutability, checksum
verification, and gate-failure resume.
