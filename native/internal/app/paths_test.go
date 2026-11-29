package app

import (
	"os"
	"path/filepath"
	"testing"
)

func TestResolveFallsBackWhenInstallDataUnwritable(t *testing.T) {
	root := t.TempDir()
	local := t.TempDir()
	t.Setenv("LOCALAPPDATA", local)
	t.Setenv("WMPF_DATA_ROOT", "")
	t.Setenv("WMPF_RUNTIME_DIR", "")
	if err := os.WriteFile(filepath.Join(root, "data"), []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	p, err := resolvePaths(root, false)
	if err != nil {
		t.Fatal(err)
	}
	if !p.DataFallback || p.DataWarning == "" {
		t.Fatalf("fallback not recorded: %#v", p)
	}
	if want := filepath.Join(local, "WMPFWorkbench"); p.Data != want {
		t.Fatalf("data=%s want=%s", p.Data, want)
	}
	if want := filepath.Join(p.Data, "out"); p.Out != want {
		t.Fatalf("out=%s want=%s", p.Out, want)
	}
	if want := filepath.Join(root, "runtime", "5.10.7300.414"); p.Runtime != want {
		t.Fatalf("runtime=%s want=%s", p.Runtime, want)
	}
}

func TestResolveExplicitUnwritableDataFails(t *testing.T) {
	root := t.TempDir()
	t.Setenv("LOCALAPPDATA", t.TempDir())
	if err := os.WriteFile(filepath.Join(root, "data"), []byte("blocked"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := resolvePaths(root, true); err == nil {
		t.Fatal("explicit root with unwritable data accepted")
	}
}

func TestPathsDoNotDependOnWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	t.Setenv("WMPF_HOME", root)
	t.Setenv("APPDATA", "")
	t.Setenv("WMPF_DATA_ROOT", filepath.Join(root, "custom-profile"))
	p, err := Resolve("")
	if err != nil || p.Root != root || p.Profile != filepath.Join(root, "custom-profile") {
		t.Fatalf("paths: %+v %v", p, err)
	}
	uid := "0123456789abcdef0123456789abcdef"
	ap := filepath.Join(p.Profile, "users", uid, "applet")
	if err := os.MkdirAll(ap, 0700); err != nil {
		t.Fatal(err)
	}
	dirs, err := p.Applets()
	if err != nil || len(dirs) != 1 || dirs[0].Path != ap {
		t.Fatalf("applets: %+v %v", dirs, err)
	}
}
