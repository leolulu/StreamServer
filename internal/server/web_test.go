package server

import (
	"encoding/json"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"streamserver/internal/transcode"
)

func TestNaturalBrowseOrder(t *testing.T) {
	for _, want := range [][]string{
		{"第1集", "第01集", "第001集", "第2集", "第十集", "第十一集", "第21集", "第一百零二集", "第二〇二集", "第一千零一集"},
		{"S01E2", "s1E10", "S2E2", "S2E10", "S10E1"},
		{"第一季第九话", "第一季第十话", "第二季第一话", "第十季第十一话"},
		{"第2部第九章", "第二部第二十一章", "第十部第一章"},
		{"0", "00", "9", "10", "1234567890123456789012", "10000000000000000000000"},
		{"A", "a", "一二三", "二十", "十"},
	} {
		var items []browseItem
		for i := len(want) - 1; i >= 0; i-- {
			items = append(items, browseItem{Name: want[i]})
		}
		items = append(items, browseItem{Name: "Z10", Directory: true}, browseItem{Name: "Z2", Directory: true})
		sortBrowseItems(items)
		var got []string
		for _, item := range items {
			got = append(got, item.Name)
		}
		if !slices.Equal(got, append([]string{"Z2", "Z10"}, want...)) {
			t.Errorf("unexpected order %v", got)
		}
	}
}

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
	orderDir := filepath.Join(root, "排序")
	for _, name := range []string{"第十季", "第二季", "第一季"} {
		if err := os.MkdirAll(filepath.Join(orderDir, name), 0700); err != nil {
			t.Fatal(err)
		}
	}
	for _, name := range []string{"第10集.mp4", "第2集.mp4", "第1集.mp4"} {
		if err := os.WriteFile(filepath.Join(orderDir, name), nil, 0600); err != nil {
			t.Fatal(err)
		}
	}
	app := newShareTestServer(t, c)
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
		if _, ok := b.Defaults["audio"]; ok || b.Defaults["audio_bitrate"] != "128k" {
			t.Fatalf("unexpected audio defaults: %+v", b.Defaults)
		}
		if name == "影片/一级 #1" && (len(b.Items) != 2 || b.Items[1].Name != "示例 + #100%.mkv") {
			t.Fatalf("listing %+v", b.Items)
		}
	}
	var ordered browseResult
	data := request("/_ui/list?path="+url.QueryEscape("影片/排序"), "GET", true, 200)
	if err := json.Unmarshal([]byte(data), &ordered); err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, item := range ordered.Items {
		names = append(names, item.Name)
	}
	if !slices.Equal(names, []string{"第一季", "第二季", "第十季", "第1集.mp4", "第2集.mp4", "第10集.mp4"}) {
		t.Errorf("unexpected listing order %v", names)
	}
	name := "影片/一级 #1/示例 + #100%.mkv"
	src, err := app.lookup(t.Context(), name)
	if err != nil {
		t.Fatal(err)
	}
	info, err := transcode.ParseProbe([]byte(`{"format":{"duration":"13.2"},"streams":[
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
		p, err := c.Params(url.Values{"subtitle": {sub}})
		if err != nil {
			t.Fatal(err)
		}
		m, err := transcode.NewMovie(src, info, p, "software")
		if err != nil || ids[m.ID] {
			t.Fatalf("cache collision or error: %v", err)
		}
		ids[m.ID] = true
	}
	for _, sub := range []string{"0", "3", "4", "bad", "-1"} {
		p, err := c.Params(url.Values{"subtitle": {sub}})
		if err == nil {
			_, err = transcode.NewMovie(src, info, p, "software")
		}
		if err == nil {
			t.Errorf("accepted subtitle %s", sub)
		}
	}
	if app.jobs.Snapshot().Starts != 0 {
		t.Fatal("browsing started an encoder")
	}
}
