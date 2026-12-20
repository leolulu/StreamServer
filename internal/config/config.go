// Package config parses StreamServer settings and playback parameters.
package config

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/BurntSushi/toml"
)

// Config is a validated snapshot. Requests retain their snapshot across reloads.
type Config struct {
	Listen   string
	Encoder  string
	CacheMiB int64 `toml:"cache_mib"`
	Workers  int
	Defaults struct {
		Bitrate      string
		Resolution   string
		FPS          string
		Audio        string
		AudioBitrate string `toml:"audio_bitrate"`
	}
	ShareEntries map[string]any    `toml:"shares"`
	Shares       map[string]string `toml:"-"` // URL key -> configured absolute path
	shareLabels  map[string]string // only unnamed shares display an absolute path
}

// Load reads and validates a local TOML file.
func Load(filename string) (Config, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return Config{}, err
	}
	return Parse(filename, data)
}

// Parse resolves relative share paths from the location of the TOML file.
func Parse(filename string, data []byte) (Config, error) {
	var c Config
	md, err := toml.Decode(string(data), &c)
	if err != nil {
		return c, err
	}
	if keys := md.Undecoded(); len(keys) > 0 {
		return c, fmt.Errorf("未知配置项 %s", keys[0])
	}
	if c.Listen == "" || c.Workers < 1 || c.Workers > 64 || c.CacheMiB < 1 || c.CacheMiB > 1<<30 {
		return c, errors.New("请检查 listen, workers (1–64) 和 cache_mib")
	}
	if err = c.loadShares(filepath.Dir(filename)); err != nil {
		return c, err
	}
	_, err = c.Params(nil)
	return c, err
}

// ShareID keeps paths out of URLs. The ID must not depend on list order or the
// directory's last component, which can be identical on several drives.
func ShareID(path string) string {
	digest := sha256.Sum256([]byte(filepath.Clean(path)))
	return fmt.Sprintf("path-%x", digest[:10])
}

func (c Config) ShareLabel(key string) string {
	if label, ok := c.shareLabels[key]; ok {
		return label
	}
	return key
}

func (c *Config) loadShares(dir string) error {
	c.Shares = make(map[string]string)
	c.shareLabels = make(map[string]string)
	var paths []any
	for alias, entry := range c.ShareEntries {
		// A string named "paths" is still a normal legacy alias.
		if list, ok := entry.([]any); ok && alias == "paths" {
			paths = list
			continue
		}
		root, ok := entry.(string)
		if !ok {
			return fmt.Errorf("[shares] 中 %q 应为目录字符串，未命名目录请放入 paths 数组", alias)
		}
		if !filepath.IsLocal(alias) || strings.ContainsAny(alias, "/\\:?#") || alias == "." || alias == "_ts" || root == "" {
			return fmt.Errorf("无效的共享目录 %q", alias)
		}
		c.Shares[alias] = root
	}
	for i, entry := range paths {
		path, ok := entry.(string)
		if !ok || !filepath.IsAbs(path) {
			return fmt.Errorf("[shares] 的 paths 第 %d 项必须是绝对路径字符串", i+1)
		}
		path = filepath.Clean(path)
		id := ShareID(path)
		if _, exists := c.Shares[id]; exists {
			if c.shareLabels[id] == path {
				continue
			}
			return fmt.Errorf("共享名 %q 与未命名目录 %q 的标识冲突", id, path)
		}
		c.Shares[id] = path
		c.shareLabels[id] = path
	}
	if len(c.Shares) == 0 {
		return errors.New("请在 [shares] 中配置至少一个共享目录")
	}
	// Startup must not touch removable drives or wait for Windows SMB I/O.
	// Resolve links and check availability only when a share is requested.
	for alias, root := range c.Shares {
		if !filepath.IsAbs(root) {
			root = filepath.Join(dir, root)
		}
		c.Shares[alias] = filepath.Clean(root)
	}
	return nil
}
