package ingest

import (
	"encoding/json"
	"strings"
)

// citing turns quote-style fixture replies into citations: each quote cites the block that holds
// it, or an unknown block when none does. Other replies pass through.
func citing(reply json.RawMessage, text string) json.RawMessage {
	var raw struct {
		Candidates []map[string]any `json:"candidates"`
	}
	if json.Unmarshal(reply, &raw) != nil || raw.Candidates == nil {
		return reply
	}
	for _, c := range raw.Candidates {
		quote, ok := c["supporting_excerpt"].(string)
		if !ok {
			continue
		}
		delete(c, "supporting_excerpt")
		for _, name := range []string{"scope", "category"} { // older fixtures leave these out
			if _, ok := c[name]; !ok {
				c[name] = nil
			}
		}
		id := "b999"
		for _, line := range strings.Split(text, "\n") {
			if strings.Contains(line, quote) {
				id, _, _ = strings.Cut(line, " ")
			}
		}
		c["merchant_blocks"], c["offer_blocks"], c["detail_blocks"] = []string{id}, []string{id}, []string{}
	}
	out, err := json.Marshal(raw)
	if err != nil {
		panic(err)
	}
	return out
}
