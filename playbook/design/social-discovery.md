---
summary: Free alternatives to X for finding local offers, access requirements, and the San Antonio Bluesky sample.
tags: [discovery, social, overpass, bluesky]
---

# Social sources for local offers

This project requires free access for sources other than [X](x-discovery.md). Checked November 30, 2026.

- **Instagram Business Discovery** can read public media from known Business or Creator handles, such as those found by Overpass. It requires Facebook Login and a token with the listed permissions. Meta documents rate limits and publishes no per-call price in these docs. [Business Discovery](https://developers.facebook.com/documentation/instagram-platform/instagram-graph-api/reference/ig-user/business_discovery), [rate limits](https://developers.facebook.com/docs/graph-api/overview/rate-limiting/)
- **Threads** supports public keyword, date, and author search after Meta approves `threads_keyword_search`. Without approval the search covers the authenticated user's posts. Meta lists a query limit in the API docs. **Facebook Pages** requires Page Public Content Access approval to read public content from Pages the app cannot otherwise access. [Threads Keyword Search](https://developers.facebook.com/documentation/threads/keyword-search), [Facebook Page review](https://developers.facebook.com/docs/resp-plat-initiatives/appreview/tutorial/rejection-guide)
- **Bluesky** search worked without credentials on `api.bsky.app`. The same request on `public.api.bsky.app` returned 403. The query `"Veterans Day" "San Antonio"` for November 1–15, 2026 UTC reported 20 hits. The first 10 contained roundup leads and general discussion, with zero direct merchant offers. This one query does not establish platform-wide coverage. [Search guide](https://bsky.social/about/blog/05-31-2024-search), [search endpoint implementation](https://github.com/bluesky-social/atproto/blob/main/packages/bsky/src/api/app/bsky/feed/searchPosts.ts)
- **YouTube** allows 100 search calls per day in the default Data API quota. Keyword and date filters can find local coverage. Radius matching requires location metadata on the video. [Quota](https://developers.google.com/youtube/data/determine_quota_cost), [search API](https://developers.google.com/youtube/data/reference/rest/v3/search/list)
- **Nextdoor** matches keyword and map radius for public posts, including business posts, with a 30-day window. Access is a closed beta and pricing could not be verified. [Search](https://developer.nextdoor.com/reference/search-posts), [window](https://developer.nextdoor.com/docs/displaying-overview), [access](https://developer.nextdoor.com/reference/displaying-availability)

For a merchant-first trial, pick known Overpass handles and count distinct first-party offers absent from existing results. For open-ended keyword discovery, compare the same city and date window across sources. Keep local-news roundups and first-party offers distinct in the counts.

## Find & Add Deals

Use **Search on** to select Bluesky or YouTube, then enter a city or merchant. The discovery endpoint searches November 1–15 UTC in the current year and accepts an optional `year` for backfills. It returns up to 20 leads per search. Select **Run pipeline** to check a post or video before promoting an offer.

Bluesky uses `api.bsky.app` for search and post retrieval. Pasted handle-based links resolve to a stable account DID. YouTube search is enabled when the server has `YOUTUBE_API_KEY`, and Compose passes it from the environment or `.env`. Both search providers work with the AI keys unset. Offer extraction still needs Claude.

The live Bluesky smoke check returned 20 search leads for San Antonio and successfully retrieved the first post by DID and record key. The automated tests exercised the intake path with a Bluesky response fixture and checked the YouTube API request and response mapping. Live YouTube access needs a key.
