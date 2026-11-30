package ingest

import "slices"

// Coverage says how much of a page's text some offer cites. An uncited block is not always a
// missed offer, but a missed offer is always in an uncited block or beside one that was cited.
type Coverage struct {
	Blocks  int     `json:"blocks"` // headings are not counted
	Cited   int     `json:"cited"`
	Uncited []Block `json:"uncited"` // text shortened, links left out
}

const uncitedTextRunes = 160

// PageCoverage returns nil when the saved offers cite no blocks.
func PageCoverage(doc SourceDocument) *Coverage {
	cited := make(map[BlockID]bool)
	for _, c := range doc.Candidates {
		if c.Citations == nil {
			continue
		}
		for _, id := range slices.Concat(c.Citations.Merchant, c.Citations.Offer, c.Citations.Details) {
			cited[id] = true
		}
	}
	if len(cited) == 0 || len(doc.Blocks) == 0 {
		return nil
	}
	out := Coverage{Uncited: make([]Block, 0)}
	for _, b := range doc.Blocks {
		if b.Kind == BlockHeading {
			continue
		}
		out.Blocks++
		if cited[b.ID] {
			out.Cited++
			continue
		}
		text := []rune(b.Text)
		if len(text) > uncitedTextRunes {
			text = append(text[:uncitedTextRunes:uncitedTextRunes], '…')
		}
		out.Uncited = append(out.Uncited, Block{ID: b.ID, Kind: b.Kind, Text: string(text)})
	}
	return &out
}
