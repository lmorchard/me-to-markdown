package pocketcasts

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/lmorchard/me-to-markdown/internal/store"
)

const (
	// homeGridFolderUUID is Pocket Casts' sentinel folder UUID for unfoldered
	// podcasts on the home grid.
	homeGridFolderUUID = "973df93c-e4dc-41fb-879e-0c7b532ebb70"

	exportFeedBatchSize  = 200
	metadataFetchWorkers = 12
)

// PodcastSubscription represents a subscribed podcast returned by Pocket Casts.
type PodcastSubscription struct {
	UUID         string `json:"uuid"`
	Title        string `json:"title"`
	Author       string `json:"author,omitempty"`
	URL          string `json:"url,omitempty"`
	FeedURL      string `json:"feedUrl,omitempty"`
	FolderUUID   string `json:"folderUuid,omitempty"`
	SortPosition int    `json:"sortPosition,omitempty"`
	IsPrivate    bool   `json:"isPrivate,omitempty"`
}

// PodcastFolder represents a user-defined folder organizing subscribed podcasts.
type PodcastFolder struct {
	FolderUUID   string `json:"folderUuid"`
	Name         string `json:"name"`
	Color        int    `json:"color,omitempty"`
	SortPosition int    `json:"sortPosition,omitempty"`
}

// SubscriptionList holds the user's subscribed podcasts and folders.
type SubscriptionList struct {
	Podcasts []PodcastSubscription `json:"podcasts"`
	Folders  []PodcastFolder       `json:"folders,omitempty"`
}

type podcastListRequest struct {
	M string `json:"m,omitempty"`
}

type exportFeedURLsRequest struct {
	UUIDs []string `json:"uuids"`
}

type exportFeedURLsResponse struct {
	Status  string            `json:"status"`
	Message string            `json:"message"`
	Result  map[string]string `json:"result"`
}

// FetchSubscriptions fetches the user's Pocket Casts subscriptions and folders,
// then resolves each podcast's RSS feed URL via Pocket Casts' export endpoint.
func (s *Source) FetchSubscriptions(ctx context.Context, st *store.Store, env map[string]string) (*SubscriptionList, error) {
	token, fromCache, err := s.getToken(ctx, st, env)
	if err != nil {
		return nil, err
	}

	reqBody, _ := json.Marshal(podcastListRequest{M: "mobile"})
	doList := func(tok string) (*http.Response, error) {
		req, reqErr := http.NewRequestWithContext(ctx, http.MethodPost, s.apiBaseURL()+"/user/podcast/list", bytes.NewReader(reqBody))
		if reqErr != nil {
			return nil, reqErr
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")
		req.Header.Set("Authorization", "Bearer "+tok)
		return s.httpClient().Do(req)
	}

	resp, err := doList(token)
	if err != nil {
		return nil, fmt.Errorf("fetch podcast list: %w", err)
	}
	if resp.StatusCode == http.StatusUnauthorized && fromCache {
		_ = resp.Body.Close()
		token, err = s.refreshToken(ctx, st, env)
		if err != nil {
			return nil, err
		}
		resp, err = doList(token)
		if err != nil {
			return nil, fmt.Errorf("fetch podcast list: %w", err)
		}
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("podcast list request failed with status %d", resp.StatusCode)
	}

	var list SubscriptionList
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, fmt.Errorf("decode podcast list: %w", err)
	}

	var uuids []string
	for i := range list.Podcasts {
		if list.Podcasts[i].FolderUUID == homeGridFolderUUID {
			list.Podcasts[i].FolderUUID = ""
		}
		if list.Podcasts[i].UUID != "" {
			uuids = append(uuids, list.Podcasts[i].UUID)
		}
	}

	if len(uuids) == 0 {
		return &list, nil
	}

	feedURLs, err := s.fetchFeedURLs(ctx, uuids)
	if err != nil {
		return nil, err
	}

	for i := range list.Podcasts {
		list.Podcasts[i].FeedURL = strings.TrimSpace(feedURLs[list.Podcasts[i].UUID])
	}

	s.enrichPodcastMetadata(ctx, list.Podcasts)

	return &list, nil
}

type podcastCacheResponse struct {
	Podcast struct {
		Title string `json:"title"`
		URL   string `json:"url"`
	} `json:"podcast"`
}

type podcastMetadata struct {
	title string
	url   string
}

func (s *Source) enrichPodcastMetadata(ctx context.Context, podcasts []PodcastSubscription) {
	var indices []int
	for i := range podcasts {
		if podcasts[i].UUID == "" || strings.TrimSpace(podcasts[i].FeedURL) == "" {
			continue
		}
		if strings.TrimSpace(podcasts[i].Title) != "" && strings.TrimSpace(podcasts[i].URL) != "" {
			continue
		}
		indices = append(indices, i)
	}
	if len(indices) == 0 {
		return
	}

	workers := metadataFetchWorkers
	if len(indices) < workers {
		workers = len(indices)
	}

	results := make([]podcastMetadata, len(podcasts))
	jobs := make(chan int, len(indices))
	for _, idx := range indices {
		jobs <- idx
	}
	close(jobs)

	var wg sync.WaitGroup
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				title, siteURL, ok := s.fetchPodcastMetadata(ctx, podcasts[idx].UUID)
				if ok {
					results[idx] = podcastMetadata{title: title, url: siteURL}
				}
			}
		}()
	}
	wg.Wait()

	for _, idx := range indices {
		if strings.TrimSpace(podcasts[idx].Title) == "" && results[idx].title != "" {
			podcasts[idx].Title = results[idx].title
		}
		if strings.TrimSpace(podcasts[idx].URL) == "" && results[idx].url != "" {
			podcasts[idx].URL = results[idx].url
		}
	}
}

func (s *Source) fetchPodcastMetadata(ctx context.Context, uuid string) (string, string, bool) {
	endpoint := s.cacheBaseURL() + "/mobile/podcast/full/" + url.PathEscape(uuid)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", "", false
	}
	req.Header.Set("Accept", "application/json")

	resp, err := s.httpClient().Do(req)
	if err != nil {
		return "", "", false
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return "", "", false
	}

	var out podcastCacheResponse
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", "", false
	}
	return strings.TrimSpace(out.Podcast.Title), strings.TrimSpace(out.Podcast.URL), true
}

func (s *Source) fetchFeedURLs(ctx context.Context, uuids []string) (map[string]string, error) {
	resolved := make(map[string]string, len(uuids))
	for start := 0; start < len(uuids); start += exportFeedBatchSize {
		end := start + exportFeedBatchSize
		if end > len(uuids) {
			end = len(uuids)
		}

		body, err := json.Marshal(exportFeedURLsRequest{UUIDs: uuids[start:end]})
		if err != nil {
			return nil, err
		}

		req, err := http.NewRequestWithContext(ctx, http.MethodPost, s.refreshBaseURL()+"/import/export_feed_urls", bytes.NewReader(body))
		if err != nil {
			return nil, err
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Accept", "application/json")

		resp, err := s.httpClient().Do(req)
		if err != nil {
			return nil, fmt.Errorf("export feed URLs: %w", err)
		}

		var out exportFeedURLsResponse
		decodeErr := json.NewDecoder(resp.Body).Decode(&out)
		_ = resp.Body.Close()

		if resp.StatusCode != http.StatusOK {
			return nil, fmt.Errorf("export feed URLs failed with status %d", resp.StatusCode)
		}
		if decodeErr != nil {
			return nil, fmt.Errorf("decode export feed URLs: %w", decodeErr)
		}
		if out.Status != "" && out.Status != "ok" {
			return nil, fmt.Errorf("export feed URLs returned status %q: %s", out.Status, out.Message)
		}

		for uuid, feedURL := range out.Result {
			if feedURL != "" {
				resolved[uuid] = feedURL
			}
		}
	}
	return resolved, nil
}

// OPMLOptions configures OPML rendering for Pocket Casts subscriptions.
type OPMLOptions struct {
	Title string
	Flat  bool
	Now   time.Time
}

// OPMLResult summarizes what RenderOPML emitted.
type OPMLResult struct {
	Exported int
	Folders  int
	Skipped  []PodcastSubscription
}

type opmlDocument struct {
	XMLName xml.Name `xml:"opml"`
	Version string   `xml:"version,attr"`
	Head    opmlHead `xml:"head"`
	Body    opmlBody `xml:"body"`
}

type opmlHead struct {
	Title       string `xml:"title"`
	DateCreated string `xml:"dateCreated,omitempty"`
}

type opmlBody struct {
	Outlines []opmlOutline `xml:"outline"`
}

type opmlOutline struct {
	Text     string        `xml:"text,attr"`
	Title    string        `xml:"title,attr,omitempty"`
	Type     string        `xml:"type,attr,omitempty"`
	XMLURL   string        `xml:"xmlUrl,attr,omitempty"`
	HTMLURL  string        `xml:"htmlUrl,attr,omitempty"`
	Children []opmlOutline `xml:"outline,omitempty"`
}

// RenderOPML writes an OPML 2.0 XML document representing subs to w.
// When opts.Flat is false, subscriptions assigned to known folders are nested
// inside folder <outline> elements and unfoldered subscriptions appear at top level.
// Subscriptions without a resolved FeedURL are omitted and returned in OPMLResult.Skipped.
func RenderOPML(w io.Writer, subs *SubscriptionList, opts OPMLOptions) (OPMLResult, error) {
	var res OPMLResult
	if subs == nil {
		subs = &SubscriptionList{}
	}

	title := strings.TrimSpace(opts.Title)
	if title == "" {
		title = "Pocket Casts Subscriptions"
	}

	now := opts.Now
	if now.IsZero() {
		now = time.Now().UTC()
	} else {
		now = now.UTC()
	}

	var valid []PodcastSubscription
	for _, p := range subs.Podcasts {
		if strings.TrimSpace(p.FeedURL) == "" {
			res.Skipped = append(res.Skipped, p)
			continue
		}
		valid = append(valid, p)
	}

	doc := opmlDocument{
		Version: "2.0",
		Head: opmlHead{
			Title:       title,
			DateCreated: now.Format(time.RFC1123),
		},
		Body: opmlBody{
			Outlines: make([]opmlOutline, 0),
		},
	}

	if opts.Flat {
		sorted := append([]PodcastSubscription(nil), valid...)
		sort.SliceStable(sorted, func(i, j int) bool {
			li, lj := strings.ToLower(podcastLabel(sorted[i])), strings.ToLower(podcastLabel(sorted[j]))
			if li != lj {
				return li < lj
			}
			return sorted[i].UUID < sorted[j].UUID
		})
		for _, p := range sorted {
			doc.Body.Outlines = append(doc.Body.Outlines, podcastOutline(p))
			res.Exported++
		}
	} else {
		folderByID := make(map[string]PodcastFolder, len(subs.Folders))
		for _, f := range subs.Folders {
			if f.FolderUUID == "" || f.FolderUUID == homeGridFolderUUID {
				continue
			}
			folderByID[f.FolderUUID] = f
		}

		byFolder := make(map[string][]PodcastSubscription)
		var unfoldered []PodcastSubscription
		for _, p := range valid {
			if p.FolderUUID != "" && p.FolderUUID != homeGridFolderUUID {
				if _, ok := folderByID[p.FolderUUID]; ok {
					byFolder[p.FolderUUID] = append(byFolder[p.FolderUUID], p)
					continue
				}
			}
			unfoldered = append(unfoldered, p)
		}

		folders := make([]PodcastFolder, 0, len(folderByID))
		for _, f := range folderByID {
			if len(byFolder[f.FolderUUID]) > 0 {
				folders = append(folders, f)
			}
		}
		sort.SliceStable(folders, func(i, j int) bool {
			if folders[i].SortPosition != folders[j].SortPosition {
				return folders[i].SortPosition < folders[j].SortPosition
			}
			ni, nj := strings.ToLower(folders[i].Name), strings.ToLower(folders[j].Name)
			if ni != nj {
				return ni < nj
			}
			return folders[i].FolderUUID < folders[j].FolderUUID
		})

		for _, f := range folders {
			children := byFolder[f.FolderUUID]
			sortPodcastsByPosition(children)
			folderName := strings.TrimSpace(f.Name)
			if folderName == "" {
				folderName = f.FolderUUID
			}
			folderNode := opmlOutline{
				Text:     folderName,
				Title:    folderName,
				Children: make([]opmlOutline, 0, len(children)),
			}
			for _, p := range children {
				folderNode.Children = append(folderNode.Children, podcastOutline(p))
				res.Exported++
			}
			doc.Body.Outlines = append(doc.Body.Outlines, folderNode)
			res.Folders++
		}

		sortPodcastsByPosition(unfoldered)
		for _, p := range unfoldered {
			doc.Body.Outlines = append(doc.Body.Outlines, podcastOutline(p))
			res.Exported++
		}
	}

	if _, err := io.WriteString(w, xml.Header); err != nil {
		return res, err
	}
	enc := xml.NewEncoder(w)
	enc.Indent("", "  ")
	if err := enc.Encode(doc); err != nil {
		return res, err
	}
	if err := enc.Flush(); err != nil {
		return res, err
	}
	_, err := io.WriteString(w, "\n")
	return res, err
}

func sortPodcastsByPosition(podcasts []PodcastSubscription) {
	sort.SliceStable(podcasts, func(i, j int) bool {
		if podcasts[i].SortPosition != podcasts[j].SortPosition {
			return podcasts[i].SortPosition < podcasts[j].SortPosition
		}
		ti, tj := strings.ToLower(podcastLabel(podcasts[i])), strings.ToLower(podcastLabel(podcasts[j]))
		if ti != tj {
			return ti < tj
		}
		return podcasts[i].UUID < podcasts[j].UUID
	})
}

func podcastLabel(p PodcastSubscription) string {
	label := strings.TrimSpace(p.Title)
	if label == "" {
		label = p.FeedURL
	}
	return label
}

func podcastOutline(p PodcastSubscription) opmlOutline {
	label := podcastLabel(p)
	return opmlOutline{
		Text:    label,
		Title:   label,
		Type:    "rss",
		XMLURL:  p.FeedURL,
		HTMLURL: strings.TrimSpace(p.URL),
	}
}
