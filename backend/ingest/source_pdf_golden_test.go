package ingest

import (
	"os"
	"strings"
	"testing"
	"unicode"
)

// The reader splits some words ("Fre e", "$2 5"), so rows are compared on letters and digits only.
// That is the table pairing under test, not spacing or punctuation.
func lettersAndDigits(s string) string {
	return strings.Map(func(r rune) rune {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return unicode.ToLower(r)
		}
		return -1
	}, s)
}

// The expected rows were typed from the rendered PDF, not from this parser's output.
// Pages 2-5 only: the reader returns no text for page 1. source_pdf_pageloss_test.go covers
// that the loss is reported.
func TestExtractPDFTextPairsDAVRows(t *testing.T) {
	pdfBytes, err := os.ReadFile("testdata/dav-2026.pdf")
	if err != nil {
		t.Fatal(err)
	}
	expected, err := os.ReadFile("testdata/dav-2026-pages2-5.tsv")
	if err != nil {
		t.Fatal(err)
	}
	_, blocks, _, err := extractPDFText(pdfBytes)
	if err != nil {
		t.Fatal(err)
	}
	got := make(map[string]int, len(blocks))
	for _, b := range blocks {
		if b.Kind == BlockTableRow {
			got[lettersAndDigits(b.Text)]++
		}
	}
	rows := strings.Split(strings.TrimSpace(string(expected)), "\n")
	wrong := 0
	for _, row := range rows {
		name, offer, ok := strings.Cut(row, "\t")
		if !ok {
			t.Fatalf("bad expected row %q", row)
		}
		if got[lettersAndDigits(name+offer)] != 1 {
			wrong++
			t.Errorf("missing or wrong row: %s", name)
		}
	}
	if wrong > 0 {
		t.Logf("%d of %d expected rows are wrong", wrong, len(rows))
	}
	if len(blocks) != len(rows) {
		t.Errorf("got %d blocks, want exactly %d: no extra or leftover text", len(blocks), len(rows))
	}
}
