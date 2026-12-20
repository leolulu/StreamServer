package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"streamserver/internal/config"
	"streamserver/internal/transcode"
)

func testConfig(t *testing.T) config.Config {
	t.Helper()
	dir := t.TempDir()
	conf := filepath.Join(dir, "config.toml")
	text := `listen = '127.0.0.1:0'
encoder = 'software'
workers = 2
cache_mib = 8
[defaults]
bitrate = '3M'
resolution = '720p'
fps = 'source'
audio = 'default'
audio_bitrate = '128k'
[shares]
'影片' = '.'
`
	if err := os.WriteFile(conf, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := config.Load(conf)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func makeCache(t *testing.T, limit int64) *transcode.Cache {
	t.Helper()
	c, err := transcode.OpenCache(t.TempDir(), limit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func storePacket(t *testing.T, c *transcode.Cache, k string) []byte {
	t.Helper()
	packet := make([]byte, 188)
	packet[0] = 0x47
	file := filepath.Join(t.TempDir(), "tmp")
	if err := os.WriteFile(file, packet, 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.Put(k, file, 188); err != nil {
		t.Fatal(err)
	}
	return packet
}

type testServer struct {
	*server
	cache *transcode.Cache
}

func newShareTestServer(t *testing.T, c config.Config) *testServer {
	t.Helper()
	cache := makeCache(t, 1<<20)
	jobs := transcode.NewScheduler(t.Context(), cache, "", "software", false, 1)
	t.Cleanup(jobs.Close)
	return &testServer{newServer(c, jobs, newProbeCache(t.Context(), "")), cache}
}

func shareRequest(t *testing.T, app http.Handler, target string, status int) string {
	t.Helper()
	req := httptest.NewRequest("GET", target, nil)
	req.Header.Set("X-StreamServer-UI", "1")
	w := httptest.NewRecorder()
	app.ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("%s: got %d, expected %d; %s", target, w.Code, status, w.Body.String())
	}
	if status == 503 && w.Header().Get("Retry-After") == "" {
		t.Error("temporary failure without retry header")
	}
	return w.Body.String()
}

// Seed the probe and a cached segment so the HTTP requests still have to
// resolve the real source each time, without depending on FFmpeg in unit tests.
func seedShareVideo(t *testing.T, app *testServer, alias string) string {
	t.Helper()
	path := filepath.Join(app.cfg.Shares[alias], "test.mkv")
	if err := os.WriteFile(path, []byte("sample"), 0600); err != nil {
		t.Fatal(err)
	}
	src, err := app.lookup(t.Context(), alias+"/test.mkv")
	if err != nil {
		t.Fatal(err)
	}
	call := &probeCall{done: make(chan struct{}), info: testProbe(t, 6, 24)}
	close(call.done)
	app.probes.entries[src] = call
	p, _ := app.cfg.Params(nil)
	m, err := transcode.NewMovie(src, call.info, p, "software")
	if err != nil {
		t.Fatal(err)
	}
	storePacket(t, app.cache, m.Key(0))
	return "/" + alias + "/_ts/" + m.ID + "/0.ts"
}

func testProbe(t *testing.T, seconds, fps int) transcode.Info {
	t.Helper()
	raw := fmt.Sprintf(`{"format":{"duration":"%d"},"streams":[{"index":0,"codec_type":"video","avg_frame_rate":"%d/1"}]}`, seconds, fps)
	info, err := transcode.ParseProbe([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	return info
}
