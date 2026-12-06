package document

import "testing"

func TestGeometryKeyChangesWhenReferenceResolves(t *testing.T) {
	d, err := New(Header{Identity: committed(t, "ref-proj"), Format: FormatMarkdown, Open: true}, "lead paragraph\n\nsee [docs] now\n\ntail text\n")
	if err != nil {
		t.Fatal(err)
	}
	before := NewGeometryKey(d, 1, 0)
	if len(d.Block(1).Links) != 0 {
		t.Fatalf("unresolved paragraph links = %+v, want none", d.Block(1).Links)
	}
	next, _, err := d.Append("\n[docs]: https://example.com/\n")
	if err != nil {
		t.Fatal(err)
	}
	if len(next.Block(1).Links) == 0 {
		t.Fatal("paragraph gained no link after its reference definition arrived")
	}
	after := NewGeometryKey(next, 1, 0)
	if after.Block != before.Block {
		t.Fatalf("finished block key changed from %+v to %+v, want the same key so the test isolates the projection", before.Block, after.Block)
	}
	if after == before {
		t.Fatal("geometry key did not change when the reference resolution changed the projection")
	}
}

func TestGeometryKeyCarriesTheShapingVersionAndSeparatesFontsAndInlineBoxes(t *testing.T) {
	d, err := New(Header{Identity: committed(t, "key-parts"), Format: FormatMarkdown}, "one paragraph\n")
	if err != nil {
		t.Fatal(err)
	}
	key := NewGeometryKey(d, 0, 0)
	if key.Shaping == "" {
		t.Fatal("a new geometry key carries no shaping version")
	}
	if key.Fonts != "" || key.Inline != "" {
		t.Fatalf("a new geometry key already names fonts %q and inline boxes %q", key.Fonts, key.Inline)
	}
	cache := NewCache[int](1 << 10)
	cache.Put(key, 1, 1)
	for name, other := range map[string]GeometryKey{
		"font digest":     {Block: key.Block, Projection: key.Projection, Shaping: key.Shaping, Fonts: "faces-b"},
		"shaping version": {Block: key.Block, Projection: key.Projection, Shaping: key.Shaping + "+1"},
		"inline boxes":    {Block: key.Block, Projection: key.Projection, Shaping: key.Shaping, Inline: "8,6,2;"},
	} {
		if value, ok := cache.Get(other); ok {
			t.Errorf("a key with another %s read geometry %d of the first key", name, value)
		}
	}
	if value, ok := cache.Get(key); !ok || value != 1 {
		t.Fatalf("the first key reads %d, %v, want its own geometry", value, ok)
	}
}
