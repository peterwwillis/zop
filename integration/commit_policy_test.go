package integration

// Conformance suite for the commit policy. The hook and the release planner share
// one implementation (scripts/lib/commit-policy.sh), and this table proves they
// agree: the same subjects are pushed through the hook (as a command, the way git
// invokes it) and through the planner's classification, and both have to reach
// the documented answer.
//
// The bug this pins shut was a hook that accepted `docs!: ...` while the planner
// classified it as a patch, so a breaking change could ship as a patch bump.

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

type policyCase struct {
	subject  string
	breaking bool // message carries a BREAKING CHANGE paragraph
	allowed  bool // the hook accepts the commit
	classify string
}

func TestCommitPolicyConformance(t *testing.T) {
	requireReleaseDeps(t)
	root := findProjectRoot(t)
	hook := filepath.Join(root, "scripts", "hooks", "commit-msg")
	lib := filepath.Join(root, "scripts", "lib", "commit-policy.sh")

	cases := []policyCase{
		// Ordinary types.
		{subject: "feat: add a thing", allowed: true, classify: "minor"},
		{subject: "feat(cli): add a thing", allowed: true, classify: "minor"},
		{subject: "fix: repair a thing", allowed: true, classify: "patch"},
		{subject: "fix(store): repair a thing", allowed: true, classify: "patch"},
		{subject: "docs: explain a thing", allowed: true, classify: "patch"},
		{subject: "chore: tidy a thing", allowed: true, classify: "patch"},
		{subject: "refactor: rearrange", allowed: true, classify: "patch"},
		{subject: "test: cover a thing", allowed: true, classify: "patch"},
		{subject: "ci: change the pipeline", allowed: true, classify: "patch"},
		{subject: "build: change the build", allowed: true, classify: "patch"},
		{subject: "perf: speed up", allowed: true, classify: "patch"},
		{subject: "style: reformat", allowed: true, classify: "patch"},
		{subject: "revert: undo a thing", allowed: true, classify: "patch"},

		// Breaking forms: every recognised type, not just feat/fix.
		{subject: "feat!: break the API", breaking: true, allowed: true, classify: "major"},
		{subject: "fix!: break the API", breaking: true, allowed: true, classify: "major"},
		{subject: "docs!: break the API", breaking: true, allowed: true, classify: "major"},
		{subject: "chore!: break the API", breaking: true, allowed: true, classify: "major"},
		{subject: "refactor(cli)!: break the API", breaking: true, allowed: true, classify: "major"},
		{subject: "perf!: break the API", breaking: true, allowed: true, classify: "major"},

		// '!' without the paragraph is refused at commit time, and the planner
		// must classify it the same way it classifies any major.
		{subject: "feat!: break the API without explaining", breaking: false, allowed: false, classify: "major"},

		// Malformed: empty scope, missing summary, bare prose, unknown type.
		{subject: "feat(): empty scope", allowed: false, classify: "unknown"},
		{subject: "feat: ", allowed: false, classify: "unknown"},
		{subject: "just some prose", allowed: false, classify: "unknown"},
		{subject: "wip: not a recognised type", allowed: false, classify: "unknown"},
		{subject: "Feat: capitalised type", allowed: false, classify: "unknown"},

		// Git's own subjects and release commits are skipped, and accepted.
		{subject: "Merge branch 'main' into feature", allowed: true, classify: "skip"},
		{subject: "Revert \"feat: add a thing\"", allowed: true, classify: "skip"},
		{subject: "fixup! feat: add a thing", allowed: true, classify: "skip"},
		{subject: "squash! feat: add a thing", allowed: true, classify: "skip"},
		{subject: "amend! feat: add a thing", allowed: true, classify: "skip"},
		{subject: "chore: release v2.5.0", allowed: true, classify: "skip"},

		// Near-miss release subjects are ordinary work, not release commits.
		{subject: "chore: release notes for v2.5.0", allowed: true, classify: "patch"},
		{subject: "chore: release v2.5", allowed: true, classify: "patch"},
	}

	for _, test := range cases {
		t.Run(test.subject, func(t *testing.T) {
			msgFile := filepath.Join(t.TempDir(), "COMMIT_EDITMSG")
			body := test.subject + "\n"
			if test.breaking {
				body += "\nBREAKING CHANGE: the old call no longer works\n"
			}
			if err := os.WriteFile(msgFile, []byte(body), 0o644); err != nil {
				t.Fatal(err)
			}

			// The hook path: exactly how git invokes it.
			cmd := exec.Command("bash", hook, msgFile)
			out, err := cmd.CombinedOutput()
			accepted := err == nil
			if accepted != test.allowed {
				t.Errorf("hook accepted=%v, want %v for %q\n%s", accepted, test.allowed, test.subject, out)
			}

			// The planner path: the same function the release tooling calls.
			classify := exec.Command("bash", "-c",
				`. "$1"; cp_classify "$2"`, "_", lib, test.subject)
			classifyOut, err := classify.Output()
			if err != nil {
				t.Fatalf("cp_classify failed: %v", err)
			}
			if got := strings.TrimSpace(string(classifyOut)); got != test.classify {
				t.Errorf("classification = %q, want %q for %q", got, test.classify, test.subject)
			}
		})
	}
}

// TestCommitPolicyBumpFolding verifies the release-side folding: major beats
// minor beats patch regardless of order, and an unclassifiable commit is fatal
// rather than silently a patch.
func TestCommitPolicyBumpFolding(t *testing.T) {
	requireReleaseDeps(t)
	root := findProjectRoot(t)
	lib := filepath.Join(root, "scripts", "lib", "publish-common.sh")

	// A helper that builds a repository with the given commit subjects.
	repoWith := func(subjects ...string) string {
		dir := t.TempDir()
		run := func(args ...string) {
			cmd := exec.Command("git", append([]string{"-C", dir}, args...)...)
			cmd.Env = append(os.Environ(),
				"GIT_AUTHOR_NAME=T", "GIT_AUTHOR_EMAIL=t@t.com",
				"GIT_COMMITTER_NAME=T", "GIT_COMMITTER_EMAIL=t@t.com")
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("git %v failed: %v\n%s", args, err, out)
			}
		}
		run("init", "-b", "main")
		run("commit", "--allow-empty", "-m", "chore: initial import")
		for _, subject := range subjects {
			run("commit", "--allow-empty", "-m", subject)
		}
		return dir
	}

	// pr_bump_of reads `git log`, so the subjects are fed through a throwaway
	// repository rather than a mocked git.
	bump := func(dir string) (string, int) {
		cmd := exec.Command("bash", "-c", `. "$1"; cd "$2"; pr_bump_of HEAD`, "_", lib, dir)
		out, err := cmd.CombinedOutput()
		code := 0
		if err != nil {
			if exitErr, ok := err.(*exec.ExitError); ok {
				code = exitErr.ExitCode()
			} else {
				t.Fatalf("bump failed to run: %v", err)
			}
		}
		return strings.TrimSpace(string(out)), code
	}

	tests := []struct {
		name     string
		subjects []string
		want     string
		fatal    bool
	}{
		{name: "patch only", subjects: []string{"fix: a"}, want: "patch"},
		{name: "minor beats patch", subjects: []string{"fix: a", "feat: b"}, want: "minor"},
		{name: "major beats all", subjects: []string{"feat: b", "docs!: c", "fix: a"}, want: "major"},
		{name: "release commits are skipped", subjects: []string{"chore: release v1.0.0", "fix: a"}, want: "patch"},
		{name: "unclassifiable is fatal", subjects: []string{"prose without a type"}, fatal: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			dir := repoWith(test.subjects...)
			got, code := bump(dir)
			if test.fatal {
				if code == 0 {
					t.Fatalf("an unclassifiable commit must fail the bump, got %q", got)
				}
				return
			}
			if code != 0 {
				t.Fatalf("bump failed unexpectedly: %s", got)
			}
			if got != test.want {
				t.Errorf("bump = %q, want %q", got, test.want)
			}
		})
	}
}
