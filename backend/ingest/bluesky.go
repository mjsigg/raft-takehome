package ingest

import (
	"context"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strings"
	"time"
)

func fetchBlueskyPost(ctx context.Context, client *http.Client, target *url.URL) (publicSourcePage, *stageStop) {
	parts := strings.Split(strings.Trim(target.Path, "/"), "/")
	if len(parts) != 4 || parts[0] != "profile" || parts[2] != "post" || !blueskyRecordKey.MatchString(parts[3]) ||
		!(blueskyDID.MatchString(parts[1]) || blueskyHandle.MatchString(parts[1])) {
		return publicSourcePage{}, &stageStop{
			outcome: SourceUnsupported, state: StageWarn, summary: "paste a Bluesky post URL", code: IssueUnsupported,
			err: fmt.Errorf("expected a Bluesky post URL in the form /profile/{account}/post/{id}"),
		}
	}
	fail := func(err error) (publicSourcePage, *stageStop) {
		return publicSourcePage{}, &stageStop{
			outcome: SourceFetchFailed, state: StageFail, summary: "Bluesky post fetch failed", code: IssueFetchFailed, err: err,
		}
	}
	did, rkey := parts[1], parts[3]
	if blueskyHandle.MatchString(did) {
		var identity struct{ DID string }
		params := url.Values{"handle": {strings.ToLower(did)}}
		if err := readSocialJSON(ctx, client, blueskyAPI+"com.atproto.identity.resolveHandle", params, "", &identity); err != nil {
			return fail(fmt.Errorf("resolve Bluesky handle: %w", err))
		}
		if !blueskyDID.MatchString(identity.DID) {
			return fail(fmt.Errorf("Bluesky returned no valid account for the handle"))
		}
		did = identity.DID
	}
	uri := "at://" + did + "/app.bsky.feed.post/" + rkey
	var reply struct{ Posts []blueskyPost }
	if err := readSocialJSON(ctx, client, blueskyAPI+"app.bsky.feed.getPosts", url.Values{"uris": {uri}}, "", &reply); err != nil {
		return fail(err)
	}
	if len(reply.Posts) != 1 || reply.Posts[0].URI != uri || reply.Posts[0].Author.DID != did {
		return fail(fmt.Errorf("Bluesky returned no matching public post"))
	}
	post := reply.Posts[0]
	author := "@" + post.Author.Handle
	if post.Author.DisplayName != "" {
		author = post.Author.DisplayName + " (" + author + ")"
	}
	date, dateErr := time.Parse(time.RFC3339, post.Record.CreatedAt)
	title := "Post by " + author + " on Bluesky"
	if dateErr == nil {
		title = date.Format("January 2, 2006") + " · " + title
	}
	var body strings.Builder
	fmt.Fprintf(&body, "<!doctype html><html><head><title>%s</title></head><body><main><h1>%s</h1>", html.EscapeString(title), html.EscapeString(author))
	if dateErr == nil {
		fmt.Fprintf(&body, "<p>Posted %s</p>", date.Format("January 2, 2006"))
	}
	fmt.Fprintf(&body, "<p>%s</p>", html.EscapeString(post.Record.Text))
	if external, err := ParsePublicSourceURL(post.Embed.External.URI); err == nil {
		fmt.Fprintf(&body, `<p><a href="%s">%s</a></p>`, html.EscapeString(external.String()), html.EscapeString(post.Embed.External.Title))
	}
	body.WriteString("</main></body></html>")
	canonical := blueskyPostURL(did, rkey)
	return publicSourcePage{url: canonical, body: []byte(body.String()), html: true}, nil
}

func blueskyPostURL(did, rkey string) *url.URL {
	return &url.URL{Scheme: "https", Host: "bsky.app", Path: "/profile/" + did + "/post/" + rkey}
}
