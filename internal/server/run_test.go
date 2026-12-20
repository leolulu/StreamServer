package server

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestMediaTools(t *testing.T) {
	t.Chdir(t.TempDir())
	bin, tools := t.TempDir(), t.TempDir()
	t.Setenv("PATH", tools)
	install := func(dir, name string) string {
		t.Helper()
		if runtime.GOOS == "windows" {
			name += ".exe"
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, nil, 0755); err != nil {
			t.Fatal(err)
		}
		return path
	}
	missing := func(name string) {
		t.Helper()
		_, _, err := mediaTools(bin)
		if err == nil || !strings.Contains(err.Error(), name) || !strings.Contains(err.Error(), "PATH") {
			t.Fatalf("expected guidance for missing %s, got %v", name, err)
		}
	}
	check := func(wantFF, wantProbe string) {
		t.Helper()
		ff, probe, err := mediaTools(bin)
		if err != nil || ff != wantFF || probe != wantProbe {
			t.Fatalf("mediaTools = %q, %q, %v; want %q, %q", ff, probe, err, wantFF, wantProbe)
		}
	}

	missing("ffmpeg")
	pathFF := install(tools, "ffmpeg")
	missing("ffprobe")
	pathProbe := install(tools, "ffprobe")
	check(pathFF, pathProbe)
	localFF := install(bin, "ffmpeg")
	check(localFF, pathProbe)
	localProbe := install(bin, "ffprobe")
	check(localFF, localProbe)
	t.Setenv("PATH", "")
	check(localFF, localProbe)
}
