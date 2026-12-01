package ingest

import (
	"bytes"
	"fmt"
	"math"
	"sort"
	"strings"

	"github.com/ledongthuc/pdf"
)

type pdfCell struct {
	xStart   float64
	xEnd     float64
	y        float64
	fontSize float64
	text     string
}

type pdfBlockGroup struct {
	yTop    float64 // higher Y in PDF coordinates (top of page)
	yBottom float64 // lower Y in PDF coordinates
	text    string
}

func (g pdfBlockGroup) middle() float64 { return (g.yTop + g.yBottom) / 2 }

// pdfRowTolerance is how far apart, in points, the middles of two cells in one row may be.
// It is about one line of 10pt text, well under the distance between neighbouring rows.
const pdfRowTolerance = 10.0

// extractPDFText extracts plain text and numbered blocks from a PDF document.
// For 2-column table pages (common in VSO/military discount PDFs), wrapped merchant names
// and their adjacent offer descriptions are paired into single BlockTableRow blocks so
// grounding ties each offer to its full merchant name.
// A page that gives no text is returned as an issue: the reader can fail without an error.
func extractPDFText(body []byte) (cleaned string, blocks []Block, issues []SourceIssue, err error) {
	defer func() {
		if r := recover(); r != nil {
			cleaned, blocks, issues, err = "", nil, nil, fmt.Errorf("PDF parse panic: %v", r)
		}
	}()
	reader, err := pdf.NewReader(bytes.NewReader(body), int64(len(body)))
	if err != nil {
		return "", nil, nil, fmt.Errorf("PDF parse error: %w", err)
	}

	var outBlocks []Block
	var allLines []string
	addBlock := func(kind BlockKind, text string) {
		t := normalizePDFLine(text)
		if t == "" {
			return
		}
		outBlocks = append(outBlocks, Block{
			ID:   BlockID(fmt.Sprintf("b%d", len(outBlocks)+1)),
			Kind: kind,
			Text: t,
		})
		allLines = append(allLines, t)
	}

	for p := 1; p <= reader.NumPage(); p++ {
		page := reader.Page(p)
		if page.V.IsNull() {
			issues = append(issues, unreadPDFPage(p, reader.NumPage(), "the page object is missing"))
			continue
		}
		before := len(outBlocks)
		rows, rErr := page.GetTextByRow()
		if rErr != nil {
			plain, pErr := page.GetPlainText(nil)
			if pErr == nil {
				for _, ln := range strings.Split(plain, "\n") {
					addBlock(BlockParagraph, ln)
				}
			}
		} else if cells := extractPageCells(rows); len(cells) > 0 {
			if splitX, ok := detectTwoColumnSplit(cells); ok {
				emitTwoColumnBlocks(cells, splitX, addBlock)
			} else {
				for _, row := range rows {
					if line := joinPDFRow(row.Content); line != "" {
						addBlock(BlockParagraph, line)
					}
				}
			}
		}
		if len(outBlocks) == before {
			issues = append(issues, unreadPDFPage(p, reader.NumPage(), pdfPageProblem(page, rErr)))
		}
	}

	if len(outBlocks) == 0 {
		return "", nil, issues, nil
	}
	return strings.Join(allLines, "\n"), outBlocks, issues, nil
}

func unreadPDFPage(page, total int, reason string) SourceIssue {
	return SourceIssue{
		Level: IssueSection, Stage: StageExtract, Code: IssuePageUnread,
		Detail: fmt.Sprintf("PDF page %d of %d gave no text (%s). Any offers on it are missing.", page, total, reason),
	}
}

// pdfPageProblem asks the reader's other text path why a page was empty, since the first
// one can return nothing without saying why.
func pdfPageProblem(page pdf.Page, rowErr error) (reason string) {
	defer func() {
		if r := recover(); r != nil {
			reason = fmt.Sprintf("reader panic: %v", r)
		}
	}()
	if _, err := page.GetPlainText(nil); err != nil {
		return err.Error()
	}
	if rowErr != nil {
		return rowErr.Error()
	}
	return "it may be blank or an image"
}

func extractPageCells(rows pdf.Rows) []pdfCell {
	var cells []pdfCell
	for _, row := range rows {
		if len(row.Content) == 0 {
			continue
		}
		words := make([]pdf.Text, len(row.Content))
		copy(words, row.Content)
		sort.Slice(words, func(i, j int) bool { return words[i].X < words[j].X })

		var buf strings.Builder
		var startX, prevEnd, fontSize float64
		hasStart := false
		flush := func() {
			if t := normalizePDFLine(buf.String()); t != "" {
				cells = append(cells, pdfCell{
					xStart:   startX,
					xEnd:     prevEnd,
					y:        float64(row.Position),
					fontSize: fontSize,
					text:     t,
				})
			}
			buf.Reset()
			hasStart = false
		}
		for _, w := range words {
			if w.S == "" {
				continue
			}
			fs := w.FontSize
			if fs <= 0 {
				fs = 10
			}
			if !hasStart {
				startX = w.X
				fontSize = fs
				hasStart = true
			} else {
				gap := w.X - prevEnd
				colGap := math.Max(fs*1.2, 12.0)
				wordGap := math.Max(fs*0.2, 1.5)
				if gap > colGap {
					flush()
					startX = w.X
					fontSize = fs
					hasStart = true
				} else if gap > wordGap {
					buf.WriteByte(' ')
				}
			}
			buf.WriteString(w.S)
			prevEnd = w.X + w.W
		}
		flush()
	}
	return cells
}

// detectTwoColumnSplit finds the two dominant left-aligned X columns on a page (each with
// >=4 cells aligned within ~8pt) separated by at least 60pt, and returns their midpoint.
func detectTwoColumnSplit(cells []pdfCell) (float64, bool) {
	if len(cells) < 8 {
		return 0, false
	}
	// Bucket xStart values to nearest 8pt to find true column alignments (ignoring outliers).
	counts := make(map[int]int)
	for _, c := range cells {
		bucket := int(math.Round(c.xStart/8.0)) * 8
		counts[bucket]++
	}
	type col struct {
		x     int
		count int
	}
	var cols []col
	for x, n := range counts {
		if n >= 4 {
			cols = append(cols, col{x: x, count: n})
		}
	}
	if len(cols) < 2 {
		return 0, false
	}
	// Pick the two most populated aligned columns.
	sort.Slice(cols, func(i, j int) bool { return cols[i].count > cols[j].count })
	c1, c2 := cols[0].x, cols[1].x
	if c1 > c2 {
		c1, c2 = c2, c1
	}
	if c2-c1 < 60 {
		return 0, false
	}
	return float64(c1+c2) / 2.0, true
}

func emitTwoColumnBlocks(cells []pdfCell, splitX float64, addBlock func(BlockKind, string)) {
	var leftCells, rightCells []pdfCell
	for _, c := range cells {
		if c.xStart < splitX {
			leftCells = append(leftCells, c)
		} else {
			rightCells = append(rightCells, c)
		}
	}

	leftGroups := groupVerticalCells(leftCells)
	rightGroups := groupVerticalCells(rightCells)
	// A table centres each cell vertically, so a description belongs to the name whose middle
	// is level with its own. Where text starts is no guide: a two-line description starts
	// above its one-line name, close to the row before.
	usedRight := make([]bool, len(rightGroups))
	matched := make([][]string, len(leftGroups))
	for j, rg := range rightGroups {
		nearest, distance := -1, pdfRowTolerance
		for i, lg := range leftGroups {
			if d := math.Abs(lg.middle() - rg.middle()); d <= distance {
				nearest, distance = i, d
			}
		}
		// Text level with no name stays on its own rather than joining another business.
		if nearest >= 0 {
			matched[nearest] = append(matched[nearest], rg.text)
			usedRight[j] = true
		}
	}

	for i, lg := range leftGroups {
		if len(matched[i]) > 0 {
			addBlock(BlockTableRow, lg.text+" — "+strings.Join(matched[i], " "))
		} else {
			addBlock(BlockParagraph, lg.text)
		}
	}
	for j, rg := range rightGroups {
		if !usedRight[j] {
			addBlock(BlockParagraph, rg.text)
		}
	}
}

func groupVerticalCells(cells []pdfCell) []pdfBlockGroup {
	if len(cells) == 0 {
		return nil
	}
	// Sort top-to-bottom (higher Y first in PDF coordinate space).
	sorted := make([]pdfCell, len(cells))
	copy(sorted, cells)
	sort.Slice(sorted, func(i, j int) bool {
		if math.Abs(sorted[i].y-sorted[j].y) > 1.0 {
			return sorted[i].y > sorted[j].y
		}
		return sorted[i].xStart < sorted[j].xStart
	})

	var groups []pdfBlockGroup
	cur := pdfBlockGroup{yTop: sorted[0].y, yBottom: sorted[0].y, text: sorted[0].text}
	prevFS := sorted[0].fontSize
	for i := 1; i < len(sorted); i++ {
		c := sorted[i]
		lineSpacing := cur.yBottom - c.y
		maxWrapGap := math.Max(prevFS*1.65, 16.0)
		if lineSpacing >= -2.0 && lineSpacing <= maxWrapGap {
			cur.text = cur.text + " " + c.text
			if c.y < cur.yBottom {
				cur.yBottom = c.y
			}
		} else {
			groups = append(groups, cur)
			cur = pdfBlockGroup{yTop: c.y, yBottom: c.y, text: c.text}
		}
		prevFS = c.fontSize
	}
	groups = append(groups, cur)
	return groups
}

func joinPDFRow(words []pdf.Text) string {
	var b strings.Builder
	prevEnd := -1.0
	for _, word := range words {
		if word.S == "" {
			continue
		}
		if prevEnd >= 0 {
			gap := word.X - prevEnd
			threshold := word.FontSize * 0.2
			if threshold <= 0 {
				threshold = 1.5
			}
			if gap > threshold {
				b.WriteByte(' ')
			}
		}
		b.WriteString(word.S)
		prevEnd = word.X + word.W
	}
	return normalizePDFLine(b.String())
}

func normalizePDFLine(s string) string {
	return strings.Join(strings.Fields(strings.ReplaceAll(s, "\u00a0", " ")), " ")
}
