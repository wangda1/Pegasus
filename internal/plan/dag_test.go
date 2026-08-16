package plan

import "testing"

func TestTopoLayers(t *testing.T) {
	tasks := []Task{
		{ID: "A"},
		{ID: "B", DependsOn: []string{"A"}},
		{ID: "C", DependsOn: []string{"A"}},
		{ID: "D", DependsOn: []string{"B", "C"}},
	}
	layers, err := topoLayers(tasks)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(layers) != 3 {
		t.Fatalf("want 3 layers, got %d: %+v", len(layers), layers)
	}
	if len(layers[0]) != 1 || layers[0][0].ID != "A" {
		t.Fatalf("layer 0 should be [A], got %+v", layers[0])
	}
	if len(layers[1]) != 2 { // B and C are independent
		t.Fatalf("layer 1 should have B and C, got %+v", layers[1])
	}
}

func TestTopoLayersCycle(t *testing.T) {
	tasks := []Task{
		{ID: "A", DependsOn: []string{"B"}},
		{ID: "B", DependsOn: []string{"A"}},
	}
	if _, err := topoLayers(tasks); err == nil {
		t.Fatal("expected cycle error, got nil")
	}
}

func TestParallelGroups(t *testing.T) {
	// Two read-only parallelizable tasks may batch; a writer runs alone.
	layer := []Task{
		{ID: "R1", Parallelizable: true, RiskLevel: "low", ReadSet: []string{"a/**"}},
		{ID: "R2", Parallelizable: true, RiskLevel: "low", ReadSet: []string{"b/**"}},
		{ID: "W1", Parallelizable: true, RiskLevel: "low", WriteSet: []string{"c/**"}},
	}
	groups := parallelGroups(layer)
	if len(groups) != 2 {
		t.Fatalf("want 2 groups (one parallel batch + one writer), got %d: %+v", len(groups), groups)
	}
	if len(groups[0]) != 2 {
		t.Fatalf("first group should batch R1,R2, got %+v", groups[0])
	}
	if len(groups[1]) != 1 || groups[1][0].ID != "W1" {
		t.Fatalf("writer should be serial singleton, got %+v", groups[1])
	}
}

func TestParallelGroupsConflict(t *testing.T) {
	// Read-only but conflicting on the same root → must not batch together.
	layer := []Task{
		{ID: "R1", Parallelizable: true, RiskLevel: "low", ReadSet: []string{"pkg/**"}},
		{ID: "R2", Parallelizable: true, RiskLevel: "low", ReadSet: []string{"pkg/**"}},
	}
	// Reads don't conflict with reads, so these DO batch.
	if got := len(parallelGroups(layer)); got != 1 {
		t.Fatalf("two readers should batch into 1 group, got %d", got)
	}
}
