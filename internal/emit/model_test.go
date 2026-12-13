package emit

import (
	"encoding/json"
	"testing"

	"github.com/fuyaoai/megrez/internal/layout"
)

// An empty page must still serialise blocks as [], never null.
func TestFromLayoutEmptyPageBlocksIsEmptyArray(t *testing.T) {
	blocks, _ := FromLayout(&layout.Page{}, 2, "system-ocr")
	if blocks == nil {
		t.Fatal("FromLayout returned nil blocks")
	}
	pg := Page{Number: 2, Blocks: blocks, Route: Route{Decision: "ocr_system"}}
	b, err := json.Marshal(pg)
	if err != nil {
		t.Fatal(err)
	}
	var probe map[string]any
	if err := json.Unmarshal(b, &probe); err != nil {
		t.Fatal(err)
	}
	if _, ok := probe["blocks"].([]any); !ok {
		t.Fatalf("blocks is not an array in JSON: %s", b)
	}
}
