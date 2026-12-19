package main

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
	if m.sub.Render != "text" || m.sub.Codec != "webvtt" {
		t.Fatal(m.sub)
	}
	storePacket(t, app.jobs.cache, m.key(0))
	shareRequest(t, app, ext, 200)
	view := app.jobs.report().Recent[0]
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

func TestAttachmentBoundsAndCleanup(t *testing.T) {
	info, err := parseProbe([]byte(`{"format":{"duration":"12"},"streams":[
      {"index":0,"codec_type":"video","codec_name":"h264"},
      {"index":1,"codec_type":"subtitle","codec_name":"ass"},
      {"index":2,"codec_type":"attachment","tags":{"filename":"../../bad.OTF"},"extradata_size":12},
      {"index":3,"codec_type":"attachment","tags":{"mimetype":"font/ttf"},"extradata_size":16},
      {"index":4,"codec_type":"attachment","codec_name":"ttf","extradata_size":33554433},
      {"index":5,"codec_type":"attachment","codec_name":"ttf","extradata_size":0},
      {"index":6,"codec_type":"attachment","tags":{"filename":"cover.jpg"},"extradata_size":88}
    ]}`))
	if err != nil || !slices.Equal(info.fonts, []fontAttachment{{2, 12}, {3, 16}}) {
		t.Fatalf("unexpected attachments %+v %v", info.fonts, err)
	}
	p, _ := testConfig(t).parse(url.Values{"subtitle": {"1"}})
	m, err := newMovie(source{path: "film.mkv"}, info, p, "software")
	if err != nil {
		t.Fatal(err)
	}
	info.fonts = nil
	plain, err := newMovie(m.source, info, p, "software")
	if err != nil || plain.id == m.id || len(m.fonts) != 2 {
		t.Fatal("missing font cache partition")
	}
	dir := t.TempDir()
	folder := filepath.Join(dir, "fonts")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"face-2.ttf": "OTTOabcdefgh", "face-3.ttf": "INVALIDabcdefghi", "mine.ttf": "unrelated"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if !usableFonts(dir, m.fonts) {
		t.Fatal("no usable font")
	}
	if _, err := os.Stat(filepath.Join(folder, "face-3.ttf")); !os.IsNotExist(err) {
		t.Error("invalid font left for libass")
	}
	cleanParts(dir)
	left, err := os.ReadDir(folder)
	if err != nil || len(left) != 1 || left[0].Name() != "mine.ttf" {
		t.Fatal("unexpected cleanup", left, err)
	}
}
