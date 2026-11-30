package ingest

import (
	"fmt"
	"net/url"
	"strings"

	"golang.org/x/net/html"
)

type BlockID string

type BlockKind string

const (
	BlockHeading   BlockKind = "heading"
	BlockParagraph BlockKind = "paragraph"
	BlockListItem  BlockKind = "list_item"
	BlockTableRow  BlockKind = "table_row"
	BlockOther     BlockKind = "other"
)

// Block is one piece of a page, stored once and cited by ID.
type Block struct {
	ID       BlockID   `json:"id"`
	Kind     BlockKind `json:"kind"`
	Headings []BlockID `json:"headings,omitempty"` // the headings above it, outermost first
	Text     string    `json:"text"`
	Links    []Link    `json:"links,omitempty"`
}

// Link is a public link inside a block.
type Link struct {
	Text string `json:"text"`
	Href string `json:"href"`
}

var blockElements = map[string]BlockKind{
	"h1": BlockHeading, "h2": BlockHeading, "h3": BlockHeading, "h4": BlockHeading, "h5": BlockHeading, "h6": BlockHeading,
	"p": BlockParagraph, "blockquote": BlockParagraph, "dt": BlockParagraph, "dd": BlockParagraph, "figcaption": BlockParagraph,
	"li": BlockListItem, "tr": BlockTableRow,
	"div": BlockOther, "section": BlockOther, "article": BlockOther, "main": BlockOther, "header": BlockOther,
	"ul": BlockOther, "ol": BlockOther, "dl": BlockOther, "table": BlockOther, "button": BlockOther, "option": BlockOther,
}

// PageBlocks puts every visible character of the page in exactly one block, in page order. base
// resolves relative links and may be nil.
func PageBlocks(root *html.Node, base *url.URL) []Block {
	var links []Link // in the block being read
	var blocks []Block
	var buf strings.Builder
	var above [7]BlockID // the current heading at each level
	kind, level := BlockOther, 0

	flush := func() {
		text := strings.Join(strings.Fields(buf.String()), " ")
		buf.Reset()
		if text == "" {
			return
		}
		block := Block{ID: BlockID(fmt.Sprintf("b%d", len(blocks)+1)), Kind: kind, Text: text, Links: links}
		links = nil
		for i := 1; i <= 6; i++ {
			if above[i] != "" && (level == 0 || i < level) {
				block.Headings = append(block.Headings, above[i])
			}
		}
		if level > 0 {
			above[level] = block.ID
			for i := level + 1; i <= 6; i++ {
				above[i] = ""
			}
		}
		blocks = append(blocks, block)
	}

	// Rows and headings are single blocks, so everything inside them is inline.
	var walk func(n *html.Node, inline bool)
	walk = func(n *html.Node, inline bool) {
		if isNoiseContainer(n) {
			return
		}
		if n.Type == html.TextNode {
			buf.WriteString(n.Data)
			return
		}
		if n.Type == html.ElementNode && n.Data == "a" {
			if href, err := url.Parse(strings.TrimSpace(sourceAttr(n, "href"))); err == nil {
				if base != nil {
					href = base.ResolveReference(href)
				}
				if target, err := ParsePublicSourceURL(href.String()); err == nil {
					if label := visibleNodeText(n); label != "" {
						links = append(links, Link{Text: label, Href: target.String()})
					}
				}
			}
		}
		var next BlockKind
		starts := false
		if n.Type == html.ElementNode {
			next, starts = blockElements[n.Data]
			switch {
			case n.Data == "br" && !inline:
				flush()
			case starts && inline, n.Data == "br", n.Data == "td", n.Data == "th":
				buf.WriteByte(' ')
				starts = false
			}
		}
		outerKind, outerLevel := kind, level
		if starts {
			flush()
			kind, level = next, 0
			if next == BlockHeading {
				level = int(n.Data[1] - '0')
			}
		}
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c, inline || starts && (next == BlockHeading || next == BlockTableRow))
		}
		if starts {
			flush()
			kind, level = outerKind, outerLevel
		}
	}
	walk(root, false)
	flush()
	return blocks
}

// chunkBlocks groups whole blocks up to maxChars.
func chunkBlocks(blocks []Block, maxChars int) [][]Block {
	var chunks [][]Block
	var current []Block
	size := 0
	for _, b := range blocks {
		if size > 0 && size+len(b.Text) > maxChars {
			chunks = append(chunks, current)
			current, size = nil, 0
		}
		current = append(current, b)
		size += len(b.Text)
	}
	if size > 0 {
		chunks = append(chunks, current)
	}
	return chunks
}

// withHeadings adds the headings above some blocks, in page order, so they can be cited too.
func withHeadings(some, page []Block) []Block {
	want := make(map[BlockID]bool, len(some))
	for _, b := range some {
		want[b.ID] = true
		for _, id := range b.Headings {
			want[id] = true
		}
	}
	var out []Block
	for _, b := range page {
		if want[b.ID] {
			out = append(out, b)
		}
	}
	return out
}

// textBlocks cuts text that has no page structure, such as a video transcript.
func textBlocks(text string) []Block {
	var blocks []Block
	for i, part := range splitAtSentenceBoundary(text, 1000, len(text)) {
		blocks = append(blocks, Block{ID: BlockID(fmt.Sprintf("b%d", i+1)), Kind: BlockOther, Text: part})
	}
	return blocks
}
