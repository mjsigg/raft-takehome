package ingest

import (
	"context"
	"io"
	"net/http"
	"strings"
	"testing"
)

func TestBlueskySearchLeadEntersPipeline(t *testing.T) {
	const did = "did:plc:example"
	const postURI = "at://" + did + "/app.bsky.feed.post/3example"
	const post = `{"posts":[{
		"uri":"` + postURI + `",
		"author":{"did":"` + did + `","handle":"shop.example","displayName":"Example Café"},
		"record":{"text":"Free coffee for veterans on Veterans Day <11/11>.","createdAt":"2026-11-09T18:00:00Z"},
		"embed":{"external":{"uri":"https://shop.example/offer","title":"Offer details"}}
	}]}`
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "api.bsky.app" || r.Header.Get("X-Goog-Api-Key") != "" {
			t.Fatalf("unexpected Bluesky request %v", r.URL)
		}
		q := r.URL.Query()
		payload := post
		switch r.URL.Path {
		case "/xrpc/app.bsky.feed.searchPosts":
			if q.Get("q") != `"Veterans Day" San Antonio` || q.Get("since") != "2026-11-01T00:00:00Z" || q.Get("until") != "2026-11-16T00:00:00Z" {
				t.Fatalf("search parameters = %v", q)
			}
		case "/xrpc/com.atproto.identity.resolveHandle":
			if q.Get("handle") != "shop.example" {
				t.Fatalf("handle = %v", q)
			}
			payload = `{"did":"` + did + `"}`
		case "/xrpc/app.bsky.feed.getPosts":
			if q.Get("uris") != postURI {
				t.Fatalf("post URI = %v", q)
			}
		default:
			t.Fatalf("unexpected endpoint %s", r.URL.Path)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(payload))}, nil
	})}
	ctx := context.Background()
	found, err := SearchSocialSources(ctx, client, SearchBluesky, "San Antonio", 2026, "unused-key")
	if err != nil || len(found.Sources) != 1 || found.AreaLabel != "San Antonio" {
		t.Fatalf("search = %+v, %v", found, err)
	}
	const canonical = "https://bsky.app/profile/" + did + "/post/3example"
	if found.Sources[0].URL != canonical {
		t.Fatalf("search URL = %s", found.Sources[0].URL)
	}
	for _, raw := range []string{canonical, "https://bsky.app/profile/shop.example/post/3example"} {
		target, err := ParsePublicSourceURL(raw)
		if err != nil {
			t.Fatal(err)
		}
		doc := checkPublicSource(ctx, client, target, nil, nil, 0, SourceOptions{}, nil)
		if doc.CanonicalURL != canonical || !strings.Contains(doc.CleanedText, "Free coffee for veterans on Veterans Day <11/11>.") || len(doc.Blocks) < 3 {
			t.Fatalf("pipeline did not preserve Bluesky evidence: %+v", doc)
		}
	}
}

func TestYouTubeSearchReturnsVideoLeads(t *testing.T) {
	client := &http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		q := r.URL.Query()
		if r.URL.Host != "www.googleapis.com" || r.URL.Path != "/youtube/v3/search" || r.Header.Get("X-Goog-Api-Key") != "example-key" || q.Has("key") ||
			q.Get("q") != `"Veterans Day" Norfolk` || q.Get("type") != "video" || q.Get("publishedAfter") != "2025-11-01T00:00:00Z" || q.Get("publishedBefore") != "2025-11-16T00:00:00Z" {
			t.Fatalf("unexpected YouTube request %v", r.URL)
		}
		return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"items":[
			{"id":{"videoId":"abcdefghijk"},"snippet":{"title":"Norfolk deals","description":"Local coverage"}},
			{"id":{"videoId":"invalid/ID"}}
		]}`))}, nil
	})}
	found, err := SearchSocialSources(context.Background(), client, SearchYouTube, "Norfolk", 2025, "example-key")
	if err != nil || len(found.Sources) != 1 || found.Sources[0].URL != "https://www.youtube.com/watch?v=abcdefghijk" || found.Sources[0].Title != "Norfolk deals" {
		t.Fatalf("search = %+v, %v", found, err)
	}
}
