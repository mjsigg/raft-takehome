package ingest

import (
	"strings"
	"testing"
)

func TestPageCoverage(t *testing.T) {
	doc := SourceDocument{Blocks: []Block{{ID: "b1", Kind: BlockHeading, Text: "Deals"}, {ID: "b2", Kind: BlockParagraph, Text: "Cited"},
		{ID: "b3", Kind: BlockParagraph, Text: strings.Repeat("é", 200)}, {ID: "b4", Kind: BlockOther, Text: "Date"}}}
	if PageCoverage(doc) != nil {
		t.Error("a page with no citations has no coverage")
	}
	doc.Candidates = []SourceCandidate{{Citations: &Citations{Merchant: []BlockID{"b1"}, Offer: []BlockID{"b2"}, Details: []BlockID{"b4"}}},
		{State: CandidateError}}
	got := PageCoverage(doc)
	if got.Blocks != 3 || got.Cited != 2 || len(got.Uncited) != 1 || got.Uncited[0].ID != "b3" || len([]rune(got.Uncited[0].Text)) != 161 {
		t.Errorf("%+v", got)
	}
}
