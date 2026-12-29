package server

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"streamserver/internal/config"
	"streamserver/internal/share"
)

func TestShareErrorsStayOnServer(t *testing.T) {
	c := testConfig(t)
	missing := filepath.Join(c.Shares["影片"], "未连接的磁盘")
	c.Shares["离线"] = missing
	app := newShareTestServer(t, c)
	var output strings.Builder
	previous := log.Writer()
	log.SetOutput(&output)
	defer log.SetOutput(previous)

	body := shareRequest(t, app, "/_ui/list?path=离线", 503)
	if strings.TrimSpace(body) != share.ErrUnavailable.Error() {
		t.Fatalf("unexpected client detail: %q", body)
	}
	_, err := share.ReadDir(c.Shares, "离线")
	var pathErr *os.PathError
	if !errors.Is(err, share.ErrUnavailable) || !errors.As(err, &pathErr) {
		t.Fatalf("lost underlying error: %v", err)
	}
	for _, detail := range []string{"浏览目录失败", missing, pathErr.Err.Error()} {
		if !strings.Contains(output.String(), detail) {
			t.Errorf("missing %q in console log: %s", detail, output.String())
		}
	}
	body = shareRequest(t, app, "/_ui/media?path=影片/missing.mp4", 404)
	if strings.Contains(body, "missing.mp4") || !strings.Contains(output.String(), "missing.mp4") {
		t.Fatalf("unexpected error visibility: %s, log: %s", body, output.String())
	}
}

func TestUnavailableSharesRecover(t *testing.T) {
	dir := testConfig(t).Shares["影片"]
	configPath := filepath.Join(dir, "config.toml")
	original, err := os.ReadFile(configPath)
	if err != nil {
		t.Fatal(err)
	}
	prefix, _, _ := strings.Cut(string(original), "[shares]")
	missing := filepath.Join(dir, "未挂载")
	raw := prefix + fmt.Sprintf("[shares]\n'本地' = '本地'\n'不是目录' = 'config.toml'\npaths = ['%s']\n", missing)
	if err := os.WriteFile(configPath, []byte(raw), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.Load(configPath)
	if err != nil {
		t.Fatal(err)
	}
	app := newShareTestServer(t, cfg)
	id := config.ShareID(missing)
	// All three roots are initially inaccessible, including an ordinary file.
	var list browseResult
	if err := json.Unmarshal([]byte(shareRequest(t, app, "/_ui/list", 200)), &list); err != nil || len(list.Items) != 3 {
		t.Fatal("expected all configured shares")
	}
	for _, alias := range []string{"本地", "不是目录", id} {
		shareRequest(t, app, "/_ui/list?path="+url.QueryEscape(alias), 503)
		shareRequest(t, app, "/_ui/media?path="+url.QueryEscape(alias+"/test.mkv"), 503)
		shareRequest(t, app, "/"+alias+"/test.mkv.m3u8", 503)
	}
	shareRequest(t, app, "/_ui/list?path=未配置", 404)
	shareRequest(t, app, "/_ui/list?path="+id+"%2F..", 404)
	shareRequest(t, app, "/health", 200)
	if err := os.Mkdir(cfg.Shares["本地"], 0700); err != nil {
		t.Fatal(err)
	}
	shareRequest(t, app, "/_ui/list?path=本地", 200)
	shareRequest(t, app, "/_ui/list?path="+id, 503)
	if err := os.Mkdir(missing, 0700); err != nil {
		t.Fatal(err)
	}
	segment := seedShareVideo(t, app, id)
	if !strings.Contains(shareRequest(t, app, "/_ui/list?path="+id, 200), "test.mkv") {
		t.Fatal("missing restored file")
	}
	shareRequest(t, app, "/_ui/media?path="+id+"/test.mkv", 200)
	playlist := "/" + id + "/test.mkv.m3u8"
	shareRequest(t, app, playlist, 200)
	shareRequest(t, app, segment, 200)
	// Going offline must not destroy the manifest registration or serve a
	// cached segment before its source is checked.
	moved := filepath.Join(dir, "removed")
	if err := os.Rename(missing, moved); err != nil {
		t.Fatal(err)
	}
	shareRequest(t, app, playlist, 503)
	shareRequest(t, app, segment, 503)
	shareRequest(t, app, "/_ui/list?path=本地", 200)
	if err := os.Rename(moved, missing); err != nil {
		t.Fatal(err)
	}
	shareRequest(t, app, segment, 200)
	shareRequest(t, app, playlist, 200)
	if app.jobs.Snapshot().Starts != 0 {
		t.Error("offline request started FFmpeg")
	}
}

func TestSlowShareDoesNotBlockOthers(t *testing.T) {
	c := testConfig(t)
	c.Shares["slow"] = t.TempDir()
	app := newShareTestServer(t, c)
	segment := seedShareVideo(t, app, "影片")
	slow := app.access["slow"]
	slow.timeout = 90 * time.Millisecond
	started := make(chan bool, cap(slow.files))
	release := make(chan struct{})
	defer close(release)
	done := make(chan error, cap(slow.files))
	// Simulate kernel calls which cannot be cancelled. After a client
	// times out, further requests must still be bounded for this one root.
	for i := 0; i < cap(slow.files); i++ {
		go func() {
			_, err := shareIO(t.Context(), slow, "读取测试", func() (int, error) { started <- true; <-release; return 1, nil })
			done <- err
		}()
	}
	for i := 0; i < cap(slow.files); i++ {
		select {
		case <-started:
		case <-time.After(2 * time.Second):
			t.Fatal("failed to start simulated I/O")
		}
	}
	shareRequest(t, app, "/_ui/list?path=影片", 200)
	shareRequest(t, app, "/_ui/list", 200)
	shareRequest(t, app, "/health", 200)
	shareRequest(t, app, "/影片/test.mkv.m3u8", 200)
	shareRequest(t, app, segment, 200)
	for i := 0; i < cap(slow.files); i++ {
		select {
		case err := <-done:
			if !errors.Is(err, share.ErrUnavailable) {
				t.Fatal(err)
			}
		case <-time.After(time.Second):
			t.Fatal("I/O deadline not enforced")
		}
	}
	shareRequest(t, app, "/_ui/list?path=slow", 503)
	if len(slow.files) != cap(slow.files) {
		t.Fatal("timed out work released a slot early")
	}
	if app.access["影片"].probes == slow.probes {
		t.Fatal("probe concurrency shared between roots")
	}
	shareRequest(t, app, "/_ui/list?path=影片", 200)
	shareRequest(t, app, segment, 200)
}

func TestWatchStopsOnlyUnavailableRoot(t *testing.T) {
	c := testConfig(t)
	c.Shares["removed"] = filepath.Join(c.Shares["影片"], "missing")
	app := newShareTestServer(t, c)
	a, b := app.access["removed"], app.access["影片"]
	a.timeout = 20 * time.Millisecond
	ctx, stop := context.WithCancelCause(t.Context())
	defer stop(nil)
	other, stopOther := context.WithCancelCause(t.Context())
	defer stopOther(nil)
	go a.watch(ctx, stop)
	go b.watch(other, stopOther)
	select {
	case <-ctx.Done():
		if !errors.Is(context.Cause(ctx), share.ErrUnavailable) || other.Err() != nil {
			t.Error("unexpected cancellation")
		}
	case <-time.After(time.Second):
		t.Fatal("disconnected input retained its encoder")
	}
	shareRequest(t, app, "/health", 200)
}
