package tablet

import (
	"fmt"
	"testing"
)

func TestDocuments(t *testing.T) {
	f, p := newFake(t)
	var ids []string
	for i := range 250 { // more than two pages
		ids = append(ids, fmt.Sprintf("d%03d", i))
	}
	f.add(ids...)
	c, err := Dial(t.Context(), f.addr(), p)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()

	docs, err := c.Documents(t.Context())
	if err != nil || len(docs) != 250 || docs[249].ID != "d249" || docs[0].Reading == "" {
		t.Fatalf("documents: %d, %v", len(docs), err)
	}

	a, err := c.Attribute(t.Context(), "d001")
	if err != nil || len(a.Entries) != 0 || len(a.Performers) != 0 {
		t.Fatalf("empty attribute: %+v, %v", a, err)
	}
	// An empty attribute is written as empty lists, which the tablet requires.
	if err := c.SetAttribute(t.Context(), "d001", Attribute{}); err != nil {
		t.Fatal(err)
	}
	a.Entries = []map[string]any{{"index": "0", "by_user": map[string]any{"caption": "X"}, "performers": []any{"0"}}}
	a.Performers = []map[string]any{{"index": "0", "request": map[string]any{"url": "http://x/"}}}
	if err := c.SetAttribute(t.Context(), "d001", a); err != nil {
		t.Fatal(err)
	}
	got, err := c.Attribute(t.Context(), "d001")
	if err != nil || len(got.Entries) != 1 || got.Entries[0]["by_user"].(map[string]any)["caption"] != "X" {
		t.Fatalf("written attribute: %+v, %v", got, err)
	}

	if _, err := c.Attribute(t.Context(), "gone"); !NotFound(err) {
		t.Errorf("missing document: %v", err)
	}
	if err := c.SetAttribute(t.Context(), "gone", a); !NotFound(err) {
		t.Errorf("writing a missing document: %v", err)
	}

	if id, err := c.Viewing(t.Context()); err != nil || id != "" {
		t.Errorf("nothing open: %q, %v", id, err)
	}
	f.mu.Lock()
	f.viewing = "d007"
	f.mu.Unlock()
	if id, err := c.Viewing(t.Context()); err != nil || id != "d007" {
		t.Errorf("open document: %q, %v", id, err)
	}
}
