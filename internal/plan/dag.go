package plan

import "fmt"

// topoLayers returns tasks grouped into dependency layers: every task in layer
// N depends only on tasks in layers < N. Tasks within a layer have no data
// dependency and are candidates for parallel execution. Returns an error if the
// dependency graph contains a cycle.
func topoLayers(tasks []Task) ([][]Task, error) {
	byID := make(map[string]Task, len(tasks))
	indeg := make(map[string]int, len(tasks))
	for _, t := range tasks {
		byID[t.ID] = t
		if _, ok := indeg[t.ID]; !ok {
			indeg[t.ID] = 0
		}
	}
	// Build adjacency and in-degrees.
	children := make(map[string][]string)
	for _, t := range tasks {
		for _, d := range t.DependsOn {
			if _, ok := byID[d]; !ok {
				continue // missing deps are caught by the reviewer
			}
			children[d] = append(children[d], t.ID)
			indeg[t.ID]++
		}
	}

	var layers [][]Task
	remaining := len(tasks)
	// Kahn's algorithm, emitting one full layer at a time.
	for remaining > 0 {
		var layer []Task
		var ready []string
		for id, deg := range indeg {
			if deg == 0 {
				ready = append(ready, id)
			}
		}
		if len(ready) == 0 {
			return nil, fmt.Errorf("dependency cycle detected among remaining %d task(s)", remaining)
		}
		for _, id := range ready {
			layer = append(layer, byID[id])
			delete(indeg, id)
			remaining--
		}
		for _, id := range ready {
			for _, c := range children[id] {
				if _, ok := indeg[c]; ok {
					indeg[c]--
				}
			}
		}
		layers = append(layers, layer)
	}
	return layers, nil
}

// parallelGroups splits a single dependency layer into ordered execution groups.
// A group may run concurrently only if every task in it is parallelizable, low
// risk, side-effect free and free of write/read-write conflicts with the others.
// Everything else is emitted as its own singleton group (serial).
func parallelGroups(layer []Task) [][]Task {
	var groups [][]Task
	var batch []Task

	canJoin := func(t Task) bool {
		if !t.Parallelizable || t.RiskLevel == "high" || hasSideEffect(t) || len(t.WriteSet) > 0 {
			return false
		}
		for _, o := range batch {
			if writeConflict(t, o) {
				return false
			}
		}
		return true
	}

	flush := func() {
		if len(batch) > 0 {
			groups = append(groups, batch)
			batch = nil
		}
	}

	for _, t := range layer {
		if canJoin(t) {
			batch = append(batch, t)
			continue
		}
		flush()
		groups = append(groups, []Task{t}) // serial singleton
	}
	flush()
	return groups
}
