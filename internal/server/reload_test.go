package server

import (
	"bytes"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReloadSnapshots(t *testing.T) {
	c := testConfig(t)
	path := filepath.Join(c.Shares["影片"], "config.toml")
	initial, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	file := localConfig{path: path, applied: initial}
	app := newShareTestServer(t, c)
	var l liveServer
	l.current.Store(app.server)
	seg := seedShareVideo(t, app, "影片")
	original := shareRequest(t, app, "/影片/test.mkv.m3u8", 200)
	apply := func(data []byte, wantErr bool) {
		t.Helper()
		old := l.current.Load()
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		if ln, err := file.poll(t.Context(), &l); ln != nil || err != nil || l.current.Load() != old {
			t.Fatal("partial write applied")
		}
		ln, err := file.poll(t.Context(), &l)
		if ln != nil {
			ln.Close()
			t.Fatal("unexpected listener")
		}
		if (err != nil) != wantErr || (wantErr && l.current.Load() != old) {
			t.Fatalf("reload: %v %v", err, wantErr)
		}
	}
	apply([]byte("[invalid"), true)
	apply(bytes.Replace(initial, []byte("[defaults]"), []byte("[defaults]\naudio = 'default'"), 1), true)
	shareRequest(t, l.current.Load(), seg, 200)
	occupied, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer occupied.Close()
	apply(bytes.ReplaceAll(initial, []byte("127.0.0.1:0"), []byte(occupied.Addr().String())), true)
	next := strings.NewReplacer("3M", "640k", "workers = 2", "workers = 4", "cache_mib = 8", "cache_mib = 12").Replace(string(initial))
	apply([]byte(next), false)
	now := l.current.Load()
	if now.cfg.Defaults.Bitrate != "640k" || app.cfg.Defaults.Bitrate != "3M" || now.jobs.Report().Limit != 4 || now.jobs.Report().CacheLimit != 12<<20 {
		t.Fatal("settings were not atomically applied")
	}
	if shareRequest(t, now, "/影片/test.mkv.m3u8", 200) == original {
		t.Fatal("default params unchanged")
	}
	shareRequest(t, now, seg, 200)
	apply([]byte(strings.Replace(next, "'影片'", "'改名'", 1)), false)
	shareRequest(t, l.current.Load(), seg, 410)
	shareRequest(t, l.current.Load(), "/影片/test.mkv.m3u8", 404)
	shareRequest(t, l.current.Load(), "/改名/test.mkv.m3u8", 200)
	file.listen, file.encoder = "127.0.0.1:1234", "amf"
	overrides, err := file.decode(initial)
	if err != nil || overrides.Listen != file.listen || overrides.Encoder != "amf" {
		t.Fatal("CLI override lost")
	}
}
