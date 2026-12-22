//go:build tts

package tts

import (
	"archive/tar"
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// makeTar builds an in-memory tar archive from name->content entries.
// A nil content value creates a directory entry. Entries are written in
// sorted order for determinism.
func makeTar(t *testing.T, entries map[string][]byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	names := make([]string, 0, len(entries))
	for n := range entries {
		names = append(names, n)
	}
	sortStrings(names)
	for _, name := range names {
		content := entries[name]
		if content == nil {
			if err := tw.WriteHeader(&tar.Header{
				Name:     name,
				Typeflag: tar.TypeDir,
				Mode:     0o755,
			}); err != nil {
				t.Fatalf("writing dir header: %v", err)
			}
			continue
		}
		if err := tw.WriteHeader(&tar.Header{
			Name:     name,
			Typeflag: tar.TypeReg,
			Mode:     0o644,
			Size:     int64(len(content)),
		}); err != nil {
			t.Fatalf("writing file header: %v", err)
		}
		if _, err := tw.Write(content); err != nil {
			t.Fatalf("writing file body: %v", err)
		}
	}
	if err := tw.Close(); err != nil {
		t.Fatalf("closing tar: %v", err)
	}
	return buf.Bytes()
}

func sortStrings(s []string) {
	for i := 1; i < len(s); i++ {
		for j := i; j > 0 && s[j] < s[j-1]; j-- {
			s[j], s[j-1] = s[j-1], s[j]
		}
	}
}

func TestSafeJoinIn(t *testing.T) {
	tests := []struct {
		name    string
		dest    string
		entry   string
		wantErr bool
	}{
		{"plain file", "/dest", "model/file.txt", false},
		{"nested dirs", "/dest", "a/b/c", false},
		{"dot path", "/dest", "./model/file.txt", false},
		{"traversal escape", "/dest", "../evil.txt", true},
		{"deep traversal escape", "/dest", "model/../../../evil.txt", true},
		{"absolute path", "/dest", "/etc/passwd", true},
		{"empty name", "/dest", "", true},
		{"dest itself", "/dest", ".", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := safeJoinIn(tc.dest, tc.entry)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("safeJoinIn(%q, %q) = %q, want error", tc.dest, tc.entry, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("safeJoinIn(%q, %q) unexpected error: %v", tc.dest, tc.entry, err)
			}
			cleanDest := filepath.Clean(tc.dest)
			if got != cleanDest && !strings.HasPrefix(got, cleanDest+string(os.PathSeparator)) {
				t.Fatalf("safeJoinIn(%q, %q) = %q escapes dest", tc.dest, tc.entry, got)
			}
		})
	}
}

func TestExtractTarAcceptsNormalEntries(t *testing.T) {
	dest := t.TempDir()
	data := makeTar(t, map[string][]byte{
		"model/":               nil,
		"model/tokens.txt":     []byte("token data"),
		"model/sub/a.onnx":     []byte("weights"),
		"model/espeak-ng-data": []byte("data"),
	})
	if err := extractTar(bytes.NewReader(data), dest); err != nil {
		t.Fatalf("extractTar: %v", err)
	}
	for _, p := range []string{
		filepath.Join(dest, "model", "tokens.txt"),
		filepath.Join(dest, "model", "sub", "a.onnx"),
		filepath.Join(dest, "model", "espeak-ng-data"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("expected extracted file %s: %v", p, err)
		}
	}
	got, err := os.ReadFile(filepath.Join(dest, "model", "tokens.txt"))
	if err != nil || string(got) != "token data" {
		t.Errorf("tokens.txt content = %q, err=%v; want \"token data\"", got, err)
	}
}

func TestExtractTarRejectsTraversal(t *testing.T) {
	dest := t.TempDir()
	parent := filepath.Dir(dest)

	data := makeTar(t, map[string][]byte{
		"model/ok.txt":            []byte("fine"),
		"../zop-zip-slip-canary":  []byte("escaped"),
		"model/../../outside.txt": []byte("escaped too"),
	})

	err := extractTar(bytes.NewReader(data), dest)
	if err == nil {
		t.Fatal("extractTar with traversal entries: want error, got nil")
	}
	if !strings.Contains(err.Error(), "escapes destination") {
		t.Fatalf("error = %v, want traversal rejection message", err)
	}
	for _, escaped := range []string{
		filepath.Join(parent, "zop-zip-slip-canary"),
		filepath.Join(parent, "outside.txt"),
	} {
		if _, statErr := os.Stat(escaped); statErr == nil {
			t.Fatalf("Zip Slip: canary file created outside dest at %s", escaped)
		}
	}
}

func TestExtractTarOverwritesExistingFile(t *testing.T) {
	dest := t.TempDir()
	existing := filepath.Join(dest, "model", "tokens.txt")
	if err := os.MkdirAll(filepath.Dir(existing), 0o755); err != nil {
		t.Fatal(err)
	}
	longer := strings.Repeat("x", 200)
	if err := os.WriteFile(existing, []byte(longer), 0o644); err != nil {
		t.Fatal(err)
	}

	data := makeTar(t, map[string][]byte{
		"model/tokens.txt": []byte("short"),
	})
	if err := extractTar(bytes.NewReader(data), dest); err != nil {
		t.Fatalf("extractTar overwrite: %v", err)
	}
	got, err := os.ReadFile(existing)
	if err != nil || string(got) != "short" {
		t.Errorf("tokens.txt after overwrite = %q (len %d), err=%v; want \"short\"", got, len(got), err)
	}
}

func TestExtractTarSkipsSymlinks(t *testing.T) {
	dest := t.TempDir()
	link := filepath.Join(filepath.Dir(dest), "zop-symlink-canary")
	os.RemoveAll(link)
	defer os.RemoveAll(link)

	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	if err := tw.WriteHeader(&tar.Header{
		Name:     "model/link",
		Typeflag: tar.TypeSymlink,
		Linkname: link,
		Mode:     0o777,
	}); err != nil {
		t.Fatalf("symlink header: %v", err)
	}
	tw.Close()

	if err := extractTar(bytes.NewReader(buf.Bytes()), dest); err != nil {
		t.Fatalf("symlink entries should be skipped without error, got: %v", err)
	}
	if _, statErr := os.Lstat(filepath.Join(dest, "model", "link")); statErr == nil {
		t.Error("symlink entry was extracted; want skipped")
	}
}

func TestInstallModelArchiveStagesAndInstallsAtomically(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "models")
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}

	tarData := makeTar(t, map[string][]byte{
		"test-model/":           nil,
		"test-model/model.onnx": []byte("weights"),
		"test-model/tokens.txt": []byte("tokens"),
	})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(tarData)
	}))
	defer srv.Close()

	resp, err := http.Get(srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	if err := installFromTar(resp.Body, path); err != nil {
		t.Fatalf("installFromTar: %v", err)
	}
	for _, p := range []string{
		filepath.Join(path, "test-model", "model.onnx"),
		filepath.Join(path, "test-model", "tokens.txt"),
	} {
		if _, err := os.Stat(p); err != nil {
			t.Errorf("expected installed model file %s: %v", p, err)
		}
	}
	got, err := os.ReadFile(filepath.Join(path, "test-model", "tokens.txt"))
	if err != nil || string(got) != "tokens" {
		t.Errorf("tokens.txt = %q, err=%v; want \"tokens\"", got, err)
	}

	// No staging leftovers may remain.
	entries, _ := os.ReadDir(path)
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), ".download-") {
			t.Errorf("staging directory left behind: %s", e.Name())
		}
	}
}

func TestInstallModelArchiveReplacesStalePartialInstall(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "models")

	// Simulate a stale partial install left by an older interrupted run:
	// the model dir exists but contains junk instead of the real files.
	stale := filepath.Join(path, "test-model")
	if err := os.MkdirAll(stale, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(stale, "old-partial.txt"), []byte("stale"), 0o644); err != nil {
		t.Fatal(err)
	}

	tarData := makeTar(t, map[string][]byte{
		"test-model/":           nil,
		"test-model/model.onnx": []byte("weights"),
	})
	if err := installFromTar(bytes.NewReader(tarData), path); err != nil {
		t.Fatalf("installFromTar: %v", err)
	}
	if _, err := os.Stat(filepath.Join(stale, "old-partial.txt")); err == nil {
		t.Error("stale partial file survived reinstall; want replaced")
	}
	if _, err := os.Stat(filepath.Join(stale, "model.onnx")); err != nil {
		t.Errorf("expected fresh install at %s: %v", filepath.Join(stale, "model.onnx"), err)
	}
}

func TestInstallModelArchiveFailureLeavesNoPartialState(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "models")
	if err := os.MkdirAll(path, 0o700); err != nil {
		t.Fatal(err)
	}

	// Archive with a large file; cut well inside its data block so extraction
	// fails mid-entry.
	full := makeTar(t, map[string][]byte{
		"test-model/":           nil,
		"test-model/model.onnx": bytes.Repeat([]byte("w"), 16*1024),
	})
	truncated := full[:len(full)-1300] // past the 1KB trailer, into file data

	if err := installFromTar(bytes.NewReader(truncated), path); err == nil {
		t.Fatal("installFromTar with truncated archive: want error, got nil")
	}
	entries, _ := os.ReadDir(path)
	if len(entries) != 0 {
		names := make([]string, 0, len(entries))
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Errorf("failed install left state behind: %v", names)
	}
}
