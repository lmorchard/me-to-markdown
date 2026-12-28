package cmd

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestPromptKeyWithEnvReusesExistingEnvFile(t *testing.T) {
	envPath := filepath.Join(t.TempDir(), "env")
	if err := os.WriteFile(envPath, []byte("YOUTUBE_CLIENT_ID=id-123\nYOUTUBE_CLIENT_SECRET=sec-456\nEMPTY_KEY=\n"), 0o600); err != nil {
		t.Fatalf("write env file: %v", err)
	}

	if !hasEnvConfig(envPath, "YOUTUBE_CLIENT_ID") {
		t.Fatal("expected hasEnvConfig to find YOUTUBE_CLIENT_ID")
	}
	if hasEnvConfig(envPath, "EMPTY_KEY") {
		t.Fatal("expected hasEnvConfig to ignore empty value")
	}
	if hasEnvConfig(envPath, "MISSING_KEY") {
		t.Fatal("expected hasEnvConfig to return false for missing key")
	}

	// Empty stdin ensures promptKeyWithEnv does not read/prompt when force=false.
	in := bufio.NewReader(strings.NewReader(""))
	got, err := promptKeyWithEnv(in, envPath, "YOUTUBE_CLIENT_ID", "YouTube Client ID: ", false, false)
	if err != nil {
		t.Fatalf("promptKeyWithEnv skipped unexpectedly errored: %v", err)
	}
	if got != "" {
		t.Fatalf("expected empty update when skipped, got %q", got)
	}

	got, err = promptOrReuse(in, envPath, "YOUTUBE_CLIENT_SECRET", "YouTube Client secret: ", false, true)
	if err != nil {
		t.Fatalf("promptOrReuse failed: %v", err)
	}
	if got != "sec-456" {
		t.Fatalf("expected existing secret to be reused, got %q", got)
	}

	// With force=true, it must prompt for a new value.
	inForce := bufio.NewReader(strings.NewReader("new-id-789\n"))
	got, err = promptKeyWithEnv(inForce, envPath, "YOUTUBE_CLIENT_ID", "YouTube Client ID: ", true, false)
	if err != nil {
		t.Fatalf("promptKeyWithEnv force failed: %v", err)
	}
	if got != "new-id-789" {
		t.Fatalf("expected prompted value with force=true, got %q", got)
	}
}
