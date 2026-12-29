package update

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestWorkspaceOwnership(t *testing.T) {
	exe := filepath.Join(t.TempDir(), executableName)
	dir := workspace(exe)
	lock, err := createWorkspace(exe)
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	tmp := filepath.Join(dir, "updater.exe")
	if err := os.WriteFile(tmp, []byte("temporary copy"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := createWorkspace(exe); err == nil {
		t.Fatal("second updater reused active workspace")
	}
	if cleanup(exe) {
		t.Fatal("active workspace should be locked")
	}
	lock.Close()
	cleanup(filepath.Join(filepath.Dir(exe), "another.exe"))
	if _, err := os.Stat(tmp); err != nil {
		t.Fatalf("another instance removed our files: %v", err)
	}
	if !cleanup(exe) {
		t.Fatal("could not clean abandoned workspace")
	}
	if _, err := os.Stat(dir); !os.IsNotExist(err) {
		t.Fatalf("workspace retained: %v", err)
	}
}

func TestCleanupPreservesUserFiles(t *testing.T) {
	exe := filepath.Join(t.TempDir(), executableName)
	dir := workspace(exe)
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	for _, markerText := range []string{"unrelated", owner(exe)} {
		for name, data := range map[string]string{marker: markerText, "new.exe": "test", "notes.txt": "keep"} {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0600); err != nil {
				t.Fatal(err)
			}
		}
		cleanup(exe)
		if _, err := os.Stat(filepath.Join(dir, "new.exe")); os.IsNotExist(err) != (markerText == owner(exe)) {
			t.Fatalf("unexpected new.exe state for %q: %v", markerText, err)
		}
		if b, err := os.ReadFile(filepath.Join(dir, "notes.txt")); err != nil || string(b) != "keep" {
			t.Fatalf("user file changed: %q, %v", b, err)
		}
	}
}

func TestWaitForExitRequiresBothSignals(t *testing.T) {
	event := func() windows.Handle {
		h, err := windows.CreateEvent(nil, 1, 0, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { windows.CloseHandle(h) })
		return h
	}
	exited, approved := event(), event()
	if err := waitForExit(exited, approved, 20*time.Millisecond); err == nil {
		t.Fatal("no timeout waiting for old process")
	}
	if err := windows.SetEvent(exited); err != nil {
		t.Fatal(err)
	}
	if err := waitForExit(exited, approved, 0); err == nil {
		t.Fatal("unexpected exit allowed installation")
	}
	if err := windows.SetEvent(approved); err != nil {
		t.Fatal(err)
	}
	if err := waitForExit(exited, approved, 0); err != nil {
		t.Fatal(err)
	}
}
