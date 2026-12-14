package tui

import (
	"slices"
	"testing"
)

func TestOnlyLocalChildrenOpenHerdrPanes(t *testing.T) {
	t.Parallel()
	var panes [][2]string
	root, err := newMachineModel(machineViewCatalog{}, Options{
		InitialMachine: "proof",
		OnChildSpawned: func(id, cwd string) {
			panes = append(panes, [2]string{id, cwd})
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	childSpawned(t, root.active.model, "remote-child")
	local, _ := root.machine("local")
	childSpawned(t, root.session(local).model, "local-child")
	if !slices.Equal(panes, [][2]string{{"local-child", "/work"}}) {
		t.Fatalf("pane requests = %v, want only local-child in /work", panes)
	}
}
