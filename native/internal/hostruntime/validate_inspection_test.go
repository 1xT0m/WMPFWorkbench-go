package hostruntime

import (
	"context"
	"sort"
	"testing"
)

func TestRuntimeRequirementsAreStable(t *testing.T) {
	requirements := RuntimeRequirements()
	if len(requirements) != 5 {
		t.Fatalf("requirements = %d, want 5", len(requirements))
	}
	paths := make([]string, 0, len(requirements))
	for _, requirement := range requirements {
		if requirement.Path == "" || requirement.SHA256 == "" {
			t.Fatalf("incomplete requirement: %#v", requirement)
		}
		paths = append(paths, requirement.Path)
	}
	if !sort.StringsAreSorted(paths) {
		t.Fatalf("requirements are not sorted: %#v", paths)
	}
}

func TestInspectRuntimeReportsEveryMissingFile(t *testing.T) {
	inspection := InspectRuntime(context.Background(), t.TempDir())
	if inspection.OK {
		t.Fatal("empty runtime accepted")
	}
	if len(inspection.Missing) != 5 || len(inspection.Checks) != 5 {
		t.Fatalf("missing=%#v checks=%#v", inspection.Missing, inspection.Checks)
	}
	for _, check := range inspection.Checks {
		if check.OK || check.Path == "" || check.ExpectedSHA256 == "" {
			t.Fatalf("bad check: %#v", check)
		}
	}
}
