package main

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReadOnlyLinkBuilder(t *testing.T) {
	c := testConfig(t)
	root := c.Shares["影片"]
	dir := filepath.Join(root, "一级 #1")
	if err := os.MkdirAll(filepath.Join(dir, "下一层"), 0700); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"不要展示.txt", "示例 + #100%.mkv"} {
		if err := os.WriteFile(filepath.Join(dir, name), []byte("dummy"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	jobs := newScheduler(t.Context(), makeCache(t, 1024), "", "software", false, 1)
	defer jobs.close()
	app := newServer(c, jobs, "")
	request := func(target, method string, ui bool, want int) string {
		t.Helper()
		req := httptest.NewRequest(method, target, nil)
		if ui {
			req.Header.Set("X-StreamServer-UI", "1")
		}
		w := httptest.NewRecorder()
		app.ServeHTTP(w, req)
		if w.Code != want || w.Header().Get("Access-Control-Allow-Origin") != "" || strings.Contains(w.Body.String(), root) {
			t.Fatalf("%s %s: %d", method, target, w.Code)
		}
		return w.Body.String()
	}
	if html := request("/", "GET", false, 200); !strings.Contains(html, "复制直链") || strings.Contains(html, "<video") {
		t.Error("unexpected page")
	}
	for _, asset := range []string{"style.css", "app.js"} {
		request("/_ui/"+asset, "GET", false, 200)
	}
	request("/_ui/list", "GET", false, 403)
	request("/_ui/list", "POST", true, 405)
	request("/_ui/list?path=影片%2F..", "GET", true, 404)
	request("/_ui/list?path=未知目录", "GET", true, 404)
	for _, name := range []string{"", "影片", "影片/一级 #1"} {
		var b browseResult
		data := request("/_ui/list?path="+url.QueryEscape(name), "GET", true, 200)
		if err := json.Unmarshal([]byte(data), &b); err != nil {
			t.Fatal(err)
		}
		if len(b.Items) == 0 || !b.Items[0].Directory || b.Defaults["bitrate"] != "3M" {
			t.Fatalf("%+v", b)
		}
		if name == "影片/一级 #1" && (len(b.Items) != 2 || b.Items[1].Name != "示例 + #100%.mkv") {
			t.Fatalf("listing %+v", b.Items)
		}
	}
	name := "影片/一级 #1/示例 + #100%.mkv"
	path, st, err := resolveFile(c.Shares, name)
	if err != nil {
		t.Fatal(err)
	}
	src := fingerprint(path, st)
	info, err := parseProbe([]byte(`{"format":{"duration":"13.2"},"streams":[
 {"index":0,"codec_type":"video","codec_name":"hevc","width":1920,"height":1080},
 {"index":1,"codec_type":"audio","codec_name":"aac","channels":2,"tags":{"language":"eng"}},
 {"index":2,"codec_type":"subtitle","codec_name":"subrip","tags":{"language":"eng","title":"SDH"},"disposition":{"default":1}},
 {"index":3,"codec_type":"subtitle","codec_name":"hdmv_pgs_subtitle","tags":{"language":"zho"}},
 {"index":4,"codec_type":"subtitle","codec_name":"unknown"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	call := &probeCall{done: make(chan struct{}), info: info}
	close(call.done)
	app.probes.entries[src] = call
	media := "/_ui/media?path=" + url.QueryEscape(name)
	request(media, "GET", false, 403)
	tracks := request(media, "GET", true, 200)
	for _, s := range []string{"SDH", "zho", "bitmap", "unsupported", "hevc"} {
		if !strings.Contains(tracks, s) {
			t.Errorf("missing %s", s)
		}
	}
	ids := map[string]bool{}
	for _, sub := range []string{"none", "1", "2"} {
		p, err := c.parse(url.Values{"subtitle": {sub}})
		if err != nil {
			t.Fatal(err)
		}
		m, err := newMovie(src, info, p, "software")
		if err != nil || ids[m.id] {
			t.Fatalf("cache collision or error: %v", err)
		}
		ids[m.id] = true
	}
	for _, sub := range []string{"0", "3", "4", "bad", "-1"} {
		p, err := c.parse(url.Values{"subtitle": {sub}})
		if err == nil {
			_, err = newMovie(src, info, p, "software")
		}
		if err == nil {
			t.Errorf("accepted subtitle %s", sub)
		}
	}
	if jobs.snapshot().Starts != 0 {
		t.Fatal("browsing started an encoder")
	}
}
