package server

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"streamserver/internal/config"
	"streamserver/internal/share"
)

func TestPathOnlyShares(t *testing.T) {
	root := testConfig(t).Shares["影片"]
	filename := filepath.Join(root, "config.toml")
	original, err := os.ReadFile(filename)
	if err != nil {
		t.Fatal(err)
	}
	base, _, _ := strings.Cut(string(original), "[shares]")
	load := func(body string) (config.Config, error) {
		t.Helper()
		if err := os.WriteFile(filename, []byte(base+"[shares]\n"+body+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return config.Load(filename)
	}
	first := filepath.Join(root, "A #1", "电影")
	second := filepath.Join(root, "B, + 100%", "电影")
	for _, dir := range []string{first, second} {
		if err := os.MkdirAll(dir, 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "同名.mkv"), []byte(dir), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := load(fmt.Sprintf("'资料' = '.'\npaths = [\n '%s',\n '%s',\n '%s',\n]", first, second, first))
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Shares) != 3 || cfg.Shares["资料"] != root {
		t.Fatalf("unexpected shares: %+v", cfg.Shares)
	}
	app := newShareTestServer(t, cfg)
	list, err := app.browse("")
	if err != nil || len(list.Items) != 3 {
		t.Fatalf("root: %+v %v", list, err)
	}
	lookup := map[string]string{}
	for _, entry := range list.Items {
		lookup[entry.Name] = entry.ID
	}
	if key, ok := lookup["资料"]; !ok || key != "" {
		t.Fatal("legacy alias changed")
	}
	if lookup[first] == lookup[second] {
		t.Fatal("same basenames must remain distinct")
	}
	reversed, err := load(fmt.Sprintf("paths = ['%s','%s']", second, first))
	if err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{first, second} {
		id := lookup[path]
		if id == "" || strings.ContainsAny(id, "/\\:#%?") || reversed.ShareLabel(id) != path {
			t.Errorf("invalid or unstable key for %s", path)
		}
		// Windows may use different spellings for the same temporary directory.
		wantPath := filepath.Join(path, "同名.mkv")
		want, err := os.Stat(wantPath)
		if err != nil {
			t.Fatal(err)
		}
		got, err := share.Lookup(reversed.Shares, id+"/同名.mkv")
		if err != nil {
			t.Fatalf("lookup %q: %v", id, err)
		}
		actual, err := os.Stat(got.Path)
		if err != nil {
			t.Fatal(err)
		}
		if !os.SameFile(actual, want) {
			t.Errorf("lookup %q: got %q, want %q", id, got.Path, wantPath)
		}
		if _, err := share.Lookup(reversed.Shares, path+"/同名.mkv"); err == nil {
			t.Error("accepted raw system path as URL")
		}
		if _, err := share.Lookup(reversed.Shares, id+"/../同名.mkv"); err == nil {
			t.Error("allowed parent path")
		}
	}
	legacy, err := load("'paths' = '.'")
	if err != nil || legacy.Shares["paths"] != root {
		t.Fatalf("existing alias named paths: %v", err)
	}
	if _, err := load("'影片' = '.'\npaths = []"); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []string{
		"paths = []", "paths = ['']", "paths = ['../电影']", "paths = [3]", "'影片' = [1]", "paths = [false]",
		fmt.Sprintf("'%s' = '.'\npaths = ['%s']", lookup[first], first),
	} {
		if _, err := load(invalid); err == nil {
			t.Errorf("accepted invalid config %s", invalid)
		}
	}
}
