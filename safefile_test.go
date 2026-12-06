package safefile

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestOpen(t *testing.T) {
	base := t.TempDir()
	dir := filepath.Join(base, "uploads")
	if err := os.MkdirAll(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	mustWrite(t, filepath.Join(dir, "ok.csv"), "a,b\n")
	mustWrite(t, filepath.Join(dir, "sub", "nested.csv"), "c,d\n")
	mustWrite(t, filepath.Join(base, "secret.txt"), "secret\n")
	if err := os.Symlink(filepath.Join(base, "secret.txt"), filepath.Join(dir, "escape.csv")); err != nil {
		t.Fatal(err)
	}

	for _, name := range []string{"ok.csv", "sub/nested.csv", "sub/../ok.csv"} {
		f, err := Open(dir, name)
		if err != nil {
			t.Errorf("Open(%q): %v", name, err)
			continue
		}
		b, _ := io.ReadAll(f)
		f.Close()
		if len(b) == 0 {
			t.Errorf("Open(%q): empty read", name)
		}
	}

	for _, name := range []string{
		"../secret.txt",
		"sub/../../secret.txt",
		filepath.Join(base, "secret.txt"),
		"escape.csv", // symlink out of the root
		"missing.csv",
	} {
		if f, err := Open(dir, name); err == nil {
			f.Close()
			t.Errorf("Open(%q): want error, got file", name)
		}
	}

	if _, err := Open(dir, "sub"); !errors.Is(err, ErrNotRegular) {
		t.Errorf("Open(dir): got %v, want ErrNotRegular", err)
	}
}

func mustWrite(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}
