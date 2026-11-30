package core

import (
	"testing"

	"wmpfworkbench/internal/netdb"
)

func TestDiffJSONReportsPaths(t *testing.T) {
	a := map[string]any{
		"code": 0,
		"data": map[string]any{"id": 1, "name": "a", "gone": true},
		"list": []any{1, 2},
	}
	b := map[string]any{
		"code": 1,
		"data": map[string]any{"id": 1, "name": "b", "new": "x"},
		"list": []any{1, 3},
	}
	added, removed, changed := []string{}, []string{}, []string{}
	diffJSON(a, b, "", &added, &removed, &changed)
	if len(added) != 1 || added[0] != "data.new" {
		t.Fatalf("added=%v", added)
	}
	if len(removed) != 1 || removed[0] != "data.gone" {
		t.Fatalf("removed=%v", removed)
	}
	if len(changed) != 3 {
		t.Fatalf("changed=%v", changed)
	}
	want := map[string]bool{"code": true, "data.name": true, "list[1]": true}
	for _, c := range changed {
		if !want[c] {
			t.Fatalf("unexpected changed path %q", c)
		}
	}
}

func TestCompareBodiesTextFallback(t *testing.T) {
	a := &netdb.Record{Body: []byte("line1\nline2")}
	b := &netdb.Record{Body: []byte("line1")}
	out := compareBodies(a, b)
	if out["kind"] != "text" {
		t.Fatalf("kind=%v", out["kind"])
	}
	if out["a_lines"] != 2 || out["b_lines"] != 1 {
		t.Fatalf("lines=%v/%v", out["a_lines"], out["b_lines"])
	}
}
