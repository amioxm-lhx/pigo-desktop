package repowiki

import "testing"

// MCP serve returns BuildGraph's Graph directly (it does not pass through the
// CLI's writeJSON normalization), so the graph itself must never carry nil
// slices. Otherwise an unbuilt repository makes get_dependency_graph emit
// `"nodes": null` and the desktop renderer crashes on `.length`.
func TestBuildGraphReturnsEmptySlices(t *testing.T) {
	root := t.TempDir()
	g, err := BuildGraph([]string{root}, t.TempDir())
	if err != nil {
		t.Fatalf("BuildGraph on an unbuilt root: %v", err)
	}
	if g.Nodes == nil || g.Edges == nil || g.Roots == nil {
		t.Fatalf("nil graph slices: nodes=%v edges=%v roots=%v",
			g.Nodes == nil, g.Edges == nil, g.Roots == nil)
	}
	if len(g.Nodes) != 0 || len(g.Edges) != 0 {
		t.Fatalf("unbuilt graph should be empty, got %d nodes / %d edges",
			len(g.Nodes), len(g.Edges))
	}
}
