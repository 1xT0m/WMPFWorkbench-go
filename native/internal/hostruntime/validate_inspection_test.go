package hostruntime

import (
	"context"
	"os"
	"sort"
	"testing"
)

func TestRuntimeRequirementsAreStable(t *testing.T) {
	requirements := RuntimeRequirements()
	if len(requirements) < 5 {
		t.Fatalf("requirements = %d, want at least 5", len(requirements))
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
	want := len(RuntimeRequirements())
	if len(inspection.Missing) != want || len(inspection.Checks) != want {
		t.Fatalf("missing=%d checks=%d want=%d", len(inspection.Missing), len(inspection.Checks), want)
	}
	for _, check := range inspection.Checks {
		if check.OK || check.Path == "" || check.ExpectedSHA256 == "" {
			t.Fatalf("bad check: %#v", check)
		}
	}
}

func TestInspectRuntimeAcceptsProvidedRuntime(t *testing.T) {
	root := os.Getenv("WMPF_TEST_RUNTIME_DIR")
	if root == "" {
		t.Skip("set WMPF_TEST_RUNTIME_DIR to a complete 5.10.7300.414 runtime")
	}
	inspection := InspectRuntime(context.Background(), root)
	if !inspection.OK {
		t.Fatalf("complete runtime rejected: missing=%d mismatched=%d", len(inspection.Missing), len(inspection.Mismatched))
	}
	if len(inspection.Checks) != len(RuntimeRequirements()) {
		t.Fatalf("checks=%d want=%d", len(inspection.Checks), len(RuntimeRequirements()))
	}
}
