package server

import (
	"encoding/json"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"streamserver/internal/transcode"
)

func TestTasksReadOnly(t *testing.T) {
	c := testConfig(t)
	app := newShareTestServer(t, c)
	check := func(method, path, site string, ui bool, code int) string {
		t.Helper()
		r := httptest.NewRequest(method, path, nil)
		r.RemoteAddr = "192.0.2.55:12345"
		if ui {
			r.Header.Set("X-StreamServer-UI", "1")
		}
		if site != "" {
			r.Header.Set("Sec-Fetch-Site", site)
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, r)
		if w.Code != code || w.Header().Get("Access-Control-Allow-Origin") != "" || w.Header().Get("Cache-Control") != "no-store" {
			t.Fatalf("%s %s got %d %+v", method, path, w.Code, w.Header())
		}
		return w.Body.String()
	}
	for _, path := range []string{"/tasks", "/_ui/tasks.js", "/_ui/tasks.css"} {
		check("GET", path, "", false, 200)
	}
	check("GET", "/_ui/tasks", "", false, 403)
	check("GET", "/_ui/tasks", "cross-site", true, 403)
	for _, verb := range []string{"POST", "PUT", "PATCH", "DELETE"} {
		check(verb, "/_ui/tasks", "", true, 405)
	}
	seg := seedShareVideo(t, app, "影片")
	shareRequest(t, app, "/影片/test.mkv.m3u8", 200)
	shareRequest(t, app, seg, 200)
	raw := check("GET", "/_ui/tasks", "same-origin", true, 200)
	var d transcode.Report
	if e := json.Unmarshal([]byte(raw), &d); e != nil {
		t.Fatal(e)
	}
	if d.Hits != 1 || d.Starts != 0 || len(d.Live) != 0 || len(d.Recent) != 1 || d.Recent[0].File != "test.mkv" || d.Recent[0].State != "cached" || d.Recent[0].Bytes != 188 || d.Recent[0].TSBitrate != 752 {
		t.Fatalf("bad cache report %s", raw)
	}
	for _, unsafe := range []string{filepath.Base(filepath.Dir(c.Shares["影片"])), "192.0.2.55", "_ts/", "m3u8", "http:"} {
		if strings.Contains(raw, unsafe) {
			t.Fatalf("unexpected %q in %s", unsafe, raw)
		}
	}
	if strings.Contains(shareRequest(t, app, "/health", 200), "test.mkv") {
		t.Fatal("public health leaked a filename")
	}
}
