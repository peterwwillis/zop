package integration

// Tests for the release tooling (scripts/publish.sh and the helpers it shares).
//
// Every test here is hermetic: a temporary repository, a local bare remote as
// "origin", and a fake release host implemented as a `curl` shim whose durable
// state is a directory. Nothing contacts GitHub, no real credentials exist,
// and the expensive/destructive steps (the gate, the artifact build) are
// substituted through the documented PR_MAKE / PR_BUILD_DIST / PR_CURL / PR_GH
// seams.

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"testing"
)

// releaseFixture is one throwaway repository plus its fake forge.
type releaseFixture struct {
	t      *testing.T
	root   string // working clone
	origin string // bare repository used as origin
	state  string // fake forge state and logs
	bin    string // shims directory
	env    []string
}

// fakeCurl is the fake forge. It implements the subset of the GitHub API the
// publisher uses, and injects failures on demand:
//
//	FAKE_FAIL=timeout|500|badjson|upload|drop-after-upload
//	FAKE_REQUIRE_AUTH=1    -> 401 without an Authorization header in the config
//
// Every call appends its argv (excluding the config file's contents) to
// argv.log, so a test can prove the token never travelled in an argument.
const fakeCurl = `#!/bin/sh
set -u
method=GET
out=""
url=""
data=""
want_status=0
cfg=""
while [ $# -gt 0 ]; do
    case "$1" in
        -o) out="$2"; shift ;;
        -w) [ "$2" = '%{http_code}' ] && want_status=1; shift ;;
        -X) method="$2"; shift ;;
        --data-binary) data="${2#@}"; shift ;;
        --config) cfg="$2"; shift ;;
        -H|--max-time) shift ;;
        -sS|-fsSL) : ;;
        http://*|https://*) url="$1" ;;
        *) : ;;
    esac
    shift
done

printf '%s %s\n' "$method" "$url" >> "$FAKE_STATE/argv.log"
if [ -n "$cfg" ]; then
    grep -q 'Authorization: Bearer ' "$cfg" && printf 'auth\n' >> "$FAKE_STATE/argv.log"
fi

# emit <code> [body-file] mirrors curl: the body goes to -o when given (stdout
# otherwise) and the -w format goes to stdout, so both can be asked for at once.
emit () {
    if [ -n "$out" ]; then
        : > "$out"
        [ -z "${2:-}" ] || cat "$2" > "$out"
    else
        [ -z "${2:-}" ] || cat "$2"
    fi
    [ "$want_status" = 1 ] && printf '%s' "$1"
    exit 0
}

fail_guard () {
    case "${FAKE_FAIL:-}" in
        timeout) printf 'curl: (28) operation timed out\n' >&2 ; exit 28 ;;
        500) emit 500 "" ;;
        badjson) printf '{' > "$FAKE_STATE/body.tmp" ; emit 200 "$FAKE_STATE/body.tmp" ;;
    esac
}

if [ "${FAKE_REQUIRE_AUTH:-0}" = 1 ]; then
    if [ -n "$cfg" ] && grep -q 'Authorization: Bearer ' "$cfg"; then :; else emit 401 ""; fi
fi

fail_guard

releases="$FAKE_STATE/releases"
mkdir -p "$releases"

case "$method $url" in
    "GET "*"/releases/tags/"*)
        tag="${url##*/}"
        if [ -f "$releases/$tag.json" ]; then
            if [ "${FAKE_FAIL:-}" = "badjson" ]; then
                printf '{' > "$FAKE_STATE/bad.tmp"
                emit 200 "$FAKE_STATE/bad.tmp"
            fi
            emit 200 "$releases/$tag.json"
        fi
        emit 404 "" ;;
    "POST "*"/releases")
        id=$(cat "$FAKE_STATE/next_id" 2>/dev/null || echo 1)
        echo $((id + 1)) > "$FAKE_STATE/next_id"
        tag=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["tag_name"])' "$data")
        python3 - "$releases/$tag.json" "$id" "$tag" "$data" <<'PY'
import json, sys
path, rid, tag, body = sys.argv[1:5]
doc = json.load(open(body))
json.dump({"id": int(rid), "tag_name": tag, "name": tag,
           "body": doc.get("body", ""), "assets": []}, open(path, "w"))
PY
        emit 201 "$releases/$tag.json" ;;
    "PATCH "*"/releases/"*)
        id="${url##*/}"
        for f in "$releases"/*.json; do
            [ -f "$f" ] || continue
            found=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("id"))' "$f" 2>/dev/null || true)
            if [ "$found" = "$id" ]; then
                python3 - "$f" "$data" <<'PY'
import json, sys
path, body = sys.argv[1:3]
doc = json.load(open(path))
new = json.load(open(body))
doc["body"] = new.get("body", doc.get("body", ""))
json.dump(doc, open(path, "w"))
PY
                emit 200 "$f"
            fi
        done
        emit 404 "" ;;
    "POST "*"/releases/"*"/assets?name="*)
        name="${url##*name=}"
        id="${url%/assets*}"
        id="${id##*/}"
        assets="$FAKE_STATE/assets/$name"
        mkdir -p "$FAKE_STATE/assets"
        # The upload body is the file itself, not multipart form data.
        cp "$data" "$assets"
        printf '%s\n' "$name" >> "$FAKE_STATE/upload-order.log"
        for f in "$releases"/*.json; do
            [ -f "$f" ] || continue
            found=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("id"))' "$f" 2>/dev/null || true)
            if [ "$found" = "$id" ]; then
                python3 - "$f" "$name" "$assets" <<'PY'
import json, os, sys
path, name, asset = sys.argv[1:4]
doc = json.load(open(path))
doc.setdefault("assets", [])
doc["assets"] = [a for a in doc["assets"] if a.get("name") != name]
doc["assets"].append({"id": len(doc["assets"]) + 1, "name": name,
                      "size": os.path.getsize(asset),
                      "browser_download_url": "https://github.com/o/r/releases/download/%s/%s" % (doc["tag_name"], name)})
json.dump(doc, open(path, "w"))
PY
                break
            fi
        done
        case "${FAKE_FAIL:-}" in
            upload) emit 500 "" ;;
            drop-after-upload) printf 'curl: (56) connection reset\n' >&2 ; exit 56 ;;
        esac
        emit 201 "" ;;
    "GET "*"/releases/"*"/assets?per_page=100")
        id="${url%/assets*}"
        id="${id##*/}"
        list="$FAKE_STATE/assets-list.json"
        for f in "$releases"/*.json; do
            [ -f "$f" ] || continue
            found=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1])).get("id"))' "$f" 2>/dev/null || true)
            if [ "$found" = "$id" ]; then
                python3 - "$f" "$list" <<'PY'
import json, sys
json.dump(json.load(open(sys.argv[1])).get("assets", []), open(sys.argv[2], "w"))
PY
                emit 200 "$list"
            fi
        done
        emit 404 "" ;;
    "GET "*"/releases/download/"*)
        name="${url##*/}"
        if [ -f "$FAKE_STATE/assets/$name" ]; then
            emit 200 "$FAKE_STATE/assets/$name"
        fi
        emit 404 "" ;;
esac
emit 404 ""
`

// fakeGh hands out a fixed token, the way `gh auth token` does. It is obviously
// fake and must never appear in a log or an argv.
const fakeGh = `#!/bin/sh
[ "${1:-}" = "auth" ] && [ "${2:-}" = "token" ] || exit 1
printf '%s\n' "${FAKE_TOKEN:-fake-token-must-not-leak}"
`

// fakeMake is the gate (`make gate`). It records where it ran (to prove the
// isolated worktree does not contain untracked files from the developer's
// checkout) and fails when asked.
const fakeMake = `#!/bin/sh
set -eu
printf '%s\n' "$PWD" >> "$FAKE_STATE/gate-cwd.log"
ls -a >> "$FAKE_STATE/gate-ls.log"
[ "${1:-}" = "gate" ] || { printf 'fake make only implements gate, got: %s\n' "$*" >&2; exit 1; }
[ "${FAKE_GATE:-ok}" = "fail" ] && { printf 'gate failure by request\n' >&2 ; exit 1 ; }
exit 0
`

// fakeBuildDist emits deterministic artifacts: the same version always produces
// the same bytes, so a rerun can prove it reuses the staged generation instead
// of mixing two builds.
const fakeBuildDist = `#!/bin/sh
set -eu
version="$1"
out="$2"
mkdir -p "$out"
for name in \
    zop-linux-amd64 zop-linux-amd64-whisperonly zop-linux-amd64-novoice \
    zop-linux-arm64 zop-linux-arm64-whisperonly zop-linux-arm64-novoice \
    zop-android-arm64.apk; do
    printf 'zop %s %s\n' "$version" "$name" > "$out/$name"
    ( cd "$out" && sha256sum "$name" > "$name.sha256" )
done
case "${FAKE_BUILD_DIST:-ok}" in
    truncate) printf 'partial' > "$out/zop-linux-amd64" ;;
    dropone) rm -f "$out/zop-android-arm64.apk" "$out/zop-android-arm64.apk.sha256" ;;
    fail) printf 'build failure by request\n' >&2 ; exit 1 ;;
esac
exit 0
`

// requireReleaseDeps skips when the release tooling's runtime is unavailable.
// The gate installs it in the Docker test image (git, python3, sha256sum); a
// plain host `go test` without them says so instead of failing mysteriously.
func requireReleaseDeps(t *testing.T) {
	t.Helper()
	for _, tool := range []string{"git", "python3", "sha256sum", "bash"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skipf("release-script tests need %s on PATH", tool)
		}
	}
}

// baseEnvWithoutGitHubTokens is this process's environment with any real GitHub
// credential removed, so a test never depends on the host's token: the fake
// `gh` shim is the only credential source the tooling can resolve.
func baseEnvWithoutGitHubTokens() []string {
	var env []string
	for _, kv := range os.Environ() {
		key := kv
		if i := strings.IndexByte(kv, '='); i >= 0 {
			key = kv[:i]
		}
		switch key {
		case "GITHUB_TOKEN", "GH_TOKEN":
			continue
		}
		env = append(env, kv)
	}
	return env
}

func newReleaseFixture(t *testing.T) *releaseFixture {
	t.Helper()
	requireReleaseDeps(t)

	base := t.TempDir()
	if keep := os.Getenv("KEEP_RELEASE_FIXTURE"); keep != "" {
		dir, err := os.MkdirTemp("", "release-fixture-")
		if err != nil {
			t.Fatal(err)
		}
		base = dir
		t.Logf("keeping the fixture at %s", base)
	}
	f := &releaseFixture{
		t:      t,
		root:   filepath.Join(base, "repo"),
		origin: filepath.Join(base, "origin.git"),
		state:  filepath.Join(base, "forge"),
		bin:    filepath.Join(base, "bin"),
	}
	for _, dir := range []string{f.root, f.state, f.bin} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	f.writeShim("curl", fakeCurl)
	f.writeShim("gh", fakeGh)
	f.writeShim("make", fakeMake)
	f.writeShim("build-dist.sh", fakeBuildDist)

	f.env = append(baseEnvWithoutGitHubTokens(),
		"PATH="+f.bin+string(os.PathListSeparator)+os.Getenv("PATH"),
		"FAKE_STATE="+f.state,
		"FAKE_TOKEN=fake-token-must-not-leak",
		"PR_CURL="+filepath.Join(f.bin, "curl"),
		"PR_GH="+filepath.Join(f.bin, "gh"),
		"PR_MAKE="+filepath.Join(f.bin, "make"),
		"PR_BUILD_DIST="+filepath.Join(f.bin, "build-dist.sh"),
		"PR_HTTP_TIMEOUT=5",
		"PUBLISH_FLOOR=v2.0.1",
		"PR_TOOLCHAIN_JSON={\"source\":\"fixture\"}",
	)

	f.git("init", "--bare", "-b", "main", f.origin)
	f.git("init", "-b", "main", f.root)
	f.git("config", "user.email", "test@test.com")
	f.git("config", "user.name", "Test")
	f.git("remote", "add", "origin", f.origin)

	// The real scripts under test, plus a minimal changelog. The repository the
	// tests' git history describes is this temporary one.
	copyTree(t, filepath.Join(findProjectRoot(t), "scripts"), filepath.Join(f.root, "scripts"))
	writeFile(t, filepath.Join(f.root, "CHANGELOG.md"), "# Changelog\n\n## v2.0.0 (2025-01-01)\n\n- Initial release\n")
	writeFile(t, filepath.Join(f.root, ".env"), "ZOP_RELEASE_TEST_SETTING=fixture\n")
	writeFile(t, filepath.Join(f.root, ".gitignore"), "dist/\n")

	f.git("add", "-A")
	f.git("commit", "-q", "-m", "chore: initial import")
	f.git("tag", "-a", "v2.0.0", "-m", "Release v2.0.0")
	f.git("push", "-q", "origin", "main", "refs/tags/v2.0.0")

	// One releasable feature commit on top of the baseline.
	writeFile(t, filepath.Join(f.root, "feature.txt"), "feature\n")
	f.git("add", "-A")
	f.git("commit", "-q", "-m", "feat: add the feature")
	f.git("push", "-q", "origin", "main")
	return f
}

func (f *releaseFixture) writeShim(name, body string) {
	f.t.Helper()
	path := filepath.Join(f.bin, name)
	if err := os.WriteFile(path, []byte(body), 0o755); err != nil {
		f.t.Fatal(err)
	}
}

func (f *releaseFixture) git(args ...string) string {
	f.t.Helper()
	return f.gitIn(f.root, args...)
}

func (f *releaseFixture) gitIn(dir string, args ...string) string {
	f.t.Helper()
	return f.gitEnv(f.env, dir, args...)
}

func (f *releaseFixture) gitEnv(env []string, dir string, args ...string) string {
	f.t.Helper()
	cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
	cmd.Env = env
	out, err := cmd.CombinedOutput()
	if err != nil {
		f.t.Fatalf("git %v failed: %v\n%s", args, err, out)
	}
	return strings.TrimSpace(string(out))
}

// publish runs scripts/publish.sh with extra environment overrides.
func (f *releaseFixture) publish(overrides []string, args ...string) (stdout, stderr string, code int) {
	f.t.Helper()
	cmd := exec.Command("bash", append([]string{"scripts/publish.sh"}, args...)...)
	cmd.Dir = f.root
	cmd.Env = append(append([]string{}, f.env...), overrides...)
	var out, errOut strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	err := cmd.Run()
	code = 0
	if err != nil {
		exitErr, ok := err.(*exec.ExitError)
		if !ok {
			f.t.Fatalf("publish.sh failed to run: %v", err)
		}
		code = exitErr.ExitCode()
	}
	return out.String(), errOut.String(), code
}

// releaseState returns the fake forge's release object for a tag.
func (f *releaseFixture) releaseState(tag string) map[string]any {
	f.t.Helper()
	data, err := os.ReadFile(filepath.Join(f.state, "releases", tag+".json"))
	if err != nil {
		return nil
	}
	var doc map[string]any
	if err := json.Unmarshal(data, &doc); err != nil {
		f.t.Fatalf("fake release state is not JSON: %v", err)
	}
	return doc
}

func (f *releaseFixture) assetNames(tag string) []string {
	f.t.Helper()
	doc := f.releaseState(tag)
	if doc == nil {
		return nil
	}
	var names []string
	for _, raw := range doc["assets"].([]any) {
		names = append(names, raw.(map[string]any)["name"].(string))
	}
	sort.Strings(names)
	return names
}

func (f *releaseFixture) readLog(name string) string {
	data, err := os.ReadFile(filepath.Join(f.state, name))
	if err != nil {
		return ""
	}
	return string(data)
}

func (f *releaseFixture) remoteTagCommit(tag string) string {
	f.t.Helper()
	out, err := exec.Command("git", "-C", f.origin, "rev-parse", "--verify", "--quiet", "refs/tags/"+tag+"^{commit}").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func (f *releaseFixture) remoteMain() string {
	f.t.Helper()
	out, err := exec.Command("git", "-C", f.origin, "rev-parse", "refs/heads/main").Output()
	if err != nil {
		f.t.Fatalf("origin has no main: %v", err)
	}
	return strings.TrimSpace(string(out))
}

// TestPublishShEndToEnd verifies the whole local pipeline: a candidate is cut
// locally, gated in an isolated worktree, its artifacts recorded in a manifest,
// the refs pushed atomically, the release created, every expected asset plus the
// manifest uploaded last and verified by content.
func TestPublishShEndToEnd(t *testing.T) {
	f := newReleaseFixture(t)

	// Untracked source in the developer's checkout must not reach the gate.
	writeFile(t, filepath.Join(f.root, "stray-uncommitted.txt"), "must not be built\n")

	stdout, stderr, code := f.publish(nil)
	if code != 0 {
		t.Fatalf("publish.sh failed with %d\n--- stdout\n%s\n--- stderr\n%s", code, stdout, stderr)
	}

	// The new version is cut from the pending feature commit.
	newTag := "v2.1.0"
	localTag := f.git("rev-parse", "--verify", "refs/tags/"+newTag+"^{commit}")
	if localTag == "" {
		t.Fatalf("no %s tag was created\n%s", newTag, stdout)
	}
	if got := f.remoteTagCommit(newTag); got != localTag {
		t.Errorf("origin's %s names %q, want %q", newTag, got, localTag)
	}
	if got := f.remoteMain(); got != localTag {
		t.Errorf("origin/main is %q, want the release commit %q", got, localTag)
	}

	// The worktree stayed put: still on main, clean, no worktree left behind.
	if branch := f.git("rev-parse", "--abbrev-ref", "HEAD"); branch != "main" {
		t.Errorf("the developer's checkout is on %q, want main", branch)
	}
	if status := f.git("status", "--porcelain"); status != "?? stray-uncommitted.txt" {
		t.Errorf("the checkout changed beyond the pre-existing untracked file:\n%s", status)
	}
	if list := f.git("worktree", "list", "--porcelain"); strings.Count(list, "worktree ") != 1 {
		t.Errorf("a worktree was left behind:\n%s", list)
	}

	// The gate ran in an isolated tree: not the checkout, and without the stray
	// untracked file.
	gateDirs := strings.Fields(f.readLog("gate-cwd.log"))
	if len(gateDirs) == 0 {
		t.Fatal("the gate never ran")
	}
	realRoot, err := filepath.EvalSymlinks(f.root)
	if err != nil {
		t.Fatal(err)
	}
	for _, dir := range gateDirs {
		resolved, _ := filepath.EvalSymlinks(dir)
		if resolved == realRoot {
			t.Errorf("the gate ran in the developer's checkout (%s)", dir)
		}
	}
	if strings.Contains(f.readLog("gate-ls.log"), "stray-uncommitted.txt") {
		t.Error("untracked source from the checkout leaked into the isolated gate")
	}

	// Every expected asset plus the completion manifest, uploaded manifest last.
	names := f.assetNames(newTag)
	want := append(expectedReleaseAssets(), "zop-manifest.json")
	sort.Strings(want)
	if strings.Join(names, ",") != strings.Join(want, ",") {
		t.Errorf("released assets = %v, want %v", names, want)
	}
	order := strings.Fields(f.readLog("upload-order.log"))
	if len(order) == 0 || order[len(order)-1] != "zop-manifest.json" {
		t.Errorf("the manifest must be uploaded last, order was %v", order)
	}

	// The published bytes are the staged bytes.
	staged := filepath.Join(f.root, "dist", newTag)
	for _, name := range expectedReleaseAssets() {
		remote, err := os.ReadFile(filepath.Join(f.state, "assets", name))
		if err != nil {
			t.Fatalf("remote asset %s is missing: %v", name, err)
		}
		local, err := os.ReadFile(filepath.Join(staged, name))
		if err != nil {
			t.Fatalf("staged asset %s is missing: %v", name, err)
		}
		if string(remote) != string(local) {
			t.Errorf("remote %s differs from the staged bytes", name)
		}
	}

	// A rerun converges: nothing new, no duplicate releases or assets.
	stdout, stderr, code = f.publish(nil)
	if code != 0 {
		t.Fatalf("rerun failed with %d\n%s\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout, "Nothing to publish") {
		t.Errorf("rerun should report nothing to publish:\n%s", stdout)
	}
	if got := len(f.assetNames(newTag)); got != len(want) {
		t.Errorf("rerun changed the asset count to %d", got)
	}
}

// TestPublishShPrebuiltUsesStagedArtifacts verifies the CI path: the matrix jobs
// stage the artifacts under dist/vX.Y.Z, and the publisher verifies the set and
// checksums, writes the manifest, and publishes without running the gate or a
// build on this machine.
func TestPublishShPrebuiltUsesStagedArtifacts(t *testing.T) {
	f := newReleaseFixture(t)
	f.commitRelease("v2.1.0")
	f.stageArtifacts("v2.1.0")

	stdout, stderr, code := f.publish(nil, "--only", "v2.1.0", "--prebuilt")
	if code != 0 {
		t.Fatalf("prebuilt publish failed with %d\n%s\n%s", code, stdout, stderr)
	}
	if f.remoteTagCommit("v2.1.0") == "" {
		t.Fatal("the tag is not on origin")
	}
	if f.releaseState("v2.1.0") == nil {
		t.Fatal("no release was created")
	}
	if got := len(f.assetNames("v2.1.0")); got != len(expectedReleaseAssets())+1 {
		t.Fatalf("published %d assets, want %d", got, len(expectedReleaseAssets())+1)
	}
	if got := f.readLog("gate-cwd.log"); got != "" {
		t.Errorf("--prebuilt ran the gate: %s", got)
	}
}

// TestPublishShPrebuiltRefusesIncompleteStaging verifies --prebuilt refuses to
// create a release from an incomplete staged set or a mismatched checksum.
func TestPublishShPrebuiltRefusesIncompleteStaging(t *testing.T) {
	t.Run("missing artifact", func(t *testing.T) {
		f := newReleaseFixture(t)
		f.commitRelease("v2.1.0")
		f.stageArtifacts("v2.1.0")
		if err := os.Remove(filepath.Join(f.root, "dist", "v2.1.0", "zop-android-arm64.apk")); err != nil {
			t.Fatal(err)
		}
		if err := os.Remove(filepath.Join(f.root, "dist", "v2.1.0", "zop-android-arm64.apk.sha256")); err != nil {
			t.Fatal(err)
		}
		stdout, stderr, code := f.publish(nil, "--only", "v2.1.0", "--prebuilt")
		if code == 0 {
			t.Fatalf("publishing an incomplete staged set must fail:\n%s", stdout)
		}
		if !strings.Contains(stderr, "missing") {
			t.Errorf("the error should say an artifact is missing:\n%s", stderr)
		}
		if f.releaseState("v2.1.0") != nil {
			t.Error("an incomplete staged set still created a release")
		}
	})

	t.Run("checksum mismatch", func(t *testing.T) {
		f := newReleaseFixture(t)
		f.commitRelease("v2.1.0")
		f.stageArtifacts("v2.1.0")
		path := filepath.Join(f.root, "dist", "v2.1.0", "zop-linux-amd64")
		if err := os.WriteFile(path, []byte("tampered bytes\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		stdout, stderr, code := f.publish(nil, "--only", "v2.1.0", "--prebuilt")
		if code == 0 {
			t.Fatalf("a mismatched checksum must fail the run:\n%s", stdout)
		}
		if !strings.Contains(stderr, "hash") && !strings.Contains(stderr, "records") {
			t.Errorf("the error should name the checksum failure:\n%s", stderr)
		}
		if f.releaseState("v2.1.0") != nil {
			t.Error("a checksum mismatch still created a release")
		}
	})
}

// TestPublishShKeepsTheTokenOutOfArgvAndLogs verifies credential hygiene: the
// fake token reaches the HTTP client through a protected config file and appears
// nowhere in the recorded argv or in the output, even with tracing requested.
func TestPublishShKeepsTheTokenOutOfArgvAndLogs(t *testing.T) {
	f := newReleaseFixture(t)

	stdout, stderr, code := f.publish([]string{"FAKE_REQUIRE_AUTH=1"})
	if code != 0 {
		t.Fatalf("publish.sh failed with %d\n%s\n%s", code, stdout, stderr)
	}
	const token = "fake-token-must-not-leak"
	if strings.Contains(f.readLog("argv.log"), token) {
		t.Error("the token appeared in a process argument")
	}
	if strings.Contains(stdout+stderr, token) {
		t.Error("the token appeared in the output")
	}
	if !strings.Contains(f.readLog("argv.log"), "auth") {
		t.Error("no authenticated request was made: the test proved nothing")
	}

	// A caller asking for tracing must not get the token either.
	f2 := newReleaseFixture(t)
	cmd := exec.Command("bash", "-x", "scripts/publish.sh", "--check")
	cmd.Dir = f2.root
	cmd.Env = f2.env
	var out, errOut strings.Builder
	cmd.Stdout = &out
	cmd.Stderr = &errOut
	_ = cmd.Run()
	if strings.Contains(out.String()+errOut.String(), token) {
		t.Error("`bash -x` leaked the token: tracing must be disabled around credential resolution")
	}
}

// TestPublishShUnknownRemoteStops verifies the present/absent/unknown rule: a
// transport failure is not "no release", so nothing is created.
func TestPublishShUnknownRemoteStops(t *testing.T) {
	f := newReleaseFixture(t)

	// Publish once so there is a release whose assets would be re-verified.
	if _, stderr, code := f.publish(nil); code != 0 {
		t.Fatalf("first publish failed: %s", stderr)
	}
	before := f.readLog("upload-order.log")

	// The forge becomes unreachable, and a new feature commits on top.
	writeFile(t, filepath.Join(f.root, "second.txt"), "second\n")
	f.git("add", "-A")
	f.git("commit", "-q", "-m", "fix: second fix")
	f.git("push", "-q", "origin", "main")

	stdout, stderr, code := f.publish([]string{"FAKE_FAIL=timeout"})
	if code == 0 {
		t.Fatalf("publishing with an unreachable forge must fail\n%s", stdout)
	}
	if !strings.Contains(stderr, "could not be determined") && !strings.Contains(stderr, "could not reach") {
		t.Errorf("the error should say the state is unknown:\n%s", stderr)
	}
	if after := f.readLog("upload-order.log"); after != before {
		t.Error("an unknown remote state still uploaded something")
	}
	if f.releaseState("v2.2.0") != nil {
		t.Error("an unknown remote state created a release")
	}
	if f.remoteTagCommit("v2.2.0") != "" {
		t.Error("an unknown remote state published a ref")
	}
}

// fakeLsRemoteCount delegates to the real git and records every listing, so a
// test can prove how many times origin was asked about its refs.
const fakeLsRemoteCount = `#!/bin/sh
printf '%s\n' "$*" >> "$FAKE_STATE/ls-remote.log"
exec git ls-remote "$@"
`

// fakeLsRemote429 is a rate-limited host: the listing fails with the answer a
// busy forge gives after too many requests.
const fakeLsRemote429 = `#!/bin/sh
printf 'error: RPC failed; HTTP 429 curl 22 The requested URL returned error: 429\n' >&2
exit 128
`

// TestPublishShAsksTheRemoteOnceForAllRefs proves the ref listing is cached: a
// rate-limited host answers 429 long before one request per tag would finish.
func TestPublishShAsksTheRemoteOnceForAllRefs(t *testing.T) {
	f := newReleaseFixture(t)
	f.writeShim("ls-remote", fakeLsRemoteCount)
	over := []string{"PR_LS_REMOTE=" + filepath.Join(f.bin, "ls-remote")}

	if _, stderr, code := f.publish(over); code != 0 {
		t.Fatalf("publish failed: %s", stderr)
	}

	listings := 0
	for _, line := range strings.Split(f.readLog("ls-remote.log"), "\n") {
		if strings.TrimSpace(line) != "" {
			listings++
		}
	}
	if listings == 0 {
		t.Fatal("the listing seam was never used")
	}
	if listings > 3 {
		t.Errorf("origin was listed %d times; the audit must reuse one listing", listings)
	}
}

// TestPublishShRateLimitedRemoteIsUnknown proves a failed listing is unknown, not
// absence: the publisher must not report drift, push a tag or create a release.
func TestPublishShRateLimitedRemoteIsUnknown(t *testing.T) {
	f := newReleaseFixture(t)
	f.writeShim("ls-remote", fakeLsRemote429)
	over := []string{"PR_LS_REMOTE=" + filepath.Join(f.bin, "ls-remote")}

	stdout, stderr, code := f.publish(over)
	if code == 0 {
		t.Fatalf("a failed ref listing must stop the run\n%s\n%s", stdout, stderr)
	}
	if !strings.Contains(stderr, "could not be read") {
		t.Errorf("the error should say the remote refs were unknown:\n%s", stderr)
	}
	if strings.Contains(stderr, "not on origin") || strings.Contains(stderr, "resumable release candidate") {
		t.Errorf("a failed listing was reported as absent tags:\n%s", stderr)
	}
	if f.releaseState("v2.1.0") != nil {
		t.Error("an unknown remote state created a release")
	}
	if f.remoteTagCommit("v2.1.0") != "" {
		t.Error("an unknown remote state published a ref")
	}

	// --check reports the same condition as an unfinished check, never as drift.
	stdout, stderr, code = f.publish(over, "--check")
	if code != 2 {
		t.Fatalf("check with an unreadable remote = %d, want 2\n%s\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout+stderr, "could not be completed") {
		t.Errorf("check must name the unanswered remote checks:\n%s\n%s", stdout, stderr)
	}
}

// TestPublishShAssetMismatchStops verifies immutability: an existing asset whose
// bytes disagree with the manifest is drift to report, never something to
// overwrite.
func TestPublishShAssetMismatchStops(t *testing.T) {
	f := newReleaseFixture(t)
	if _, stderr, code := f.publish(nil); code != 0 {
		t.Fatalf("first publish failed: %s", stderr)
	}

	corrupt := filepath.Join(f.state, "assets", "zop-linux-amd64")
	if err := os.WriteFile(corrupt, []byte("not the published bytes"), 0o755); err != nil {
		t.Fatal(err)
	}
	doc := f.releaseState("v2.1.0")
	for _, raw := range doc["assets"].([]any) {
		asset := raw.(map[string]any)
		if asset["name"] == "zop-linux-amd64" {
			asset["size"] = len("not the published bytes")
		}
	}
	data, _ := json.Marshal(doc)
	if err := os.WriteFile(filepath.Join(f.state, "releases", "v2.1.0.json"), data, 0o644); err != nil {
		t.Fatal(err)
	}

	stdout, stderr, code := f.publish(nil, "--only", "v2.1.0", "--no-fetch")
	if code == 0 {
		t.Fatalf("a corrupted asset must stop the run:\n%s\n%s", stdout, stderr)
	}
	if !strings.Contains(stderr, "did not verify") && !strings.Contains(stderr, "does not match") {
		t.Errorf("the error should name the verification failure:\n%s", stderr)
	}
	if data, err := os.ReadFile(corrupt); err != nil || string(data) != "not the published bytes" {
		t.Error("the corrupted asset was overwritten")
	}
}

// TestPublishShGateFailureLeavesRefsAndResumes verifies the candidate rule: a
// failing gate publishes nothing, and the rerun resumes the same local candidate
// instead of cutting a second version.
func TestPublishShGateFailureLeavesRefsAndResumes(t *testing.T) {
	f := newReleaseFixture(t)

	stdout, stderr, code := f.publish([]string{"FAKE_GATE=fail"})
	if code == 0 {
		t.Fatalf("a failing gate must fail the run:\n%s", stdout)
	}
	if f.remoteTagCommit("v2.1.0") != "" {
		t.Error("a failing gate published the tag")
	}
	if got := f.remoteMain(); got != f.git("rev-parse", "refs/remotes/origin/main") {
		t.Errorf("origin/main moved despite a failing gate")
	}
	localCandidate := f.git("rev-parse", "--verify", "--quiet", "refs/tags/v2.1.0^{commit}")
	if localCandidate == "" {
		t.Fatal("the local candidate tag should stay for a resumable rerun")
	}
	if !strings.Contains(stderr, "candidate") {
		t.Errorf("the failure should say the candidate is local:\n%s", stderr)
	}

	if _, stderr, code := f.publish(nil); code != 0 {
		t.Fatalf("resuming the candidate failed: %s", stderr)
	}
	if got := f.remoteTagCommit("v2.1.0"); got != localCandidate {
		t.Errorf("resumed tag published %q, want the candidate %q", got, localCandidate)
	}
	if f.git("tag", "--list", "v2.2.0") != "" {
		t.Error("the resume cut a second version")
	}
}

// TestPublishShCheckExitContract verifies the documented statuses: 0 when
// synchronized, 1 when work is pending, 2 when a check could not be completed.
func TestPublishShCheckExitContract(t *testing.T) {
	f := newReleaseFixture(t)

	t.Run("pending", func(t *testing.T) {
		stdout, stderr, code := f.publish(nil, "--check")
		if code != 1 {
			t.Fatalf("check with pending work = %d, want 1\n%s\n%s", code, stdout, stderr)
		}
		if !strings.Contains(stdout+stderr, "Commits needing a release") {
			t.Errorf("check did not report the pending work:\n%s\n%s", stdout, stderr)
		}
	})

	t.Run("unchecked remote", func(t *testing.T) {
		stdout, stderr, code := f.publish(nil, "--check", "--no-fetch")
		if code != 2 {
			t.Fatalf("check without remote inspection = %d, want 2\n%s\n%s", code, stdout, stderr)
		}
		if !strings.Contains(stdout+stderr, "not inspected") {
			t.Errorf("check must name the checks it did not run:\n%s\n%s", stdout, stderr)
		}
	})

	t.Run("synchronized", func(t *testing.T) {
		if _, stderr, code := f.publish(nil); code != 0 {
			t.Fatalf("publish failed: %s", stderr)
		}
		stdout, stderr, code := f.publish(nil, "--check")
		if code != 0 {
			t.Fatalf("check after publishing = %d, want 0\n%s\n%s", code, stdout, stderr)
		}
	})
}

// expectedReleaseAssets mirrors scripts/lib/publish-common.sh pr_expected_assets.
func expectedReleaseAssets() []string {
	var names []string
	for _, arch := range []string{"amd64", "arm64"} {
		for _, suffix := range []string{"", "-whisperonly", "-novoice"} {
			name := fmt.Sprintf("zop-linux-%s%s", arch, suffix)
			names = append(names, name, name+".sha256")
		}
	}
	names = append(names, "zop-android-arm64.apk", "zop-android-arm64.apk.sha256")
	return names
}

// stageArtifacts runs the fake artifact builder into dist/<version>/.
func (f *releaseFixture) stageArtifacts(version string) {
	f.t.Helper()
	out := filepath.Join(f.root, "dist", version)
	cmd := exec.Command(filepath.Join(f.bin, "build-dist.sh"), version, out)
	cmd.Env = f.env
	if outBytes, err := cmd.CombinedOutput(); err != nil {
		f.t.Fatalf("staging artifacts failed: %v\n%s", err, outBytes)
	}
}

// commitRelease creates a valid release commit and annotated tag on main,
// pushed to origin, so --only / --prebuilt have something to publish.
func (f *releaseFixture) commitRelease(version string) {
	f.t.Helper()
	writeFile(f.t, filepath.Join(f.root, "CHANGELOG.md"),
		"# Changelog\n\n## "+version+" (2025-01-02)\n\n- test release\n\n## v2.0.0 (2025-01-01)\n\n- Initial release\n")
	f.git("add", "-A")
	f.git("commit", "-q", "-m", "chore: release "+version)
	f.git("tag", "-a", version, "-m", "Release "+version)
	f.git("push", "-q", "origin", "main", "refs/tags/"+version)
}

func writeFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

func copyTree(t *testing.T, src, dst string) {
	t.Helper()
	err := filepath.Walk(src, func(path string, info os.FileInfo, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if info.IsDir() {
			return os.MkdirAll(target, 0o755)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		mode := info.Mode()
		if runtime.GOOS == "windows" {
			mode = 0o644
		}
		return os.WriteFile(target, data, mode)
	})
	if err != nil {
		t.Fatalf("copying %s failed: %v", src, err)
	}
}

func findProjectRoot(t *testing.T) string {
	t.Helper()
	dir, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	for {
		if _, err := os.Stat(filepath.Join(dir, "go.mod")); err == nil {
			return dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	t.Fatal("go.mod not found")
	return ""
}
