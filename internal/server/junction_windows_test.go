package server

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestShareThroughJunction(t *testing.T) {
	dir := t.TempDir()
	for _, sub := range []string{"source/a/9/season", "outside"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0700); err != nil {
			t.Fatal(err)
		}
	}
	// Use only fixed relative names in the shell. All targets live in dir.
	junction := func(link, target string) {
		t.Helper()
		cmd := exec.Command("cmd.exe", "/d", "/c", "mklink", "/J", link, target)
		cmd.Dir = dir
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("mklink: %v: %s", err, out)
		}
		if _, err := os.Stat(filepath.Join(dir, link)); err != nil {
			t.Fatal(err)
		}
	}
	junction("entry", "source")
	junction(`source\a\9\escape`, "outside")
	for _, file := range []string{"source/a/9/test.srt", "source/a/9/season/第二集.mp4", "outside/private.mkv"} {
		if err := os.WriteFile(filepath.Join(dir, file), []byte("sample"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	c := testConfig(t)
	c.Shares["影片"] = filepath.Join(dir, "entry", "a", "9")
	app := newShareTestServer(t, c)
	list := shareRequest(t, app, "/_ui/list?path=影片", 200)
	if !strings.Contains(list, "season") || !strings.Contains(list, "test.srt") || strings.Contains(list, "escape") {
		t.Fatal(list)
	}
	if !strings.Contains(shareRequest(t, app, "/_ui/list?path=影片/season", 200), "第二集.mp4") {
		t.Fatal("missing nested video")
	}
	src, err := app.lookup(t.Context(), "影片/season/第二集.mp4")
	if err != nil || src.Path != filepath.Join(c.Shares["影片"], "season", "第二集.mp4") {
		t.Fatalf("unexpected media path: %q %v", src.Path, err)
	}
	segment := seedShareVideo(t, app, "影片")
	shareRequest(t, app, "/_ui/media?path=影片/test.mkv", 200)
	shareRequest(t, app, "/影片/test.mkv.m3u8", 200)
	shareRequest(t, app, segment, 200)
	shareRequest(t, app, "/影片/test.mkv.m3u8?subtitle=file:test.srt", 200)
	shareRequest(t, app, "/_ui/list?path=影片/escape", 404)
	shareRequest(t, app, "/影片/escape/private.mkv.m3u8", 404)
}
