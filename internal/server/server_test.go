package server

import (
	"bytes"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"streamserver/internal/transcode"
)

func TestHTTP(t *testing.T) {
	c := testConfig(t)
	path := filepath.Join(c.Shares["影片"], "例 子.mkv")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	app := newShareTestServer(t, c)
	src, err := app.lookup(t.Context(), "影片/例 子.mkv")
	if err != nil {
		t.Fatal(err)
	}
	info := testProbe(t, 8, 25)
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
	if request("HEAD", target, 200).Body.Len() != 0 || app.jobs.Snapshot().Starts != 0 {
		t.Fatal("manifest started encoder")
	}
	p, _ := c.Params(nil)
	m, _ := transcode.NewMovie(src, info, p, "software")
	packet := storePacket(t, app.cache, m.Key(2))
	rel := fmt.Sprintf("_ts/%s/2.ts", m.ID)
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

func TestCountDeliveredBytes(t *testing.T) {
	app := newShareTestServer(t, testConfig(t))
	seg := seedShareVideo(t, app, "影片")
	shareRequest(t, app, "/影片/test.mkv.m3u8", 200)
	for _, step := range []struct {
		method, rng string
		code        int
		total       int64
	}{
		{"GET", "", 200, 188}, {"HEAD", "", 200, 188}, {"GET", "bytes=1-10", 206, 198}, {"GET", "bytes=1000-", 416, 198},
	} {
		req := httptest.NewRequest(step.method, seg, nil)
		if step.rng != "" {
			req.Header.Set("Range", step.rng)
		}
		record := httptest.NewRecorder()
		app.ServeHTTP(record, req)
		if record.Code != step.code || app.jobs.Report().SentBytes != step.total {
			t.Fatalf("wrong bytes: %+v, %d", step, app.jobs.Report().SentBytes)
		}
	}
}
