package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/mjsigg/raft-takehome/backend/ai"
)

const (
	blueskyAPI       = "https://api.bsky.app/xrpc/"
	youTubeSearchAPI = "https://www.googleapis.com/youtube/v3/search"
)

type SocialSearchProvider string

const (
	SearchBluesky SocialSearchProvider = "bluesky"
	SearchYouTube SocialSearchProvider = "youtube"
)

// SearchSocialSources returns public leads for a Veterans Day season; the intake pipeline checks each lead separately.
func SearchSocialSources(ctx context.Context, client *http.Client, provider SocialSearchProvider, query string, year int, youtubeKey string) (ai.DiscoveredSources, error) {
	found := ai.DiscoveredSources{AreaLabel: query}
	start := time.Date(year, time.November, 1, 0, 0, 0, 0, time.UTC)
	end := time.Date(year, time.November, 16, 0, 0, 0, 0, time.UTC)
	query = `"Veterans Day" ` + query
	if provider == SearchBluesky {
		params := url.Values{
			"q": {query}, "since": {start.Format(time.RFC3339)}, "until": {end.Format(time.RFC3339)}, "limit": {"20"},
		}
		var reply struct{ Posts []blueskyPost }
		if err := readSocialJSON(ctx, client, blueskyAPI+"app.bsky.feed.searchPosts", params, "", &reply); err != nil {
			return found, fmt.Errorf("Bluesky search: %w", err)
		}
		for _, post := range reply.Posts {
			did, path, ok := strings.Cut(strings.TrimPrefix(post.URI, "at://"), "/")
			rkey, isPost := strings.CutPrefix(path, "app.bsky.feed.post/")
			if !ok || !isPost || !strings.HasPrefix(post.URI, "at://") || did != post.Author.DID || !blueskyDID.MatchString(did) || !blueskyRecordKey.MatchString(rkey) {
				continue
			}
			found.Sources = append(found.Sources, ai.DiscoveredSource{
				URL:    blueskyPostURL(did, rkey).String(),
				Title:  "Bluesky · @" + post.Author.Handle,
				Reason: strings.TrimSpace(post.Record.Text),
			})
		}
		return found, nil
	}

	if provider != SearchYouTube || youtubeKey == "" {
		return found, fmt.Errorf("social search provider unavailable")
	}
	params := url.Values{
		"q": {query}, "part": {"snippet"}, "type": {"video"}, "maxResults": {"20"},
		"publishedAfter": {start.Format(time.RFC3339)}, "publishedBefore": {end.Format(time.RFC3339)},
	}
	var reply struct {
		Items []struct {
			ID      struct{ VideoID string }
			Snippet struct{ Title, Description string }
		}
	}
	if err := readSocialJSON(ctx, client, youTubeSearchAPI, params, youtubeKey, &reply); err != nil {
		return found, fmt.Errorf("YouTube search: %w", err)
	}
	for _, item := range reply.Items {
		if !youtubeVideoID.MatchString(item.ID.VideoID) {
			continue
		}
		found.Sources = append(found.Sources, ai.DiscoveredSource{
			URL:    "https://www.youtube.com/watch?v=" + item.ID.VideoID,
			Title:  item.Snippet.Title,
			Reason: item.Snippet.Description,
		})
	}
	return found, nil
}

var (
	blueskyDID       = regexp.MustCompile(`^did:[a-z]+:[A-Za-z0-9._:%-]+$`)
	blueskyHandle    = regexp.MustCompile(`^[A-Za-z0-9-]+(?:\.[A-Za-z0-9-]+)+$`)
	blueskyRecordKey = regexp.MustCompile(`^[A-Za-z0-9_~-][A-Za-z0-9._~:-]{0,511}$`)
	youtubeVideoID   = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)
)

type blueskyPost struct {
	URI    string
	Author struct{ DID, Handle, DisplayName string }
	Record struct{ Text, CreatedAt string }
	Embed  struct{ External struct{ URI, Title string } }
}

func readSocialJSON(ctx context.Context, client *http.Client, endpoint string, params url.Values, apiKey string, result any) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint+"?"+params.Encode(), nil)
	if err != nil {
		return err
	}
	req.Header.Set("Accept", "application/json")
	if apiKey != "" {
		req.Header.Set("X-Goog-Api-Key", apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("API returned HTTP %d", resp.StatusCode)
	}
	const maxResponse = 1 << 20
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return err
	}
	if len(body) > maxResponse {
		return fmt.Errorf("API response exceeds size limit")
	}
	return json.Unmarshal(body, result)
}
