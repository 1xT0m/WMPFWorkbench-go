package core

import (
	"strings"
	"testing"
)

func TestValidateJumpArgsNativeOnly(t *testing.T) {
	args, err := validateJumpArgs(map[string]any{"target_appid": "wx1234567890abcdef"})
	if err != nil {
		t.Fatal(err)
	}
	if args.TargetAppID != "wx1234567890abcdef" || args.TimeoutMS != 20000 {
		t.Fatalf("unexpected defaults: %#v", args)
	}
	if _, err := validateJumpArgs(map[string]any{"target_appid": "WX123"}); err == nil {
		t.Fatal("invalid appid accepted")
	}
	if _, err := validateJumpArgs(map[string]any{"target_appid": "wx1234567890abcdef", "timeout_ms": 100}); err == nil {
		t.Fatal("out-of-range timeout accepted")
	}
	if _, err := validateJumpArgs(map[string]any{"target_appid": "wx1234567890abcdef", "timeout_ms": "slow"}); err == nil {
		t.Fatal("non-integer timeout accepted")
	}
}

func TestBuildJumpTriggerScriptUsesNavigateAPI(t *testing.T) {
	js := buildJumpTriggerScript("wx1234567890abcdef")
	for _, want := range []string{"navigateToMiniProgram", "wx1234567890abcdef", "appContext", "__wmpfJumpEvidence"} {
		if !strings.Contains(js, want) {
			t.Fatalf("trigger script missing %q", want)
		}
	}
	if strings.Contains(js, "source_handler") || strings.Contains(js, "button_selector") {
		t.Fatal("trigger script still depends on DOM button/coordinate parameters")
	}
}
