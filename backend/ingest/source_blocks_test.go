package ingest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/mjsigg/raft-takehome/backend/ai"
	"golang.org/x/net/html"
)

const divPage = `<html><body><nav>Menu</nav><div><div><span>Veterans Day</span> <b>Deals</b></div>
<div class="card"><h2><div>Denny's</div></h2><div>Free <em>Grand Slam</em>.<br>Dine-in only.</div></div>
<div class="card"><h2>Prince St. <br>Pizza</h2>Free slice on Nov. 11, 2026.<div>With ID.</div>All locations.</div>
<table><tr><th>Store</th><th>Deal</th></tr><tr><td>Target</td><td><p>10% off</p></td></tr></table>
<ul><li>Kohl's: 30% off<ul><li>In store</li></ul></li></ul></div><footer>About</footer></body></html>`

func parseBlocks(t *testing.T, page string) (*html.Node, []Block) {
	t.Helper()
	root, err := html.Parse(strings.NewReader(page))
	if err != nil {
		t.Fatal(err)
	}
	return root, PageBlocks(root, nil)
}

func TestPageBlocksLoseNoText(t *testing.T) {
	root, blocks := parseBlocks(t, divPage)
	squash := func(s string) string { return strings.Join(strings.Fields(s), "") }
	var all strings.Builder
	var lines []string
	for _, b := range blocks {
		all.WriteString(b.Text)
		lines = append(lines, fmt.Sprintf("%s %s %v %s", b.ID, b.Kind, b.Headings, b.Text))
	}
	if squash(all.String()) != squash(visibleNodeText(root)) {
		t.Errorf("text changed:\n%s\n%s", all.String(), visibleNodeText(root))
	}
	want := []string{
		"b1 other [] Veterans Day Deals",
		"b2 heading [] Denny's",
		"b3 other [b2] Free Grand Slam.",
		"b4 other [b2] Dine-in only.",
		"b5 heading [] Prince St. Pizza",
		"b6 other [b5] Free slice on Nov. 11, 2026.",
		"b7 other [b5] With ID.",
		"b8 other [b5] All locations.",
		"b9 table_row [b5] Store Deal",
		"b10 table_row [b5] Target 10% off",
		"b11 list_item [b5] Kohl's: 30% off",
		"b12 list_item [b5] In store",
	}
	if !slices.Equal(lines, want) {
		t.Errorf("blocks:\n%s", strings.Join(lines, "\n"))
	}
	for _, chunk := range chunkBlocks(blocks, 40) {
		chunk = withHeadings(chunk, blocks)
		for _, b := range chunk {
			for _, id := range b.Headings {
				if !slices.ContainsFunc(chunk, func(c Block) bool { return c.ID == id }) {
					t.Errorf("%s was sent without its heading %s", b.ID, id)
				}
			}
		}
	}
}

func TestParseCitedOffer(t *testing.T) {
	_, blocks := parseBlocks(t, divPage)
	roundup := SourceDocument{GateKind: "roundup", GateProvider: ai.ProviderJev}
	venue := SourceDocument{GateKind: kindSingleVenue, GateProvider: ai.ProviderJev}
	offer := func(merchant, m, o, d string) string {
		return fmt.Sprintf(`{"observed_merchant":%q,"offer_summary":"a deal","scope":null,"category":"food_drink","stated_dates":null,"year":null,"valid_from":null,"valid_through":null,"eligibility":["veterans"],"requires_id":null,"id_proof":null,"location_scope":null,"merchant_blocks":%s,"offer_blocks":%s,"detail_blocks":%s}`, merchant, m, o, d)
	}
	for _, tc := range []struct {
		name, raw string
		doc       SourceDocument
		want      string // the excerpt, or "" when rejected
	}{
		{"named by its heading", offer("Denny’s", `["b2"]`, `["b3"]`, `["b4"]`), roundup, "Denny's\nFree Grand Slam.\nDine-in only."},
		{"named in the offer block", offer("Kohl's", `["b11"]`, `["b11"]`, `[]`), roundup, "Kohl's: 30% off"},
		{"another listing's merchant", offer("Denny's", `["b2"]`, `["b6"]`, `[]`), roundup, ""},
		{"single venue names it elsewhere", offer("Denny's", `["b2"]`, `["b6"]`, `[]`), venue, "Denny's\nFree slice on Nov. 11, 2026."},
		{"part of a name is still whole words only", offer("Den", `["b2"]`, `["b3"]`, `[]`), roundup, ""},
		{"no merchant block", offer("Denny's", `[]`, `["b3"]`, `[]`), roundup, ""},
		{"no offer block", offer("Denny's", `["b2"]`, `[]`, `[]`), roundup, ""},
		{"unknown block", offer("Denny's", `["b2"]`, `["b99"]`, `[]`), roundup, ""},
		{"unknown detail block", offer("Denny's", `["b2"]`, `["b3"]`, `["x"]`), roundup, ""},
		{"bad category", strings.Replace(offer("Denny's", `["b2"]`, `["b3"]`, `[]`), "food_drink", "restaurants", 1), roundup, ""},
		{"missing citations", `{"observed_merchant":"Denny's","offer_summary":"a deal"}`, roundup, ""},
		{"extra key", strings.Replace(offer("Denny's", `["b2"]`, `["b3"]`, `[]`), `"scope"`, `"x":1,"scope"`, 1), roundup, ""},
	} {
		got, err := ParseCitedOffer(json.RawMessage(tc.raw), blocks, tc.doc)
		if got.excerpt != tc.want || (err == nil) != (tc.want != "") {
			t.Errorf("%s: %q, %v", tc.name, got.excerpt, err)
		}
	}

	stated := strings.Replace(offer("Prince St. Pizza", `["b5"]`, `["b6"]`, `["b8"]`), `"stated_dates":null,"year":null`, `"stated_dates":"Nov. 11, 2026","year":2026`, 1)
	got, err := ParseCitedOffer(json.RawMessage(stated), blocks, roundup)
	if err != nil || got.listing.Year == nil || *got.listing.Year != 2026 || len(got.issues) != 0 {
		t.Errorf("stated date: %+v, %v", got, err)
	}
	uncited := strings.Replace(offer("Denny's", `["b2"]`, `["b3"]`, `[]`), `"stated_dates":null`, `"stated_dates":"Nov. 11, 2026"`, 1)
	got, err = ParseCitedOffer(json.RawMessage(uncited), blocks, roundup)
	if err != nil || got.listing.StatedDates != nil || len(got.issues) != 1 {
		t.Errorf("a date from an uncited block was kept: %+v, %v", got, err)
	}
}

// The model once stopped partway through a section, and once ran out of output. Neither may lose
// merchants silently.
func TestCitedExtractionRecovers(t *testing.T) {
	var page strings.Builder
	page.WriteString("<main><h2>Veterans Day 2026</h2>")
	for i := range 8 {
		fmt.Fprintf(&page, "<p>Shop %d: Veterans get a free item.</p>", i)
	}
	page.WriteString("</main>")
	_, blocks := parseBlocks(t, page.String())
	offer := func(line, summary string) string {
		id, rest, _ := strings.Cut(line, " paragraph: ")
		name, _, _ := strings.Cut(rest, ":")
		return fmt.Sprintf(`{"observed_merchant":%q,"offer_summary":%q,"scope":null,"category":null,"stated_dates":null,"year":2026,"valid_from":null,"valid_through":null,"eligibility":[],"requires_id":null,"id_proof":null,"location_scope":null,"merchant_blocks":[%q],"offer_blocks":[%q],"detail_blocks":["b1"]}`, name, summary, id, id)
	}
	all := func(text string) []string {
		var out []string
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, "Shop") {
				out = append(out, offer(line, "free item"))
			}
		}
		return out
	}
	reply := func(offers []string) (json.RawMessage, error) {
		return json.RawMessage(`{"candidates":[` + strings.Join(offers, ",") + `]}`), nil
	}
	limits := testLimits
	limits.ChunkConcurrency = 1
	for _, tc := range []struct {
		name    string
		model   func(call int, text string) (json.RawMessage, error)
		offers  int
		review  int
		section int
		calls   int
	}{
		{"complete", func(_ int, text string) (json.RawMessage, error) { return reply(all(text)) }, 8, 0, 0, 1},
		{"stopped early with a blank offer", func(call int, text string) (json.RawMessage, error) {
			if call == 1 {
				return reply(append(all(text)[:2], `{"observed_merchant":"","offer_summary":""}`))
			}
			return reply(all(text))
		}, 8, 0, 0, 2},
		{"stopped early cleanly", func(call int, text string) (json.RawMessage, error) {
			if call == 1 {
				return reply(all(text)[:4])
			}
			return reply(all(text))
		}, 8, 0, 0, 2},
		{"out of output", func(call int, text string) (json.RawMessage, error) {
			if call == 1 {
				return nil, errors.New("max_tokens")
			}
			return reply(all(text))
		}, 8, 0, 0, 3},
		{"half still fails", func(call int, text string) (json.RawMessage, error) {
			if call != 3 {
				return nil, errors.New("max_tokens")
			}
			return reply(all(text))
		}, 5, 0, 1, 3},
		{"never right", func(_ int, text string) (json.RawMessage, error) {
			return reply([]string{strings.Replace(all(text)[0], `"Shop`, `"Nobody`, 1)})
		}, 0, 1, 0, 2},
		{"two offers on one block merge", func(_ int, text string) (json.RawMessage, error) {
			lines := strings.Split(text, "\n")
			return reply(append(all(text), offer(lines[1], "a second item")))
		}, 8, 0, 0, 1},
	} {
		calls := 0
		model := sourceFixtureExtractor(func(_ context.Context, _, text string, _ json.RawMessage) (json.RawMessage, error) {
			calls++
			return tc.model(calls, text)
		})
		got, issues, _ := extractCitedCandidates(context.Background(), model, blocks, SourceDocument{GateKind: "roundup"}, SourceOptions{Limits: limits})
		offers, review, section := 0, 0, 0
		for _, c := range got {
			if c.State == CandidateError {
				review++
			} else {
				offers++
				if c.Citations == nil || c.Listing.Year == nil {
					t.Errorf("%s: %s lost its citations or its heading year", tc.name, c.Listing.ObservedMerchant)
				}
			}
		}
		for _, issue := range issues {
			if issue.Level == IssueSection {
				section++
			}
		}
		if offers != tc.offers || review != tc.review || section != tc.section || calls != tc.calls {
			t.Errorf("%s: %d offers, %d review, %d section issues, %d calls; want %d, %d, %d, %d", tc.name, offers, review, section, calls, tc.offers, tc.review, tc.section, tc.calls)
		}
	}
}

func TestOfferLinkStaysInItsBlocks(t *testing.T) {
	_, blocks := parseBlocks(t, `<main><p><a href="https://a.example/quotes">Veterans Day</a> is here.</p>
<p><a href="https://d.example/">Denny's</a> gives a free meal. <a href="https://a.example/terms">Terms</a></p>
<h3><a href="https://t.example/">Target</a></h3><p>10% off.</p>
<p>Kohl's gives 30% off on Veterans Day. <a href="https://k.example/sale">See the sale</a></p>
<p>Publix gives 10% off on Veterans Day.</p></main>`)
	for _, tc := range []struct {
		merchant string
		m, o     BlockID
		want     string
	}{
		{"Denny’s", "b2", "b2", "https://d.example/"},
		{"Target", "b3", "b4", "https://t.example/"},
		{"Kohl's", "b5", "b5", "https://k.example/sale"},
		{"Publix", "b6", "b6", ""},
	} {
		offer := CitedOffer{listing: ObservedListing{ObservedMerchant: tc.merchant}, cites: Citations{Merchant: []BlockID{tc.m}, Offer: []BlockID{tc.o}}}
		if got := offerLink(offer, blocks, "https://page.example/"); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.merchant, got, tc.want)
		}
	}
}

func TestTitlesAreNotSeparateOffers(t *testing.T) {
	_, blocks := parseBlocks(t, `<main><h2>Grill Offers Free Meal</h2><p>Veterans get a free meal.</p><h2>Grill Offers Pie</h2><h2>Diner Deals</h2><p>Grill gives soup.</p></main>`)
	offer := func(merchant string, id BlockID) CitedOffer {
		return CitedOffer{listing: ObservedListing{ObservedMerchant: merchant}, cites: Citations{Merchant: []BlockID{id}, Offer: []BlockID{id}}}
	}
	got := dropTitles([]CitedOffer{offer("Grill", "b1"), offer("Grill", "b2"), offer("Grill", "b3"), offer("Other", "b1"), offer("Grill", "b5")}, blocks)
	var kept []string
	for _, o := range got {
		kept = append(kept, o.listing.ObservedMerchant+string(o.cites.Offer[0]))
	}
	if want := []string{"Grillb2", "Grillb3", "Otherb1", "Grillb5"}; !slices.Equal(kept, want) {
		t.Errorf("kept %v, want %v", kept, want)
	}
}
