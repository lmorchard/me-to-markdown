package youtube

import (
	"bytes"
	"context"
	"database/sql"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/lmorchard/me-to-markdown/internal/model"
	"github.com/lmorchard/me-to-markdown/internal/store"
)

func TestYouTubeRenderMarkdown(t *testing.T) {
	s := &Source{}
	items := []model.Item{
		{
			ID:        "youtube:dQw4w9WgXcQ",
			Source:    "youtube",
			Timestamp: time.Date(2026, 11, 15, 9, 0, 0, 0, time.UTC),
			Title:     "Never Gonna Give You Up",
			URL:       "https://www.youtube.com/watch?v=dQw4w9WgXcQ",
			Metadata: map[string]any{
				"video_id":      "dQw4w9WgXcQ",
				"channel_title": "Rick Astley",
			},
		},
	}

	var buf bytes.Buffer
	if err := s.RenderMarkdown(&buf, items); err != nil {
		t.Fatalf("RenderMarkdown failed: %v", err)
	}

	out := buf.String()
	if !strings.Contains(out, "**[Never Gonna Give You Up](https://www.youtube.com/watch?v=dQw4w9WgXcQ)** by Rick Astley (`dQw4w9WgXcQ`)") {
		t.Errorf("unexpected output: %s", out)
	}
}

func TestYouTubeGetTokenPrefersNewerLegacyToken(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	legacyDir := filepath.Join(home, ".local", "state", "youtube-to-markdown")
	if err := os.MkdirAll(legacyDir, 0o700); err != nil {
		t.Fatalf("mkdir legacyDir: %v", err)
	}

	legacyDB, err := sql.Open("sqlite", filepath.Join(legacyDir, "state.db"))
	if err != nil {
		t.Fatalf("open legacyDB: %v", err)
	}
	defer func() { _ = legacyDB.Close() }()

	if _, err := legacyDB.Exec(`CREATE TABLE kv (key TEXT PRIMARY KEY, value TEXT);`); err != nil {
		t.Fatalf("create kv table: %v", err)
	}
	newerExpiry := time.Now().Add(45 * time.Minute).UTC().Format(time.RFC3339)
	for k, v := range map[string]string{
		"youtube.access_token":  "fresh-legacy-access",
		"youtube.refresh_token": "fresh-legacy-refresh",
		"youtube.token_type":    "Bearer",
		"youtube.scope":         "readonly",
		"youtube.expires_at":    newerExpiry,
	} {
		if _, err := legacyDB.Exec(`INSERT INTO kv (key, value) VALUES (?, ?);`, k, v); err != nil {
			t.Fatalf("insert kv %s: %v", k, err)
		}
	}

	ctx := context.Background()
	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Seed exhaust store with an older expired token.
	if err := st.SetAuthToken(ctx, store.AuthToken{
		Source:       "youtube",
		AccessToken:  "stale-access",
		RefreshToken: "stale-refresh",
		ExpiresAt:    time.Now().Add(-24 * time.Hour).UTC(),
	}); err != nil {
		t.Fatalf("seed stale token: %v", err)
	}

	s := &Source{}
	got, err := s.getToken(ctx, st, map[string]string{})
	if err != nil {
		t.Fatalf("getToken failed: %v", err)
	}
	if got != "fresh-legacy-access" {
		t.Fatalf("expected fresh-legacy-access, got %q", got)
	}

	// Verify exhaust store was updated too.
	stored, err := st.GetAuthToken(ctx, "youtube")
	if err != nil {
		t.Fatalf("GetAuthToken failed: %v", err)
	}
	if stored == nil || stored.RefreshToken != "fresh-legacy-refresh" {
		t.Fatalf("expected exhaust store to sync fresh legacy token, got %+v", stored)
	}
}
