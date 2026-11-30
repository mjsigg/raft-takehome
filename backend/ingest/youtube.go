package ingest

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"html"
	"io"
	"net/http"
	"net/url"
	"regexp"
	"strings"
)

var (
	ytCaptionTracksRe = regexp.MustCompile(`"captionTracks":(\[.*?\])`)
	ytShortDescRe     = regexp.MustCompile(`"shortDescription":"((?:\\.|[^"\\])*)"`)
	ytTitleRe         = regexp.MustCompile(`<title>(.*?)</title>`)
)

func isYouTubeURL(u *url.URL) bool {
	if u == nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "youtube.com" || host == "www.youtube.com" || host == "m.youtube.com" || host == "youtu.be"
}

// extractYouTubeText extracts the public video title, description, and English
// caption transcript (when available) from a fetched YouTube watch page.
func extractYouTubeText(ctx context.Context, client *http.Client, rawHTML string, maxCaptionBytes int64) (string, bool) {
	var parts []string

	if m := ytTitleRe.FindStringSubmatch(rawHTML); len(m) == 2 {
		title := strings.TrimSpace(html.UnescapeString(m[1]))
		if title != "" {
			parts = append(parts, title)
		}
	}

	if m := ytShortDescRe.FindStringSubmatch(rawHTML); len(m) == 2 {
		var desc string
		if err := json.Unmarshal([]byte(`"`+m[1]+`"`), &desc); err == nil {
			if cleaned := strings.Join(strings.Fields(desc), " "); cleaned != "" {
				parts = append(parts, cleaned)
			}
		}
	}

	if m := ytCaptionTracksRe.FindStringSubmatch(rawHTML); len(m) == 2 {
		var tracks []struct {
			BaseURL      string `json:"baseUrl"`
			LanguageCode string `json:"languageCode"`
		}
		if err := json.Unmarshal([]byte(m[1]), &tracks); err == nil && len(tracks) > 0 {
			chosen := tracks[0].BaseURL
			for _, tr := range tracks {
				if strings.HasPrefix(strings.ToLower(tr.LanguageCode), "en") && tr.BaseURL != "" {
					chosen = tr.BaseURL
					break
				}
			}
			if chosen != "" {
				if transcript, err := fetchYouTubeCaptions(ctx, client, chosen, maxCaptionBytes); err == nil && transcript != "" {
					parts = append(parts, "Transcript: "+transcript)
				}
			}
		}
	}

	if len(parts) == 0 {
		return "", false
	}
	return strings.Join(parts, " "), true
}

func fetchYouTubeCaptions(ctx context.Context, client *http.Client, captionURL string, maxBytes int64) (string, error) {
	parsed, err := ParsePublicSourceURL(captionURL)
	if err != nil {
		return "", err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, parsed.String(), nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Mozilla/5.0")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxBytes))
	if err != nil {
		return "", err
	}

	var doc struct {
		Lines []struct {
			Text string `xml:",chardata"`
		} `xml:"text"`
	}
	if err := xml.Unmarshal(raw, &doc); err != nil {
		return "", err
	}
	var out strings.Builder
	for _, line := range doc.Lines {
		cleaned := strings.TrimSpace(html.UnescapeString(line.Text))
		if cleaned == "" {
			continue
		}
		if out.Len() > 0 {
			out.WriteByte(' ')
		}
		out.WriteString(cleaned)
	}
	return strings.Join(strings.Fields(out.String()), " "), nil
}
