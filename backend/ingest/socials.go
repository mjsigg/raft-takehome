package ingest

import (
	"bytes"
	"context"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/mjsigg/raft-takehome/backend/deals"
	"golang.org/x/net/html"
)

var reservedXPaths = map[string]bool{
	"home": true, "explore": true, "search": true, "notifications": true, "messages": true,
	"settings": true, "i": true, "intent": true, "share": true, "hashtag": true, "login": true,
	"signup": true, "tos": true, "privacy": true, "about": true, "help": true, "compose": true,
}

var reservedIGPaths = map[string]bool{
	"p": true, "reel": true, "reels": true, "stories": true, "explore": true, "accounts": true,
	"about": true, "legal": true, "developer": true, "direct": true, "tv": true, "sharer": true,
}

var reservedFBPaths = map[string]bool{
	"sharer": true, "sharer.php": true, "share": true, "share.php": true, "dialog": true,
	"plugins": true, "login": true, "login.php": true, "help": true, "policies": true,
	"privacy": true, "terms": true, "watch": true, "marketplace": true, "groups": true,
	"events": true, "tr": true, "hashtag": true, "pages": true, "pg": true,
	"profile.php": true, "people": true, "stories": true, "reel": true, "reels": true,
}

// NormalizeSocialURL turns an OSM tag value (bare handle or URL) into a canonical HTTPS
// profile URL for x, instagram, or facebook. Returns "" for invalid or non-profile values.
func NormalizeSocialURL(platform, raw string) string {
	val := strings.TrimSpace(raw)
	if val == "" {
		return ""
	}
	p := strings.ToLower(strings.TrimSpace(platform))

	// Bare handle like "@applebees" or "applebees" from OSM tags only.
	if !strings.Contains(val, "://") && !strings.Contains(val, ".") && !strings.Contains(val, ":") {
		handle := strings.Trim(strings.TrimPrefix(val, "@"), "/ ")
		if !isValidSocialHandle(p, handle) {
			return ""
		}
		switch p {
		case "x", "twitter":
			return "https://x.com/" + handle
		case "instagram":
			return "https://www.instagram.com/" + handle
		case "facebook":
			return "https://www.facebook.com/" + handle
		default:
			return ""
		}
	}

	return NormalizeSocialHref(p, val)
}

// NormalizeSocialHref validates an actual URL (from an HTML <a href> or OSM tag) and returns
// a canonical profile URL ONLY when the host explicitly belongs to that social platform.
func NormalizeSocialHref(platform, raw string) string {
	val := strings.TrimSpace(raw)
	if val == "" {
		return ""
	}
	lower := strings.ToLower(val)
	// Reject non-HTTP schemes like tel:, mailto:, javascript:, data:.
	if strings.Contains(lower, ":") && !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		return ""
	}
	if !strings.HasPrefix(lower, "http://") && !strings.HasPrefix(lower, "https://") {
		val = "https://" + val
	}
	u, err := ParsePublicSourceURL(val)
	if err != nil {
		return ""
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	host = strings.TrimPrefix(host, "m.")
	host = strings.TrimPrefix(host, "mobile.")

	segs := pathSegments(u.Path)
	if len(segs) == 0 {
		return ""
	}
	first := segs[0]
	p := strings.ToLower(strings.TrimSpace(platform))

	switch p {
	case "x", "twitter":
		if host != "x.com" && host != "twitter.com" {
			return ""
		}
		handle := strings.TrimPrefix(first, "@")
		if !isValidXHandle(handle) {
			return ""
		}
		return "https://x.com/" + handle
	case "instagram":
		if host != "instagram.com" {
			return ""
		}
		if !isValidSocialHandle("instagram", first) {
			return ""
		}
		return "https://www.instagram.com/" + first
	case "facebook":
		if host != "facebook.com" && host != "fb.com" {
			return ""
		}
		if !isValidSocialHandle("facebook", first) {
			return ""
		}
		return "https://www.facebook.com/" + first
	default:
		return ""
	}
}

func isValidSocialHandle(platform, h string) bool {
	if h == "" || len(h) > 64 {
		return false
	}
	switch platform {
	case "x", "twitter":
		return isValidXHandle(h)
	case "instagram":
		if reservedIGPaths[strings.ToLower(h)] {
			return false
		}
	case "facebook":
		if reservedFBPaths[strings.ToLower(h)] {
			return false
		}
	default:
		return false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '.' || c == '-'
		if !ok {
			return false
		}
	}
	return true
}

// ExtractXHandle parses an x.com/twitter.com profile or status URL (or @handle) into a clean handle.
func ExtractXHandle(raw string) (string, bool) {
	norm := NormalizeSocialURL("x", raw)
	if norm == "" {
		return "", false
	}
	u, err := url.Parse(norm)
	if err != nil {
		return "", false
	}
	segs := pathSegments(u.Path)
	if len(segs) == 0 || !isValidXHandle(segs[0]) {
		return "", false
	}
	return segs[0], true
}

func isValidXHandle(h string) bool {
	if len(h) == 0 || len(h) > 15 {
		return false
	}
	if reservedXPaths[strings.ToLower(h)] {
		return false
	}
	for i := 0; i < len(h); i++ {
		c := h[i]
		ok := (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_'
		if !ok {
			return false
		}
	}
	return true
}

func pathSegments(p string) []string {
	raw := strings.Split(strings.Trim(p, "/"), "/")
	var out []string
	for _, s := range raw {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

// ExtractSocialsFromHTML scans anchor hrefs in a parsed HTML document and returns the first valid
// X, Instagram, and Facebook profile URLs found (ignoring share buttons and login/intent links).
func ExtractSocialsFromHTML(root *html.Node, base *url.URL) deals.Socials {
	var out deals.Socials
	var walk func(n *html.Node)
	walk = func(n *html.Node) {
		if out.X != "" && out.Instagram != "" && out.Facebook != "" {
			return
		}
		if n.Type == html.ElementNode && n.Data == "a" {
			rawHref := strings.TrimSpace(sourceAttr(n, "href"))
			if rawHref != "" {
				if u, err := url.Parse(rawHref); err == nil {
					if base != nil {
						u = base.ResolveReference(u)
					}
					href := u.String()
					if out.X == "" {
						out.X = NormalizeSocialHref("x", href)
					}
					if out.Instagram == "" {
						out.Instagram = NormalizeSocialHref("instagram", href)
					}
					if out.Facebook == "" {
						out.Facebook = NormalizeSocialHref("facebook", href)
					}
				}
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}
	walk(root)
	return out
}

// GrabWebsiteSocials fetches a public business homepage and extracts its X, Instagram, and Facebook URLs.
func GrabWebsiteSocials(ctx context.Context, rawURL string, limits FetchLimits) (deals.Socials, error) {
	target, err := ParsePublicSourceURL(rawURL)
	if err != nil {
		return deals.Socials{}, err
	}
	if limits.Timeout <= 0 || limits.Timeout > 6*time.Second {
		limits.Timeout = 6 * time.Second
	}
	if limits.MaxPageBytes <= 0 {
		limits.MaxPageBytes = 1 << 20
	}
	client := publicSourceClient(limits)
	page, err := fetchPublicSource(ctx, client, target, limits.MaxPageBytes)
	if err != nil {
		return deals.Socials{}, err
	}
	doc, err := html.Parse(bytes.NewReader(page.body))
	if err != nil {
		return deals.Socials{}, err
	}
	return ExtractSocialsFromHTML(doc, page.url), nil
}

// GrabBatchWebsiteSocials fetches up to 15 business websites concurrently to discover their social links.
func GrabBatchWebsiteSocials(ctx context.Context, urls []string, limits FetchLimits) map[string]deals.Socials {
	const (
		maxBatch       = 15
		maxConcurrency = 6
	)
	deduped := make([]string, 0, len(urls))
	seen := make(map[string]bool, len(urls))
	for _, raw := range urls {
		raw = strings.TrimSpace(raw)
		if raw == "" || seen[raw] {
			continue
		}
		seen[raw] = true
		deduped = append(deduped, raw)
		if len(deduped) >= maxBatch {
			break
		}
	}

	results := make(map[string]deals.Socials, len(deduped))
	var mu sync.Mutex
	sem := make(chan struct{}, maxConcurrency)
	var wg sync.WaitGroup

	for _, u := range deduped {
		wg.Add(1)
		go func(site string) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			siteCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
			defer cancel()
			socials, err := GrabWebsiteSocials(siteCtx, site, limits)
			if err != nil {
				return
			}
			if socials.X != "" || socials.Instagram != "" || socials.Facebook != "" {
				mu.Lock()
				results[site] = socials
				mu.Unlock()
			}
		}(u)
	}
	wg.Wait()
	return results
}
