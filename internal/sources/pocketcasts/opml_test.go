package pocketcasts

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/lmorchard/me-to-markdown/internal/store"
)

func TestFetchSubscriptionsAndBatching(t *testing.T) {
	var loginCalls atomic.Int32
	var exportCalls atomic.Int32

	// Build 205 subscriptions to exercise batching (> 200 per request).
	const totalPodcasts = 205
	podcasts := make([]PodcastSubscription, totalPodcasts)
	for i := range totalPodcasts {
		folder := homeGridFolderUUID
		if i < 2 {
			folder = "folder-tech"
		}
		podcasts[i] = PodcastSubscription{
			UUID:         fmt.Sprintf("pod-%03d", i),
			Title:        fmt.Sprintf("Podcast %03d", i),
			URL:          fmt.Sprintf("https://example.com/pod-%03d", i),
			FolderUUID:   folder,
			SortPosition: i,
		}
	}

	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user/login":
			loginCalls.Add(1)
			var req loginRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Fatalf("decode login: %v", err)
			}
			_ = json.NewEncoder(w).Encode(loginResponse{Token: "fresh-token"})
		case "/user/podcast/list":
			if got := r.Header.Get("Authorization"); got == "Bearer stale-token" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			} else if got != "Bearer fresh-token" {
				t.Fatalf("unexpected Authorization header: %q", got)
			}
			_ = json.NewEncoder(w).Encode(SubscriptionList{
				Podcasts: podcasts,
				Folders: []PodcastFolder{
					{FolderUUID: "folder-tech", Name: "Tech", SortPosition: 1},
				},
			})
		default:
			t.Fatalf("unexpected api path: %s", r.URL.Path)
		}
	}))
	defer apiServer.Close()

	refreshServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/import/export_feed_urls" {
			t.Fatalf("unexpected refresh path: %s", r.URL.Path)
		}
		exportCalls.Add(1)
		var req exportFeedURLsRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode export_feed_urls: %v", err)
		}
		if len(req.UUIDs) > exportFeedBatchSize {
			t.Fatalf("batch size %d exceeds max %d", len(req.UUIDs), exportFeedBatchSize)
		}
		res := make(map[string]string, len(req.UUIDs))
		for _, id := range req.UUIDs {
			if id == "pod-204" {
				continue // simulate one missing/private feed
			}
			res[id] = "https://feeds.example.com/" + id + ".xml"
		}
		_ = json.NewEncoder(w).Encode(exportFeedURLsResponse{
			Status: "ok",
			Result: res,
		})
	}))
	defer refreshServer.Close()

	st, err := store.Open(":memory:")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer func() { _ = st.Close() }()

	// Seed a stale cached token to verify 401 refresh-and-retry.
	if err := st.SetAuthToken(context.Background(), store.AuthToken{
		Source:      "pocketcasts",
		AccessToken: "stale-token",
		ExpiresAt:   time.Now().Add(time.Hour),
	}); err != nil {
		t.Fatalf("seed token: %v", err)
	}

	src := &Source{
		BaseURL:    apiServer.URL,
		RefreshURL: refreshServer.URL,
	}
	env := map[string]string{
		"POCKETCASTS_EMAIL":    "user@example.com",
		"POCKETCASTS_PASSWORD": "secret",
	}

	subs, err := src.FetchSubscriptions(context.Background(), st, env)
	if err != nil {
		t.Fatalf("FetchSubscriptions: %v", err)
	}

	if got := loginCalls.Load(); got != 1 {
		t.Errorf("expected 1 login refresh call, got %d", got)
	}
	if got := exportCalls.Load(); got != 2 {
		t.Errorf("expected 2 export_feed_urls batch calls for %d podcasts, got %d", totalPodcasts, got)
	}
	if len(subs.Podcasts) != totalPodcasts {
		t.Fatalf("expected %d podcasts, got %d", totalPodcasts, len(subs.Podcasts))
	}
	if subs.Podcasts[0].FolderUUID != "folder-tech" {
		t.Errorf("expected folder-tech preserved, got %q", subs.Podcasts[0].FolderUUID)
	}
	if subs.Podcasts[2].FolderUUID != "" {
		t.Errorf("expected homeGridFolderUUID normalized to empty string, got %q", subs.Podcasts[2].FolderUUID)
	}
	if subs.Podcasts[0].FeedURL != "https://feeds.example.com/pod-000.xml" {
		t.Errorf("unexpected FeedURL: %q", subs.Podcasts[0].FeedURL)
	}
	if subs.Podcasts[204].FeedURL != "" {
		t.Errorf("expected empty FeedURL for pod-204, got %q", subs.Podcasts[204].FeedURL)
	}
}

func TestRenderOPML(t *testing.T) {
	subs := &SubscriptionList{
		Folders: []PodcastFolder{
			{FolderUUID: "f-news", Name: "News & Politics", SortPosition: 2},
			{FolderUUID: "f-tech", Name: "Tech & Dev", SortPosition: 1},
			{FolderUUID: "f-empty", Name: "Empty Folder", SortPosition: 3},
		},
		Podcasts: []PodcastSubscription{
			{
				UUID:         "p1",
				Title:        "Zebra Show",
				URL:          "https://zebra.example.com",
				FeedURL:      "https://zebra.example.com/feed.xml",
				FolderUUID:   homeGridFolderUUID,
				SortPosition: 2,
			},
			{
				UUID:         "p2",
				Title:        "Alpha Tech",
				URL:          "https://alpha.example.com",
				FeedURL:      "https://alpha.example.com/rss",
				FolderUUID:   "f-tech",
				SortPosition: 2,
			},
			{
				UUID:         "p3",
				Title:        "Beta Tech",
				FeedURL:      "https://beta.example.com/rss",
				FolderUUID:   "f-tech",
				SortPosition: 1,
			},
			{
				UUID:         "p4",
				Title:        "Daily News",
				FeedURL:      "https://news.example.com/rss",
				FolderUUID:   "f-news",
				SortPosition: 1,
			},
			{
				UUID:       "p5",
				Title:      "Private Upload (No RSS)",
				FolderUUID: "f-news",
			},
			{
				UUID:         "p6",
				Title:        "Orphan Folder Show",
				FeedURL:      "https://orphan.example.com/rss",
				FolderUUID:   "nonexistent-folder",
				SortPosition: 1,
			},
		},
	}

	now := time.Date(2026, 12, 27, 9, 0, 0, 0, time.UTC)

	t.Run("with folders", func(t *testing.T) {
		var buf bytes.Buffer
		res, err := RenderOPML(&buf, subs, OPMLOptions{
			Title: "My Pocket Casts",
			Flat:  false,
			Now:   now,
		})
		if err != nil {
			t.Fatalf("RenderOPML: %v", err)
		}
		if res.Exported != 5 {
			t.Errorf("expected 5 exported, got %d", res.Exported)
		}
		if res.Folders != 2 {
			t.Errorf("expected 2 non-empty folders, got %d", res.Folders)
		}
		if len(res.Skipped) != 1 || res.Skipped[0].UUID != "p5" {
			t.Errorf("expected p5 skipped, got %+v", res.Skipped)
		}

		out := buf.String()
		if !strings.HasPrefix(out, "<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n") {
			t.Errorf("missing XML declaration: %q", out)
		}

		var doc opmlDocument
		if err := xml.Unmarshal(buf.Bytes(), &doc); err != nil {
			t.Fatalf("unmarshal OPML: %v", err)
		}
		if doc.Version != "2.0" || doc.Head.Title != "My Pocket Casts" {
			t.Errorf("unexpected doc header: %+v", doc)
		}
		// Expect 2 folder outlines + 2 unfoldered top-level feeds (p6 pos 1, p1 pos 2).
		if len(doc.Body.Outlines) != 4 {
			t.Fatalf("expected 4 top-level outlines, got %d: %+v", len(doc.Body.Outlines), doc.Body.Outlines)
		}
		if doc.Body.Outlines[0].Text != "Tech & Dev" || len(doc.Body.Outlines[0].Children) != 2 {
			t.Fatalf("expected Tech & Dev first with 2 children, got %+v", doc.Body.Outlines[0])
		}
		if doc.Body.Outlines[0].Children[0].Text != "Beta Tech" || doc.Body.Outlines[0].Children[1].Text != "Alpha Tech" {
			t.Errorf("unexpected child sort order in Tech & Dev: %+v", doc.Body.Outlines[0].Children)
		}
		if doc.Body.Outlines[1].Text != "News & Politics" || len(doc.Body.Outlines[1].Children) != 1 {
			t.Fatalf("expected News & Politics second with 1 child, got %+v", doc.Body.Outlines[1])
		}
		if doc.Body.Outlines[2].Text != "Orphan Folder Show" || doc.Body.Outlines[3].Text != "Zebra Show" {
			t.Errorf("unexpected unfoldered outlines: %+v %+v", doc.Body.Outlines[2], doc.Body.Outlines[3])
		}
		if doc.Body.Outlines[3].HTMLURL != "https://zebra.example.com" {
			t.Errorf("expected htmlUrl on Zebra Show, got %+v", doc.Body.Outlines[3])
		}
	})

	t.Run("flat", func(t *testing.T) {
		var buf bytes.Buffer
		res, err := RenderOPML(&buf, subs, OPMLOptions{
			Flat: true,
			Now:  now,
		})
		if err != nil {
			t.Fatalf("RenderOPML flat: %v", err)
		}
		if res.Exported != 5 || res.Folders != 0 {
			t.Errorf("unexpected flat result: %+v", res)
		}

		var doc opmlDocument
		if err := xml.Unmarshal(buf.Bytes(), &doc); err != nil {
			t.Fatalf("unmarshal flat OPML: %v", err)
		}
		if doc.Head.Title != "Pocket Casts Subscriptions" {
			t.Errorf("unexpected default title: %q", doc.Head.Title)
		}
		if len(doc.Body.Outlines) != 5 {
			t.Fatalf("expected 5 flat outlines, got %d", len(doc.Body.Outlines))
		}
		gotTitles := make([]string, len(doc.Body.Outlines))
		for i, o := range doc.Body.Outlines {
			if len(o.Children) != 0 {
				t.Errorf("flat outline should not have children: %+v", o)
			}
			gotTitles[i] = o.Text
		}
		wantTitles := []string{"Alpha Tech", "Beta Tech", "Daily News", "Orphan Folder Show", "Zebra Show"}
		for i := range wantTitles {
			if gotTitles[i] != wantTitles[i] {
				t.Errorf("flat order[%d] = %q, want %q (all=%v)", i, gotTitles[i], wantTitles[i], gotTitles)
				break
			}
		}
	})
}

func TestFetchSubscriptionsEnrichesMetadata(t *testing.T) {
	var cacheCalls atomic.Int32

	apiServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/user/login":
			_ = json.NewEncoder(w).Encode(loginResponse{Token: "tok"})
		case "/user/podcast/list":
			// Real Pocket Casts /user/podcast/list omits title and url.
			_ = json.NewEncoder(w).Encode(SubscriptionList{
				Podcasts: []PodcastSubscription{
					{UUID: "u-z", FolderUUID: homeGridFolderUUID, SortPosition: 1},
					{UUID: "u-a", FolderUUID: homeGridFolderUUID, SortPosition: 2},
					{UUID: "u-missing-cache", FolderUUID: homeGridFolderUUID, SortPosition: 3},
					{UUID: "u-no-feed", FolderUUID: homeGridFolderUUID, SortPosition: 4},
				},
			})
		default:
			t.Fatalf("unexpected api path: %s", r.URL.Path)
		}
	}))
	defer apiServer.Close()

	refreshServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(exportFeedURLsResponse{
			Status: "ok",
			Result: map[string]string{
				"u-z":             "https://feeds.example.com/111.xml",
				"u-a":             "https://feeds.example.com/999.xml",
				"u-missing-cache": "https://feeds.example.com/private.xml",
			},
		})
	}))
	defer refreshServer.Close()

	cacheServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cacheCalls.Add(1)
		switch r.URL.Path {
		case "/mobile/podcast/full/u-z":
			_, _ = w.Write([]byte(`{"podcast":{"title":"Zeta Podcast","url":"https://zeta.example.com"}}`))
		case "/mobile/podcast/full/u-a":
			_, _ = w.Write([]byte(`{"podcast":{"title":"Alpha Podcast","url":"https://alpha.example.com"}}`))
		case "/mobile/podcast/full/u-missing-cache":
			w.WriteHeader(http.StatusNotFound)
		case "/mobile/podcast/full/u-no-feed":
			t.Fatalf("should not fetch metadata for podcast without feed URL")
		default:
			t.Fatalf("unexpected cache path: %s", r.URL.Path)
		}
	}))
	defer cacheServer.Close()

	src := &Source{
		BaseURL:    apiServer.URL,
		RefreshURL: refreshServer.URL,
		CacheURL:   cacheServer.URL,
	}
	env := map[string]string{
		"POCKETCASTS_EMAIL":    "user@example.com",
		"POCKETCASTS_PASSWORD": "secret",
	}

	subs, err := src.FetchSubscriptions(context.Background(), nil, env)
	if err != nil {
		t.Fatalf("FetchSubscriptions: %v", err)
	}

	if got := cacheCalls.Load(); got != 3 {
		t.Errorf("expected 3 cache calls (skipping feedless podcast), got %d", got)
	}
	if subs.Podcasts[0].Title != "Zeta Podcast" || subs.Podcasts[0].URL != "https://zeta.example.com" {
		t.Errorf("expected u-z metadata enriched, got %+v", subs.Podcasts[0])
	}
	if subs.Podcasts[1].Title != "Alpha Podcast" || subs.Podcasts[1].URL != "https://alpha.example.com" {
		t.Errorf("expected u-a metadata enriched, got %+v", subs.Podcasts[1])
	}
	if subs.Podcasts[2].Title != "" {
		t.Errorf("expected empty title fallback on 404, got %q", subs.Podcasts[2].Title)
	}

	var buf bytes.Buffer
	res, err := RenderOPML(&buf, subs, OPMLOptions{Flat: true})
	if err != nil {
		t.Fatalf("RenderOPML: %v", err)
	}
	if res.Exported != 3 || len(res.Skipped) != 1 {
		t.Fatalf("unexpected OPMLResult: %+v", res)
	}

	var doc opmlDocument
	if err := xml.Unmarshal(buf.Bytes(), &doc); err != nil {
		t.Fatalf("unmarshal OPML: %v", err)
	}
	// Verify flat sort orders by enriched Title ("Alpha Podcast", "Zeta Podcast"),
	// with the 404 fallback using FeedURL ("https://feeds.example.com/private.xml").
	want := []string{"Alpha Podcast", "https://feeds.example.com/private.xml", "Zeta Podcast"}
	for i, o := range doc.Body.Outlines {
		if o.Text != want[i] {
			t.Errorf("outline[%d].Text = %q, want %q", i, o.Text, want[i])
		}
	}
	if doc.Body.Outlines[0].HTMLURL != "https://alpha.example.com" {
		t.Errorf("expected htmlUrl on Alpha Podcast, got %+v", doc.Body.Outlines[0])
	}
}
