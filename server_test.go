package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"
)

func testConfig(t *testing.T) config {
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
	c, err := loadConfig(conf)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestParameters(t *testing.T) {
	c := testConfig(t)
	q, _ := url.ParseQuery("bitrate=1.25M&resolution=396p&fps=24000/1001&audio=3&audio_bitrate=96k")
	p, err := c.parse(q)
	if err != nil || p.Bitrate != 1250000 || p.Height != 396 || p.FPS != (rate{24000, 1001}) || p.Audio != "3" || p.AudioBitrate != 96000 {
		t.Fatalf("%+v: %v", p, err)
	}
	p, err = c.parse(url.Values{"resolution": {"1280x720"}})
	if err != nil || p.Width != 1280 || p.Height != 720 {
		t.Fatal("invalid scaling box")
	}
	for _, s := range []string{"fps=0", "fps=123", "fps=1/0", "audio=0", "audio=2.0", "resolution=401p", "resolution=0", "resolution=1x480", "resolution=1280x481", "bitrate=-1", "bitrate=30x", "bitrate=", "audio_bitrate=1M", "fps=2&fps=5", "other=1"} {
		q, _ := url.ParseQuery(s)
		if _, err := c.parse(q); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
}

func TestReadOnlyShare(t *testing.T) {
	c := testConfig(t)
	root := c.Shares["影片"]
	for _, file := range []string{"片 名 #1.MkV", "test.txt"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte("source"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := resolveFile(c.Shares, "影片/片 名 #1.MkV"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"影片/../片 名 #1.MkV", "影片/./片 名 #1.MkV", "影片//片 名 #1.MkV", "影片/test.txt", "影片/test.txt:foo.mkv", "影片/c:/test.mkv", "影片/..\\test.mkv", "别的/片 名 #1.MkV"} {
		if _, _, err := resolveFile(c.Shares, name); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	other := filepath.Join(t.TempDir(), "other.mkv")
	if err := os.WriteFile(other, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if os.Symlink(other, filepath.Join(root, "link.mkv")) == nil {
		if _, _, err := resolveFile(c.Shares, "影片/link.mkv"); err == nil {
			t.Error("link escaped share")
		}
	}
}

func TestTimelineAndAudio(t *testing.T) {
	info, err := parseProbe([]byte(`{"format":{"duration":"11840.736"},"streams":[{"index":0,"codec_type":"video","disposition":{"attached_pic":1}},{"index":1,"codec_type":"audio"},{"index":2,"codec_type":"video","avg_frame_rate":"24000/1001"},{"index":3,"codec_type":"audio","disposition":{"default":1}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	p, _ := testConfig(t).parse(nil)
	m, err := newMovie(source{path: "a"}, info, p, "software")
	if err != nil || m.audio != 3 || m.video != 2 || m.frames != 48 || m.count != 5915 || math.Abs(m.at(3596)-7199.192) > 1e-6 {
		t.Fatalf("%+v %v", m, err)
	}
	manifest := string(m.playlist())
	if !strings.HasPrefix(manifest, "#EXTM3U\n") || !strings.HasSuffix(manifest, "#EXT-X-ENDLIST\n") {
		t.Fatal("invalid VOD")
	}
	total := 0.0
	count := 0
	for _, line := range strings.Split(manifest, "\n") {
		if strings.HasPrefix(line, "#EXTINF:") {
			d, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimPrefix(line, "#EXTINF:"), ","), 64)
			if err != nil || d <= 0 {
				t.Fatalf("invalid duration %q", line)
			}
			total += d
			count++
			if math.Abs(total-m.at(count)) > 1e-6 {
				t.Fatalf("drift at %d", count)
			}
		}
	}
	if count != m.count || math.Abs(total-info.duration) > 1e-6 {
		t.Fatalf("count=%d duration=%v", count, total)
	}
	p.Audio = "1"
	alt, err := newMovie(m.source, info, p, "software")
	if err != nil || alt.audio != 1 || alt.id == m.id {
		t.Fatal("track selection or isolation")
	}
	p.Audio = "none"
	silent, _ := newMovie(m.source, info, p, "software")
	if silent.audio != -1 || silent.id == alt.id {
		t.Fatal("audio=none")
	}
	p.Audio = "3"
	if _, err = newMovie(m.source, info, p, "software"); err == nil {
		t.Fatal("accepted absent track")
	}
}

func makeCache(t *testing.T, limit int64) *diskCache {
	t.Helper()
	c, err := openCache(t.TempDir(), limit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.close)
	return c
}
func storePacket(t *testing.T, c *diskCache, k string) []byte {
	t.Helper()
	packet := make([]byte, 188)
	packet[0] = 0x47
	file := filepath.Join(c.dir, "tmp")
	if err := os.WriteFile(file, packet, 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.put(k, file, 188); err != nil {
		t.Fatal(err)
	}
	return packet
}

func TestCacheLimitAndReopen(t *testing.T) {
	dir := t.TempDir()
	c, err := openCache(dir, 376)
	if err != nil {
		t.Fatal(err)
	}
	if another, err := openCache(dir, 376); err == nil {
		another.close()
		t.Fatal("second owner")
	}
	m := movie{id: strings.Repeat("a", 32)}
	storePacket(t, c, m.key(0))
	storePacket(t, c, m.key(1))
	c.get(m.key(0))
	storePacket(t, c, m.key(2))
	if c.used != 376 || c.get(m.key(1)) != nil || c.get(m.key(0)) == nil {
		t.Fatal("LRU")
	}
	tmp := filepath.Join(dir, ".streamserver-run-123")
	if err := os.Mkdir(tmp, 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"1.part", "retain.txt"} {
		if err := os.WriteFile(filepath.Join(tmp, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	c.close()
	c, err = openCache(dir, 188)
	if err != nil {
		t.Fatal(err)
	}
	defer c.close()
	if c.used != 188 || len(c.files) != 1 {
		t.Fatal("reopen limit")
	}
	if _, err := os.Stat(filepath.Join(tmp, "retain.txt")); err != nil {
		t.Fatal("removed unrelated file")
	}
	if _, err := os.Stat(filepath.Join(tmp, "1.part")); !os.IsNotExist(err) {
		t.Fatal("stale part")
	}
}

func TestHTTP(t *testing.T) {
	c := testConfig(t)
	path := filepath.Join(c.Shares["影片"], "例 子.mkv")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	path, st, _ := resolveFile(c.Shares, "影片/例 子.mkv")
	src := fingerprint(path, st)
	cache := makeCache(t, 1<<20)
	jobs := newScheduler(t.Context(), cache, "", "software", false, 1)
	defer jobs.close()
	app := newServer(c, jobs, "")
	info := probeInfo{duration: 8, fps: rate{25, 1}, preferred: -1}
	call := &probeCall{done: make(chan struct{}), info: info}
	close(call.done)
	app.probes.entries[src] = call
	request := func(method, target string, expected int, headers ...string) *httptest.ResponseRecorder {
		t.Helper()
		r := httptest.NewRequest(method, target, nil)
		for i := 0; i < len(headers); i += 2 {
			r.Header.Set(headers[i], headers[i+1])
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != expected || w.Header().Get("Access-Control-Allow-Origin") != "*" {
			t.Fatalf("%s %s: %d %s", method, target, w.Code, w.Body.String())
		}
		return w
	}
	input := "/影片/例%20子.mkv"
	target := input + ".m3u8?fps=25"
	request("PUT", target, 405)
	request("OPTIONS", target, 204)
	request("GET", "/影片/%2E%2E/abc.mkv.m3u8", 404)
	request("GET", target+"&audio=1", 400)
	if !strings.HasSuffix(request("GET", input+"?fps=25", 307).Header().Get("Location"), ".mkv.m3u8?fps=25") {
		t.Fatal("lost query")
	}
	list := request("GET", target, 200)
	if tag := list.Header().Get("ETag"); tag == "" {
		t.Fatal("missing manifest ETag")
	} else {
		request("GET", target, 304, "If-None-Match", tag)
	}
	if request("HEAD", target, 200).Body.Len() != 0 || jobs.snapshot().Starts != 0 {
		t.Fatal("manifest started encoder")
	}
	p, _ := c.parse(nil)
	m, _ := newMovie(src, info, p, "software")
	packet := storePacket(t, cache, m.key(2))
	rel := fmt.Sprintf("_ts/%s/2.ts", m.id)
	if !strings.Contains(list.Body.String(), rel) {
		t.Fatal("unexpected segment route")
	}
	segment := "/影片/" + rel
	r := request("GET", segment, http.StatusPartialContent, "Range", "bytes=0-99")
	if !bytes.Equal(r.Body.Bytes(), packet[:100]) {
		t.Fatal("bad range")
	}
	request("GET", segment, 416, "Range", "bytes=190-200")
	request("GET", strings.Replace(segment, "/2.ts", "/4.ts", 1), 404)
	if err := os.WriteFile(path, []byte("new source"), 0600); err != nil {
		t.Fatal(err)
	}
	request("GET", segment, 410)
}

func TestOneListenerCancels(t *testing.T) {
	s := newScheduler(t.Context(), makeCache(t, 1000), "", "software", false, 1)
	defer s.close()
	m := &movie{id: strings.Repeat("b", 32), count: 1}
	job, cancel := context.WithCancel(t.Context())
	defer cancel()
	p := &segment{done: make(chan struct{}), cancel: cancel, waiters: 1}
	s.pending[m.key(0)] = p
	ctx, leave := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { _, err := s.get(ctx, m, 0); done <- err }()
	for until := time.Now().Add(2 * time.Second); s.snapshot().Joined == 0; {
		if time.Now().After(until) {
			leave()
			t.Fatal("did not join")
		}
		time.Sleep(time.Millisecond)
	}
	leave()
	if !errors.Is(<-done, context.Canceled) || job.Err() != nil {
		t.Fatal("cancel disrupted active client")
	}
}
