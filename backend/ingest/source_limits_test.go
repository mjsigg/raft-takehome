package ingest

import "time"

// testLimits are independent of config/app.yaml so tuning it cannot change what tests cover.
var testLimits = SourceLimits{
	RunTimeout: 10 * time.Second, ChildRunTimeout: 5 * time.Second, SaveTimeout: time.Second,
	WriteGrace: time.Second, Heartbeat: time.Second, MaxConcurrent: 1,
	ChildLinksPerRun: 3, RecentDocuments: 10,
	ChunkMaxChars: 2000, ChunkConcurrency: 2, MaxChunks: 10,
	Resolve: ResolveLimits{MaxOffers: 3, Concurrency: 2, LinkedMaxChars: 4000},
	Fetch: FetchLimits{
		Timeout: 5 * time.Second, DialTimeout: time.Second, TLSHandshakeTimeout: time.Second,
		ResponseHeaderTimeout: time.Second, MaxRedirects: 3,
		MaxHeaderBytes: 64 << 10, MaxPageBytes: 1 << 20, MaxCaptionBytes: 64 << 10,
	},
}
