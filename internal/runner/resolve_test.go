package runner

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// isolate gives each test its own $PATH and $XDG_DATA_HOME so resolution
// cannot accidentally find a real *-to-markdown binary on the developer's
// machine, and the managed-directory assertions are deterministic.
func isolate(t *testing.T) (pathDir, managedDir string) {
	t.Helper()
	pathDir = t.TempDir()
	xdg := t.TempDir()
	t.Setenv("PATH", pathDir)
	t.Setenv("XDG_DATA_HOME", xdg)
	return pathDir, filepath.Join(xdg, "me-to-markdown", "bin")
}

// writeExecutable drops an executable stub so LookPath and Stat both succeed.
func writeExecutable(t *testing.T, dir, name string) string {
	t.Helper()
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir %s: %v", dir, err)
	}
	p := filepath.Join(dir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
		t.Fatalf("write %s: %v", p, err)
	}
	return p
}

func TestResolveFindsBinaryOnPath(t *testing.T) {
	pathDir, _ := isolate(t)
	writeExecutable(t, pathDir, "youtube-to-markdown")

	got, source, err := Resolve("youtube-to-markdown")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if source != SourcePath {
		t.Errorf("source = %q, want %q", source, SourcePath)
	}
	if filepath.Base(got) != "youtube-to-markdown" {
		t.Errorf("path = %q, want the PATH stub", got)
	}
}

func TestResolveFallsBackToManagedDir(t *testing.T) {
	_, managedDir := isolate(t)
	want := writeExecutable(t, managedDir, "pocketcasts-to-markdown")

	got, source, err := Resolve("pocketcasts-to-markdown")
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if source != SourceManaged {
		t.Errorf("source = %q, want %q", source, SourceManaged)
	}
	if got != want {
		t.Errorf("path = %q, want %q", got, want)
	}
}

// The not-found error used to say "run `me-to-markdown install`", a command
// that is now a stub. A missing sibling binary must instead say what was
// missing and where it was looked for.
func TestResolveNotFoundNamesBinaryAndPath(t *testing.T) {
	_, managedDir := isolate(t)

	_, _, err := Resolve("spotify-to-markdown")
	if err == nil {
		t.Fatal("expected an error for a binary that exists nowhere")
	}

	msg := err.Error()
	for _, want := range []string{"spotify-to-markdown", "$PATH", managedDir} {
		if !strings.Contains(msg, want) {
			t.Errorf("error %q does not mention %q", msg, want)
		}
	}
	if strings.Contains(msg, "me-to-markdown install") {
		t.Errorf("error still points at the stub install command: %q", msg)
	}
}

// A directory named like the binary must not be mistaken for the binary.
func TestResolveIgnoresDirectoryInManagedDir(t *testing.T) {
	_, managedDir := isolate(t)
	if err := os.MkdirAll(filepath.Join(managedDir, "youtube-to-markdown"), 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	if _, _, err := Resolve("youtube-to-markdown"); err == nil {
		t.Fatal("expected an error when only a directory matches the binary name")
	}
}
