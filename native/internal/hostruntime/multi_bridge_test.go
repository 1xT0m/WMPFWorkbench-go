package hostruntime

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"wmpfworkbench/internal/app"
	"wmpfworkbench/internal/config"
)

func TestAllocateMultipleSessionPortsAndSlots(t *testing.T) {
	root := t.TempDir()
	p, _ := app.Resolve(root)
	if err := os.MkdirAll(p.Data, 0700); err != nil {
		t.Fatal(err)
	}
	m := New(p, config.New(filepath.Join(root, "config.json")), nil)
	m.TargetAddress = "127.0.0.1:49421"
	m.CDPAddress = "127.0.0.1:52000"

	m.mu.Lock()
	defer m.mu.Unlock()

	slot0, dir0, rel0, err := m.allocateSlotLocked(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer rel0()
	tAddr0, tPort0, err := m.allocateBridgeAddressLocked(m.TargetAddress, true)
	if err != nil {
		t.Fatal(err)
	}
	cAddr0, cPort0, err := m.allocateBridgeAddressLocked(m.CDPAddress, false)
	if err != nil {
		t.Fatal(err)
	}
	if slot0 != 0 || dir0 != p.Profile {
		t.Fatalf("expected slot 0 using default profile, got slot=%d dir=%s", slot0, dir0)
	}
	m.rows["s0"] = &session{id: "s0", state: "running", profileSlot: slot0, profileDir: dir0, targetAddr: tAddr0, cdpAddr: cAddr0, targetPort: tPort0, cdpPort: cPort0}

	slot1, dir1, rel1, err := m.allocateSlotLocked(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer rel1()
	tAddr1, tPort1, err := m.allocateBridgeAddressLocked(m.TargetAddress, true)
	if err != nil {
		t.Fatal(err)
	}
	cAddr1, cPort1, err := m.allocateBridgeAddressLocked(m.CDPAddress, false)
	if err != nil {
		t.Fatal(err)
	}
	if slot1 != 1 || dir1 == dir0 || filepath.Base(dir1) != "runtime-profile-slot-1" {
		t.Fatalf("expected isolated slot 1 profile, got slot=%d dir=%s", slot1, dir1)
	}
	if tPort1 == tPort0 || cPort1 == cPort0 || tAddr1 == tAddr0 || cAddr1 == cAddr0 {
		t.Fatalf("second bridge reused ports: first=(%d,%d) second=(%d,%d)", tPort0, cPort0, tPort1, cPort1)
	}
	m.rows["s1"] = &session{id: "s1", state: "running", profileSlot: slot1, profileDir: dir1, targetAddr: tAddr1, cdpAddr: cAddr1, targetPort: tPort1, cdpPort: cPort1}

	// Closing session 0 frees slot 0 and its ports while session 1 stays isolated.
	m.rows["s0"].state = "closed"
	rel0()
	slot2, dir2, rel2, err := m.allocateSlotLocked(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	defer rel2()
	if slot2 != 0 || dir2 != p.Profile {
		t.Fatalf("expected freed slot 0 to be reused, got slot=%d dir=%s", slot2, dir2)
	}
}
