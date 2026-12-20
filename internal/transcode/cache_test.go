package transcode

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func makeCache(t *testing.T, limit int64) *Cache {
	t.Helper()
	c, err := OpenCache(t.TempDir(), limit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(c.Close)
	return c
}

func storePacket(t *testing.T, c *Cache, k string) []byte {
	t.Helper()
	packet := make([]byte, 188)
	packet[0] = 0x47
	file := filepath.Join(c.dir, "tmp")
	if err := os.WriteFile(file, packet, 0600); err != nil {
		t.Fatal(err)
	}
	if err := c.Put(k, file, 188); err != nil {
		t.Fatal(err)
	}
	return packet
}

func TestCacheLimitAndReopen(t *testing.T) {
	dir := t.TempDir()
	c, err := OpenCache(dir, 376)
	if err != nil {
		t.Fatal(err)
	}
	if another, err := OpenCache(dir, 376); err == nil {
		another.Close()
		t.Fatal("second owner")
	}
	m := Movie{ID: strings.Repeat("a", 32)}
	storePacket(t, c, m.Key(0))
	storePacket(t, c, m.Key(1))
	c.get(m.Key(0))
	storePacket(t, c, m.Key(2))
	if c.used != 376 || c.get(m.Key(1)) != nil || c.get(m.Key(0)) == nil {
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
	c.Close()
	c, err = OpenCache(dir, 188)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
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
