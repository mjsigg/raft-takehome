package ingest

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestParseXTarget(t *testing.T) {
	cases := []struct {
		raw      string
		handle   string
		statusID string
		ok       bool
	}{
		{"https://x.com/Applebees", "Applebees", "", true},
		{"https://twitter.com/Applebees/status/1855987654321", "Applebees", "1855987654321", true},
		{"https://x.com/intent/tweet?text=hi", "", "", false},
		{"https://example.com/Applebees", "", "", false},
	}
	for _, tc := range cases {
		u, err := url.Parse(tc.raw)
		if err != nil {
			t.Fatal(err)
		}
		h, sid, ok := parseXTarget(u)
		if h != tc.handle || sid != tc.statusID || ok != tc.ok {
			t.Errorf("parseXTarget(%q) = (%q, %q, %v), want (%q, %q, %v)",
				tc.raw, h, sid, ok, tc.handle, tc.statusID, tc.ok)
		}
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestFetchXOEmbedAndRender(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": {"application/json"}},
				Body: io.NopCloser(strings.NewReader(`{
					"author_name": "Applebee's Grill + Bar",
					"url": "https://x.com/Applebees/status/1855987654321",
					"html": "<blockquote class=\"twitter-tweet\"><p>Veterans and active-duty military enjoy a free meal on Veterans Day, Nov 11, 2026, dine-in with military ID.</p></blockquote>"
				}`)),
			}, nil
		}),
	}

	post, err := fetchXOEmbed(context.Background(), client, "https://publish.twitter.com/oembed", "https://x.com/Applebees/status/1855987654321")
	if err != nil {
		t.Fatal(err)
	}
	if post.AuthorName != "Applebee's Grill + Bar" {
		t.Fatalf("AuthorName = %q", post.AuthorName)
	}
	rendered := renderXPostsHTML("Applebees", post.AuthorName, []xPost{post})
	if !strings.Contains(rendered, "Applebee&#39;s Grill + Bar (@Applebees)") {
		t.Fatalf("rendered missing title: %s", rendered)
	}
	if !strings.Contains(rendered, "free meal on Veterans Day, Nov 11, 2026") {
		t.Fatalf("rendered missing tweet text: %s", rendered)
	}
}

func TestIsXURLMatchesOnlyX(t *testing.T) {
	for raw, want := range map[string]bool{
		"https://x.com/a": true, "https://www.twitter.com/a": true, "https://mobile.x.com/a": true,
		"https://www.wogx.com/news": false, "https://fedex.com/": false, "https://x.com.example.org/": false,
	} {
		u, err := url.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		if got := IsXURL(u); got != want {
			t.Errorf("%s: got %v, want %v", raw, got, want)
		}
	}
}
