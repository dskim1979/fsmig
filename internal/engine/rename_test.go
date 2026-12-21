package engine

import (
	"os"
	"path/filepath"
	"testing"
)

// Files written by fsmig 1.3.0 and older stay usable after the rename.
func TestLegacyToolName(t *testing.T) {
	dir := t.TempDir()
	for tool, ok := range map[string]bool{Tool: true, LegacyTool: true, "other": false} {
		f := filepath.Join(dir, tool+".json")
		os.WriteFile(f, []byte(`{"tool":"`+tool+`","command":"copy","version":"1.3.0"}`), 0o644)
		if _, err := LoadSummary(f); (err == nil) != ok {
			t.Errorf("LoadSummary tool=%s: %v", tool, err)
		}
	}
	plan := filepath.Join(dir, "plan.json")
	os.WriteFile(plan, []byte(`{"tool":"fsmig","source":"/s","depth":1,"nodes":2,"units":{"a":0,"b":1}}`), 0o644)
	if p, err := LoadPlan(plan); err != nil || p.Nodes != 2 {
		t.Errorf("LoadPlan: %v", err)
	}
	// leftovers of an interrupted older run must still be cleaned up
	if !isTmpName(".fsmig-tmp-0123456789ab-a") {
		t.Error("old temp file name not recognised")
	}
}
