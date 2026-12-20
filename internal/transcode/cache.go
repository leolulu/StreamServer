package transcode

import (
	"container/list"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"time"

	"streamserver/internal/process"
)

// Cache stores completed segments. The scheduler serializes access. Only files
// matching our own cache naming scheme participate in eviction.
type Cache struct {
	dir         string
	lock        *os.File
	limit, used int64
	files       map[string]*list.Element
	order       list.List
}

type diskFile struct {
	name     string
	size     int64
	modified time.Time
}

var cachePattern = regexp.MustCompile(`^v1-[0-9a-f]{32}-[0-9]+\.chunk$`)
var workPattern = regexp.MustCompile(`^\.streamserver-run-[0-9]+$`)
var partPattern = regexp.MustCompile(`^[0-9]+\.part$`)

func (c *Cache) Close() { c.lock.Close() }

// Only clear the numbered parts we create, even after an interrupted exit.
func cleanParts(dir string) {
	leftovers, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, f := range leftovers {
		if f.Name() == "fonts" && f.IsDir() && f.Type()&os.ModeSymlink == 0 {
			cleanFonts(filepath.Join(dir, "fonts"))
		}
		if f.Type().IsRegular() && (partPattern.MatchString(f.Name()) || f.Name() == "window.ass") {
			os.Remove(filepath.Join(dir, f.Name()))
		}
	}
	os.Remove(dir) // succeeds only if empty
}

// OpenCache locks the directory and rebuilds the index from completed segments.
func OpenCache(dir string, limit int64) (*Cache, error) {
	if err := os.MkdirAll(dir, 0700); err != nil {
		return nil, err
	}
	lock, err := os.OpenFile(filepath.Join(dir, ".streamserver.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	if err := process.LockFile(lock); err != nil {
		lock.Close()
		return nil, fmt.Errorf("请为每个实例使用独立缓存目录: %w", err)
	}
	c := &Cache{dir: dir, lock: lock, limit: limit, files: make(map[string]*list.Element)}
	entries, err := os.ReadDir(dir)
	if err != nil {
		c.Close()
		return nil, err
	}
	var found []diskFile
	for _, e := range entries {
		if e.IsDir() && e.Type()&os.ModeSymlink == 0 && workPattern.MatchString(e.Name()) {
			cleanParts(filepath.Join(dir, e.Name()))
			continue
		}
		if !cachePattern.MatchString(e.Name()) || !e.Type().IsRegular() {
			continue
		}
		if st, err := e.Info(); err == nil {
			found = append(found, diskFile{e.Name(), st.Size(), st.ModTime()})
		}
	}
	sort.Slice(found, func(i, j int) bool { return found[i].modified.Before(found[j].modified) })
	for _, f := range found {
		c.files[f.name] = c.order.PushBack(f)
		c.used += f.size
	}
	c.evict()
	return c, nil
}

func (c *Cache) forget(e *list.Element) {
	f := c.order.Remove(e).(diskFile)
	delete(c.files, f.name)
	c.used -= f.size
}

func (c *Cache) evict() {
	for e := c.order.Front(); e != nil && c.used > c.limit; {
		next := e.Next()
		err := os.Remove(filepath.Join(c.dir, e.Value.(diskFile).name))
		if err == nil || os.IsNotExist(err) {
			c.forget(e)
		}
		e = next
	}
}

func (c *Cache) get(key string) []byte {
	e := c.files[key]
	if e == nil {
		return nil
	}
	data, err := os.ReadFile(filepath.Join(c.dir, key))
	if err != nil || int64(len(data)) != e.Value.(diskFile).size || !ValidTS(data) {
		c.forget(e)
		return nil
	}
	c.order.MoveToBack(e)
	return data
}

func ValidTS(b []byte) bool { return len(b) >= 188 && len(b)%188 == 0 && b[0] == 0x47 }

// Put publishes a completed segment. The caller serializes access to the cache.
func (c *Cache) Put(key, tmp string, size int64) error {
	if size > c.limit {
		return nil
	}
	if err := os.Rename(tmp, filepath.Join(c.dir, key)); err != nil {
		return err
	}
	if old := c.files[key]; old != nil {
		c.forget(old)
	}
	c.files[key] = c.order.PushBack(diskFile{key, size, time.Now()})
	c.used += size
	c.evict()
	return nil
}
