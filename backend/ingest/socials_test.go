package ingest

import (
	"net/url"
	"strings"
	"testing"

	"golang.org/x/net/html"
)

func TestNormalizeSocialURL(t *testing.T) {
	cases := []struct {
		platform string
		raw      string
		want     string
	}{
		{"x", "@Applebees", "https://x.com/Applebees"},
		{"x", "https://twitter.com/chilis/status/12345", "https://x.com/chilis"},
		{"x", "https://x.com/intent/tweet?text=hi", ""},
		{"x", "https://twitter.com/share?url=foo", ""},
		{"instagram", "@localbakery", "https://www.instagram.com/localbakery"},
		{"instagram", "https://www.instagram.com/p/ABC123/", ""},
		{"facebook", "https://www.facebook.com/sharer.php?u=foo", ""},
		{"facebook", "https://www.facebook.com/pages", ""},
		{"facebook", "https://www.facebook.com/localdiner/", "https://www.facebook.com/localdiner"},
		{"instagram", "tel:15127313585", ""},
		{"facebook", "javascript:void(0)", ""},
		{"x", "mailto:info@example.com", ""},
	}
	for _, tc := range cases {
		if got := NormalizeSocialURL(tc.platform, tc.raw); got != tc.want {
			t.Errorf("NormalizeSocialURL(%q, %q) = %q, want %q", tc.platform, tc.raw, got, tc.want)
		}
	}
}

func TestExtractSocialsFromHTML(t *testing.T) {
	rawHTML := `<html><body>
		<footer>
			<a href="https://twitter.com/intent/tweet?text=share">Share</a>
			<a href="https://twitter.com/alamodrafthouse">Twitter</a>
			<a href="https://www.instagram.com/drafthouse/">IG</a>
			<a href="https://www.facebook.com/sharer.php?u=x">FB Share</a>
			<a href="https://www.facebook.com/AlamoDrafthouse">FB</a>
		</footer>
	</body></html>`
	doc, err := html.Parse(strings.NewReader(rawHTML))
	if err != nil {
		t.Fatal(err)
	}
	base, _ := url.Parse("https://drafthouse.com")
	got := ExtractSocialsFromHTML(doc, base)
	if got.X != "https://x.com/alamodrafthouse" {
		t.Fatalf("X = %q", got.X)
	}
	if got.Instagram != "https://www.instagram.com/drafthouse" {
		t.Fatalf("Instagram = %q", got.Instagram)
	}
	if got.Facebook != "https://www.facebook.com/AlamoDrafthouse" {
		t.Fatalf("Facebook = %q", got.Facebook)
	}
}
