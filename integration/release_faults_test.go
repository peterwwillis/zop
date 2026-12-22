package integration

// Failure-path tests for the release tooling: interrupted uploads, truncated
// artifacts, untrustworthy baselines and partial remote state.
//
// The point is convergence, not coverage: after any interruption, a rerun must
// either reach exactly one verified release or stop with an explicit,
// actionable error, and no published ref, release or asset may be silently
// changed.

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestPublishShRecoversFromLostUploadResponse covers the corruption the manifest
// exists for: the server committed the asset but the client saw the request fail.
// The retry must reuse the same artifact generation and verify the already-present
// bytes, never upload a second generation next to the first.
func TestPublishShRecoversFromLostUploadResponse(t *testing.T) {
	f := newReleaseFixture(t)

	// The first run cuts and pushes, then dies mid-upload.
	stdout, stderr, code := f.publish([]string{"FAKE_FAIL=drop-after-upload"})
	if code == 0 {
		t.Fatalf("an interrupted upload must fail the run:\n%s\n%s", stdout, stderr)
	}
	if f.remoteTagCommit("v2.1.0") == "" {
		t.Fatal("the run should have published the refs before uploading")
	}

	// Exactly one asset made it, and the release is incomplete.
	names := f.assetNames("v2.1.0")
	if len(names) != 1 {
		t.Fatalf("expected one committed asset after the dropped response, got %v", names)
	}
	committed := names[0]

	// The rerun converges without a second generation.
	if _, stderr, code := f.publish(nil); code != 0 {
		t.Fatalf("the rerun did not converge: %s", stderr)
	}
	names = f.assetNames("v2.1.0")
	if len(names) != 15 {
		t.Fatalf("after convergence the release has %d assets, want 15: %v", len(names), names)
	}

	// The asset that survived the crash holds the same bytes the manifest
	// records, so the artifact and its checksum came from one build.
	manifest, err := os.ReadFile(filepath.Join(f.root, "dist", "v2.1.0", "expected-manifest.json"))
	if err != nil {
		t.Fatalf("no expected manifest: %v", err)
	}
	if !strings.Contains(string(manifest), committed) {
		t.Errorf("the committed asset %q is not in the manifest:\n%s", committed, manifest)
	}
	local, err := os.ReadFile(filepath.Join(f.root, "dist", "v2.1.0", committed))
	if err != nil {
		t.Fatalf("no staged copy of %q: %v", committed, err)
	}
	remote, err := os.ReadFile(filepath.Join(f.state, "assets", committed))
	if err != nil {
		t.Fatal(err)
	}
	if string(local) != string(remote) {
		t.Error("the surviving remote asset differs from the staged generation the manifest describes")
	}
}

// TestPublishShRejectsTruncatedArtifact verifies a build that produced a partial
// file stops the run before any ref is published: the checksum no longer matches
// the artifact, and that is exactly the mixed-generation corruption to prevent.
func TestPublishShRejectsTruncatedArtifact(t *testing.T) {
	f := newReleaseFixture(t)

	stdout, stderr, code := f.publish([]string{"FAKE_BUILD_DIST=truncate"})
	if code == 0 {
		t.Fatalf("a truncated artifact must fail the run:\n%s", stdout)
	}
	if !strings.Contains(stderr, "hash") && !strings.Contains(stderr, "verify") && !strings.Contains(stdout, "hash") {
		t.Errorf("the error should name the integrity failure:\nstderr:\n%s\nstdout:\n%s", stderr, stdout)
	}
	if f.remoteTagCommit("v2.1.0") != "" {
		t.Error("a truncated artifact still published the ref")
	}
	if f.releaseState("v2.1.0") != nil {
		t.Error("a truncated artifact still created a release")
	}
}

// TestPublishShRefusesUntrustworthyBaseline verifies that tags outside the
// release line cannot pick the next public version: a local-only tag, and a tag
// on an unrelated branch, are reported and stop the run rather than silently
// producing a surprising version.
func TestPublishShRefusesUntrustworthyBaseline(t *testing.T) {
	t.Run("local-only tag", func(t *testing.T) {
		f := newReleaseFixture(t)
		f.git("tag", "-a", "v99.0.0", "-m", "not a release")

		stdout, stderr, code := f.publish(nil)
		if code == 0 {
			t.Fatalf("a local-only v99.0.0 tag must stop the run:\n%s", stdout)
		}
		if !strings.Contains(stderr, "v99.0.0") {
			t.Errorf("the error should name the offending tag:\n%s", stderr)
		}
		if f.remoteTagCommit("v2.1.0") != "" || f.remoteTagCommit("v99.0.0") != "" {
			t.Error("an untrustworthy baseline still published a ref")
		}
	})

	t.Run("tag on an unrelated branch", func(t *testing.T) {
		f := newReleaseFixture(t)

		f.git("checkout", "-q", "-b", "side", "v2.0.0^{commit}")
		writeFile(t, filepath.Join(f.root, "side.txt"), "side work\n")
		f.git("add", "-A")
		f.git("commit", "-q", "-m", "feat: side work")
		f.git("tag", "-a", "v2.5.0", "-m", "Release v2.5.0")
		f.git("push", "-q", "origin", "side", "refs/tags/v2.5.0")
		f.git("checkout", "-q", "main")

		stdout, stderr, code := f.publish(nil)
		if code == 0 {
			t.Fatalf("a tag outside the main line must stop the run:\n%s", stdout)
		}
		if !strings.Contains(stderr, "v2.5.0") || !strings.Contains(stderr, "origin/main") {
			t.Errorf("the error should explain that v2.5.0 is not on the release line:\n%s", stderr)
		}
		if f.remoteTagCommit("v2.1.0") != "" {
			t.Error("the untrustworthy tag still selected a version")
		}
	})
}

// TestPublishShIgnoresMalformedTags verifies a release-looking but malformed tag
// is reported and ignored rather than used as a baseline.
func TestPublishShIgnoresMalformedTags(t *testing.T) {
	f := newReleaseFixture(t)
	f.git("tag", "v2.6")

	stdout, stderr, code := f.publish(nil, "--check")
	if code != 1 {
		t.Fatalf("check with pending work = %d, want 1\n%s\n%s", code, stdout, stderr)
	}
	if !strings.Contains(stdout+stderr, "v2.6") {
		t.Errorf("the malformed tag should be reported:\n%s\n%s", stdout, stderr)
	}
	if !strings.Contains(stdout, "v2.1.0") {
		t.Errorf("the next version should still be v2.1.0, not something derived from v2.6:\n%s", stdout)
	}

	if _, stderr, code := f.publish(nil); code != 0 {
		t.Fatalf("a malformed tag should be reported, not fatal: %s", stderr)
	}
	if f.remoteTagCommit("v2.1.0") == "" {
		t.Error("publishing did not proceed past the malformed tag")
	}
}

// TestPublishShOnlyRefusesMismatchedSource verifies `--only` back-fill checks the
// declared version against the tag's actual commit: a tag that does not point at
// a release commit is refused before anything is built or uploaded.
func TestPublishShOnlyRefusesMismatchedSource(t *testing.T) {
	f := newReleaseFixture(t)

	head := f.git("rev-parse", "HEAD")
	f.git("tag", "-a", "v2.2.0", "-m", "Release v2.2.0", head)
	f.git("push", "-q", "origin", "refs/tags/v2.2.0")

	stdout, stderr, code := f.publish(nil, "--only", "v2.2.0")
	if code == 0 {
		t.Fatalf("back-filling a tag that is not a release commit must fail:\n%s", stdout)
	}
	if !strings.Contains(stderr, "release commit") {
		t.Errorf("the error should say the tag is not a release commit:\n%s", stderr)
	}
	if f.releaseState("v2.2.0") != nil {
		t.Error("a mismatched --only created a release")
	}

	if _, stderr, code := f.publish(nil, "--only", "v9.9.9"); code == 0 {
		t.Fatalf("--only with an unknown version must fail: %s", stderr)
	}
}

// TestPublishShSecondPublisherConverges simulates a teammate publishing the same
// release from another clone: the second publisher observes the verified state
// and publishes nothing new.
func TestPublishShSecondPublisherConverges(t *testing.T) {
	first := newReleaseFixture(t)
	if _, stderr, code := first.publish(nil); code != 0 {
		t.Fatalf("first publisher failed: %s", stderr)
	}

	second := &releaseFixture{t: t}
	base := t.TempDir()
	second.root = filepath.Join(base, "repo")
	second.origin = first.origin
	second.state = filepath.Join(base, "forge")
	second.bin = first.bin
	second.env = append([]string{}, first.env...)
	for _, dir := range []string{second.root, second.state} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	second.env = append(second.env, "FAKE_STATE="+first.state)
	second.gitIn(filepath.Dir(second.root), "clone", first.origin, second.root)
	second.git("config", "user.email", "test@test.com")
	second.git("config", "user.name", "Test")

	stdout, stderr, code := second.publish(nil)
	if code != 0 {
		t.Fatalf("second publisher failed instead of converging: %s\n%s", stdout, stderr)
	}
	if !strings.Contains(stdout, "Nothing to publish") {
		t.Errorf("second publisher should find nothing to do:\n%s", stdout)
	}
	if got := len(first.assetNames("v2.1.0")); got != 15 {
		t.Errorf("assets were duplicated by the second publisher: %d", got)
	}
}
