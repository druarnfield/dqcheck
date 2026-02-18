package config

import (
	"testing"
)

func TestDiffChecks_NoChanges(t *testing.T) {
	old := []Check{{Name: "a", Schedule: "0 * * * *", Query: "SELECT 1"}}
	new := []Check{{Name: "a", Schedule: "0 * * * *", Query: "SELECT 1"}}

	added, removed, modified := DiffChecks(old, new)
	if len(added) != 0 || len(removed) != 0 || len(modified) != 0 {
		t.Errorf("expected no changes, got added=%v removed=%v modified=%v", added, removed, modified)
	}
}

func TestDiffChecks_Added(t *testing.T) {
	old := []Check{{Name: "a"}}
	new := []Check{{Name: "a"}, {Name: "b"}}

	added, removed, _ := DiffChecks(old, new)
	if len(added) != 1 || added[0] != "b" {
		t.Errorf("expected added=[b], got %v", added)
	}
	if len(removed) != 0 {
		t.Errorf("expected no removed, got %v", removed)
	}
}

func TestDiffChecks_Removed(t *testing.T) {
	old := []Check{{Name: "a"}, {Name: "b"}}
	new := []Check{{Name: "a"}}

	_, removed, _ := DiffChecks(old, new)
	if len(removed) != 1 || removed[0] != "b" {
		t.Errorf("expected removed=[b], got %v", removed)
	}
}

func TestDiffChecks_Modified(t *testing.T) {
	old := []Check{{Name: "a", Schedule: "0 * * * *", Query: "SELECT 1"}}
	new := []Check{{Name: "a", Schedule: "0 6 * * *", Query: "SELECT 1"}}

	_, _, modified := DiffChecks(old, new)
	if len(modified) != 1 || modified[0] != "a" {
		t.Errorf("expected modified=[a], got %v", modified)
	}
}
