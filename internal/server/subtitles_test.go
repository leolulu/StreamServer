package server

import (
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestSidecarSelection(t *testing.T) {
	c := testConfig(t)
	app := newShareTestServer(t, c)
	normal := seedShareVideo(t, app, "影片")
	dir := c.Shares["影片"]
	const other = "另一版 + #1 & 20%.VTT"
	for _, name := range []string{"test.zh.ass", "test.srt", "test.ssa", other, "hidden.txt", ".hidden.ass"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("test"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	var list browseResult
	data := shareRequest(t, app, "/_ui/list?path=影片", 200)
	if err := json.Unmarshal([]byte(data), &list); err != nil || len(list.Sidecars) != 4 || !slices.Contains(list.Sidecars, other) || len(list.Items) != 1 {
		t.Fatalf("unexpected directory: %s (%v)", data, err)
	}
	const base = "/影片/test.mkv.m3u8?subtitle="
	link := func(name string) string { return base + url.QueryEscape("file:"+name) }
	for _, invalid := range []string{"", ".hidden.ass", "test.mkv", "hidden.txt", "a/b.srt", "../test.srt", "..\\test.srt", "C:foo.srt", "//share/dir/file.srt", "test.srt:extra.srt", "\x00.ass", "test.srt."} {
		shareRequest(t, app, link(invalid), 400)
	}
	shareRequest(t, app, link("missing.ass"), 404)
	shareRequest(t, app, link(other)+"&subtitle=1", 400)
	shareRequest(t, app, "/影片/test.zh.ass", 404)
	shareRequest(t, app, "/影片/test.zh.ass.m3u8", 404)
	if os.Symlink(filepath.Join(dir, "test.srt"), filepath.Join(dir, "link.srt")) == nil {
		shareRequest(t, app, link("link.srt"), 404)
	}
	first := func(target string) string {
		t.Helper()
		data := shareRequest(t, app, target, 200)
		for _, l := range strings.Split(data, "\n") {
			if strings.HasPrefix(l, "_ts/") {
				return "/影片/" + l
			}
		}
		t.Fatal("empty manifest")
		return ""
	}
	if first(base+"none") != normal {
		t.Fatal("changed subtitle-free URL")
	}
	ext := first(link(other))
	if ext == normal || ext == first(link("test.srt")) || ext != first(link(other)) {
		t.Fatal("sidecar cache keys")
	}
	id := strings.Split(ext, "/")[3]
	m := app.movies[id].film
	storePacket(t, app.cache, m.Key(0))
	shareRequest(t, app, ext, 200)
	view := app.jobs.Report().Recent[0]
	if view.ExternalSubtitle != other || view.Subtitle != 0 {
		t.Fatalf("task filename %+v", view)
	}
	if err := os.WriteFile(filepath.Join(dir, other), []byte("changed"), 0600); err != nil {
		t.Fatal(err)
	}
	shareRequest(t, app, ext, 410)
	fresh := first(link(other))
	if fresh == ext {
		t.Fatal("stale subtitle cache key")
	}
	if err := os.Remove(filepath.Join(dir, other)); err != nil {
		t.Fatal(err)
	}
	shareRequest(t, app, fresh, 410)
	shareRequest(t, app, link(other), 404)
	shareRequest(t, app, normal, 200)
}
