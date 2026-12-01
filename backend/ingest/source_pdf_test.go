package ingest

import (
	"os"
	"strings"
	"testing"
)

func TestEmitTwoColumnBlocks(t *testing.T) {
	cells := []pdfCell{
		// Row 1: wrapped merchant name on left, offer on right
		{xStart: 40, xEnd: 130, y: 700, fontSize: 10, text: "California Pizza"},
		{xStart: 40, xEnd: 90, y: 688, fontSize: 10, text: "Kitchen"},
		{xStart: 200, xEnd: 500, y: 695, fontSize: 10, text: "Complimentary entree and beverage on Veterans Day."},
		// Row 2
		{xStart: 40, xEnd: 130, y: 650, fontSize: 10, text: "Casey's General"},
		{xStart: 40, xEnd: 80, y: 638, fontSize: 10, text: "Store"},
		{xStart: 200, xEnd: 480, y: 645, fontSize: 10, text: "Free coffee for veterans on Nov 11."},
		// Row 3 & 4 (to meet >=4 cells per side)
		{xStart: 40, xEnd: 120, y: 600, fontSize: 10, text: "Dunkin'"},
		{xStart: 200, xEnd: 460, y: 600, fontSize: 10, text: "Free donut on Veterans Day."},
		{xStart: 40, xEnd: 120, y: 560, fontSize: 10, text: "Great Clips"},
		{xStart: 200, xEnd: 460, y: 560, fontSize: 10, text: "Free haircut on Nov 11."},
	}

	splitX, ok := detectTwoColumnSplit(cells)
	if !ok {
		t.Fatal("expected 2-column split to be detected")
	}

	var got []Block
	emitTwoColumnBlocks(cells, splitX, func(kind BlockKind, text string) {
		got = append(got, Block{Kind: kind, Text: text})
	})

	if len(got) != 4 {
		t.Fatalf("got %d blocks, want 4: %+v", len(got), got)
	}
	if got[0].Kind != BlockTableRow || !strings.Contains(got[0].Text, "California Pizza Kitchen — Complimentary entree") {
		t.Fatalf("row 0 = %+v", got[0])
	}
	if got[1].Kind != BlockTableRow || !strings.Contains(got[1].Text, "Casey's General Store — Free coffee") {
		t.Fatalf("row 1 = %+v", got[1])
	}
}

func TestExtractDAVPDFIfPresent(t *testing.T) {
	data, err := os.ReadFile("/tmp/dav.pdf")
	if err != nil {
		t.Skip("/tmp/dav.pdf not present")
	}
	_, blocks, _, err := extractPDFText(data)
	if err != nil {
		t.Fatal(err)
	}
	tableRows := 0
	foundCPK := false
	foundCaseys := false
	for _, b := range blocks {
		if b.Kind == BlockTableRow {
			tableRows++
		}
		if strings.Contains(b.Text, "California Pizza Kitchen") {
			foundCPK = true
			t.Logf("CPK block (%s): %s", b.Kind, b.Text)
		}
		if strings.Contains(b.Text, "Casey") && strings.Contains(b.Text, "Store") {
			foundCaseys = true
			t.Logf("Casey's block (%s): %s", b.Kind, b.Text)
		}
	}
	t.Logf("Total blocks: %d, table rows: %d", len(blocks), tableRows)
	if !foundCPK || !foundCaseys {
		t.Fatalf("expected merged CPK (%v) and Casey's (%v)", foundCPK, foundCaseys)
	}
}
