package ingest

import (
	"context"
	"net/url"
	"os"
	"strings"
	"testing"
)

// This PDF's first page comes back from the reader with no text and no error. A partial read
// must say so, or twelve businesses go missing while the result looks complete.
func TestExtractTextReportsPDFPageWithNoText(t *testing.T) {
	body, err := os.ReadFile("testdata/dav-2026.pdf")
	if err != nil {
		t.Fatal(err)
	}
	target, err := url.Parse("https://example.org/dav-2026.pdf")
	if err != nil {
		t.Fatal(err)
	}
	got, stop := extractText(context.Background(), nil, publicSourcePage{url: target, pdf: true, body: body}, 200_000, 0)
	if stop != nil {
		t.Fatalf("the readable pages must still be used, got stop: %+v", *stop)
	}
	if len(got.blocks) == 0 {
		t.Fatal("expected the readable pages to give blocks")
	}
	if len(got.issues) != 1 {
		t.Fatalf("got %d issues, want exactly one, for page 1: %+v", len(got.issues), got.issues)
	}
	issue := got.issues[0]
	if issue.Level != IssueSection || issue.Stage != StageExtract || issue.Code != IssuePageUnread || !strings.Contains(issue.Detail, "page 1 of 5") {
		t.Fatalf("issue = %+v", issue)
	}
	// A partial read must never be reused as if it were complete.
	if !partialExtraction(got.issues) {
		t.Fatal("expected the result to count as partial")
	}
}
