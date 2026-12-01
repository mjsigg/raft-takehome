package ingest

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"
)

const (
	xOEmbedEndpoint = "https://publish.twitter.com/oembed"
	xAPIV2BaseURL   = "https://api.x.com/2"
)

// isXURL reports whether u points to x.com or twitter.com.
func isXURL(u *url.URL) bool {
	if u == nil {
		return false
	}
	host := strings.TrimPrefix(strings.ToLower(u.Hostname()), "www.")
	host = strings.TrimPrefix(host, "m.")
	host = strings.TrimPrefix(host, "mobile.")
	return host == "x.com" || host == "twitter.com"
}

// IsXURL reports whether u points to X itself, not to a site whose name only ends like it.
func IsXURL(u *url.URL) bool { return isXURL(u) }

// parseXTarget extracts the handle and optional status ID from an x.com or twitter.com URL.
func parseXTarget(u *url.URL) (handle string, statusID string, ok bool) {
	if !isXURL(u) {
		return "", "", false
	}
	segs := pathSegments(u.Path)
	if len(segs) == 0 {
		return "", "", false
	}
	h := strings.TrimPrefix(segs[0], "@")
	if !isValidXHandle(h) {
		return "", "", false
	}
	if len(segs) >= 3 && strings.EqualFold(segs[1], "status") && isDigits(segs[2]) {
		return h, segs[2], true
	}
	return h, "", true
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

type xPost struct {
	AuthorName string
	Handle     string
	URL        string
	CreatedAt  string
	HTML       string // sanitized oEmbed blockquote HTML, when from oEmbed
	Text       string // plain text, when from X API v2
}

// fetchXPage retrieves public X (Twitter) content for a single status URL or profile URL and
// renders it as clean semantic HTML so the normal block-citation pipeline can ground offers.
func fetchXPage(ctx context.Context, client *http.Client, target *url.URL, opts SourceOptions) (publicSourcePage, *stageStop) {
	handle, statusID, ok := parseXTarget(target)
	if !ok {
		return publicSourcePage{}, &stageStop{
			outcome: SourceUnsupported,
			state:   StageWarn,
			summary: "unsupported X URL",
			code:    IssueUnsupported,
			err:     fmt.Errorf("URL %q is not a supported X profile or status URL", target.String()),
		}
	}

	if client == nil {
		client = &http.Client{Timeout: 10 * time.Second}
	}

	var posts []xPost
	var authorName string

	if statusID != "" {
		postURL := fmt.Sprintf("https://x.com/%s/status/%s", handle, statusID)
		p, err := fetchXOEmbed(ctx, client, xOEmbedEndpoint, postURL)
		if err != nil {
			return publicSourcePage{}, &stageStop{
				outcome: SourceFetchFailed,
				state:   StageFail,
				summary: "X oEmbed fetch failed",
				code:    IssueFetchFailed,
				err:     err,
			}
		}
		p.Handle = handle
		authorName = p.AuthorName
		posts = append(posts, p)
	} else {
		bearer := strings.TrimSpace(os.Getenv("X_BEARER_TOKEN"))
		if bearer != "" {
			var err error
			authorName, posts, err = fetchXAPIProfileTweets(ctx, client, xAPIV2BaseURL, bearer, handle)
			if err != nil {
				return publicSourcePage{}, &stageStop{
					outcome: SourceFetchFailed,
					state:   StageFail,
					summary: "X API fetch failed",
					code:    IssueFetchFailed,
					err:     err,
				}
			}
		} else if opts.XPostFinder != nil {
			urls, err := opts.XPostFinder.FindXPostURLs(ctx, handle, time.Now().Year())
			if err != nil {
				return publicSourcePage{}, &stageStop{
					outcome: SourceFetchFailed,
					state:   StageFail,
					summary: "X post discovery failed",
					code:    IssueFetchFailed,
					err:     err,
				}
			}
			seen := make(map[string]bool)
			for _, raw := range urls {
				u, err := ParsePublicSourceURL(raw)
				if err != nil {
					continue
				}
				h, sid, ok := parseXTarget(u)
				if !ok || sid == "" || !strings.EqualFold(h, handle) {
					continue
				}
				canon := fmt.Sprintf("https://x.com/%s/status/%s", h, sid)
				if seen[canon] {
					continue
				}
				seen[canon] = true
				p, oErr := fetchXOEmbed(ctx, client, xOEmbedEndpoint, canon)
				if oErr != nil {
					continue
				}
				p.Handle = h
				if authorName == "" {
					authorName = p.AuthorName
				}
				posts = append(posts, p)
				if len(posts) >= 5 {
					break
				}
			}
		} else {
			return publicSourcePage{}, &stageStop{
				outcome: SourceUnavailable,
				state:   StageWarn,
				summary: "X profile scrape needs X_BEARER_TOKEN or ANTHROPIC_API_KEY",
				code:    IssueFetchFailed,
				err:     fmt.Errorf("X profile scraping requires X_BEARER_TOKEN or ANTHROPIC_API_KEY"),
			}
		}
	}

	rendered := renderXPostsHTML(handle, authorName, posts)
	return publicSourcePage{
		url:  target,
		body: []byte(rendered),
		html: true,
	}, nil
}

func fetchXOEmbed(ctx context.Context, client *http.Client, endpoint, postURL string) (xPost, error) {
	u, err := url.Parse(endpoint)
	if err != nil {
		return xPost{}, err
	}
	q := u.Query()
	q.Set("url", postURL)
	q.Set("omit_script", "true")
	u.RawQuery = q.Encode()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return xPost{}, err
	}
	req.Header.Set("User-Agent", "RAFT-Takehome-SourceIntake/1.0")
	req.Header.Set("Accept", "application/json")

	resp, err := client.Do(req)
	if err != nil {
		return xPost{}, fmt.Errorf("x oembed request: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return xPost{}, fmt.Errorf("x oembed returned HTTP %d", resp.StatusCode)
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return xPost{}, fmt.Errorf("read x oembed: %w", err)
	}
	var payload struct {
		AuthorName string `json:"author_name"`
		URL        string `json:"url"`
		HTML       string `json:"html"`
	}
	if err := json.Unmarshal(body, &payload); err != nil {
		return xPost{}, fmt.Errorf("decode x oembed: %w", err)
	}
	if strings.TrimSpace(payload.HTML) == "" {
		return xPost{}, fmt.Errorf("x oembed returned empty html")
	}
	finalURL := strings.TrimSpace(payload.URL)
	if finalURL == "" {
		finalURL = postURL
	}
	return xPost{
		AuthorName: strings.TrimSpace(payload.AuthorName),
		URL:        finalURL,
		HTML:       payload.HTML,
	}, nil
}

func fetchXAPIProfileTweets(ctx context.Context, client *http.Client, baseURL, bearer, handle string) (string, []xPost, error) {
	userURL := fmt.Sprintf("%s/users/by/username/%s", strings.TrimRight(baseURL, "/"), url.PathEscape(handle))
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, userURL, nil)
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Authorization", "Bearer "+bearer)
	resp, err := client.Do(req)
	if err != nil {
		return "", nil, fmt.Errorf("x api user lookup: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("x api user lookup returned HTTP %d", resp.StatusCode)
	}
	var userResp struct {
		Data struct {
			ID       string `json:"id"`
			Name     string `json:"name"`
			Username string `json:"username"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 64*1024)).Decode(&userResp); err != nil {
		return "", nil, fmt.Errorf("decode x api user: %w", err)
	}
	if userResp.Data.ID == "" {
		return "", nil, fmt.Errorf("x api user @%s not found", handle)
	}

	tweetsURL := fmt.Sprintf("%s/users/%s/tweets?max_results=20&tweet.fields=created_at,text",
		strings.TrimRight(baseURL, "/"), url.PathEscape(userResp.Data.ID))
	tReq, err := http.NewRequestWithContext(ctx, http.MethodGet, tweetsURL, nil)
	if err != nil {
		return "", nil, err
	}
	tReq.Header.Set("Authorization", "Bearer "+bearer)
	tResp, err := client.Do(tReq)
	if err != nil {
		return "", nil, fmt.Errorf("x api tweets: %w", err)
	}
	defer tResp.Body.Close()
	if tResp.StatusCode != http.StatusOK {
		return "", nil, fmt.Errorf("x api tweets returned HTTP %d", tResp.StatusCode)
	}
	var tweetsResp struct {
		Data []struct {
			ID        string `json:"id"`
			Text      string `json:"text"`
			CreatedAt string `json:"created_at"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(tResp.Body, 256*1024)).Decode(&tweetsResp); err != nil {
		return "", nil, fmt.Errorf("decode x api tweets: %w", err)
	}

	posts := make([]xPost, 0, len(tweetsResp.Data))
	for _, t := range tweetsResp.Data {
		posts = append(posts, xPost{
			AuthorName: userResp.Data.Name,
			Handle:     userResp.Data.Username,
			URL:        fmt.Sprintf("https://x.com/%s/status/%s", userResp.Data.Username, t.ID),
			CreatedAt:  t.CreatedAt,
			Text:       t.Text,
		})
	}
	return userResp.Data.Name, posts, nil
}

func renderXPostsHTML(handle, authorName string, posts []xPost) string {
	var b strings.Builder
	title := "@" + handle
	if authorName != "" {
		title = authorName + " (@" + handle + ")"
	}
	b.WriteString("<!doctype html><html><head><title>")
	b.WriteString(html.EscapeString(title + " on X"))
	b.WriteString("</title></head><body><main>\n<h1>")
	b.WriteString(html.EscapeString(title))
	b.WriteString("</h1>\n")
	if len(posts) == 0 {
		b.WriteString("<p>No public Veterans Day posts were found for @")
		b.WriteString(html.EscapeString(handle))
		b.WriteString(" on X.</p>\n")
	} else {
		for _, p := range posts {
			b.WriteString("<article>\n")
			if p.HTML != "" {
				b.WriteString(p.HTML)
				b.WriteByte('\n')
			} else {
				b.WriteString("<p>")
				b.WriteString(html.EscapeString(p.Text))
				if p.CreatedAt != "" {
					b.WriteString(" (")
					b.WriteString(html.EscapeString(p.CreatedAt))
					b.WriteString(")")
				}
				b.WriteString("</p>\n")
			}
			if p.URL != "" {
				b.WriteString(`<p><a href="`)
				b.WriteString(html.EscapeString(p.URL))
				b.WriteString(`">View post on X</a></p>` + "\n")
			}
			b.WriteString("</article>\n")
		}
	}
	b.WriteString("</main></body></html>")
	return b.String()
}
