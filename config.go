package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

type config struct {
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

func loadConfig(filename string) (config, error) {
	data, err := os.ReadFile(filename)
	if err != nil {
		return config{}, err
	}
	return parseConfig(filename, data)
}

func parseConfig(filename string, data []byte) (config, error) {
	var c config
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
	_, err = c.parse(nil)
	return c, err
}

// Keep paths out of URLs. The ID must not depend on list order or the
// directory's last component, which can be identical on several drives.
func shareID(path string) string {
	digest := sha256.Sum256([]byte(filepath.Clean(path)))
	return fmt.Sprintf("path-%x", digest[:10])
}

func (c config) shareLabel(key string) string {
	if label, ok := c.shareLabels[key]; ok {
		return label
	}
	return key
}

func (c *config) loadShares(dir string) error {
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
		id := shareID(path)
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

type rate struct{ Num, Den int }

func (r rate) value() float64 { return float64(r.Num) / float64(r.Den) }
func (r rate) String() string { return fmt.Sprintf("%d/%d", r.Num, r.Den) }
func parseRate(s string) (rate, error) {
	if s == "source" {
		return rate{}, nil
	}
	a, b, ok := strings.Cut(s, "/")
	if !ok {
		b = "1"
	}
	n, e := strconv.Atoi(a)
	d, f := strconv.Atoi(b)
	r := rate{n, d}
	if e != nil || f != nil || d < 1 || d > 1000000 || n < 1 || r.value() < 1 || r.value() > 120 {
		return rate{}, errors.New("fps 请用 source、1–120 的整数或 24000/1001 这样的分数")
	}
	return r, nil
}

type params struct {
	Bitrate, Width, Height int
	FPS                    rate
	Audio                  string
	AudioBitrate           int
	Subtitle               int
}

var bitrateRE = regexp.MustCompile(`^([0-9]{1,9}(?:\.[0-9]{1,3})?)([kKmM]?)$`)

func bits(s string, min, max int) (int, error) {
	m := bitrateRE.FindStringSubmatch(s)
	if m == nil {
		return 0, errors.New("码率格式示例 3M、1.5M 或 600k")
	}
	n, _ := strconv.ParseFloat(m[1], 64)
	switch strings.ToLower(m[2]) {
	case "k":
		n *= 1000
	case "m":
		n *= 1000000
	}
	if n < float64(min) || n > float64(max) {
		return 0, fmt.Errorf("码率范围为 %d 至 %d bit/s", min, max)
	}
	return int(n + 0.5), nil
}
func (c config) parse(q url.Values) (p params, err error) {
	d := c.Defaults
	subtitle := "none"
	values := map[string]*string{"bitrate": &d.Bitrate, "resolution": &d.Resolution, "fps": &d.FPS, "audio": &d.Audio, "audio_bitrate": &d.AudioBitrate, "subtitle": &subtitle}
	for k, v := range q {
		dst, ok := values[k]
		if !ok || len(v) != 1 || v[0] == "" {
			return p, fmt.Errorf("未知参数、重复参数或参数为空 %q", k)
		}
		*dst = v[0]
	}
	if p.Bitrate, err = bits(d.Bitrate, 32000, 100000000); err != nil {
		return p, fmt.Errorf("bitrate: %w", err)
	}
	if p.AudioBitrate, err = bits(d.AudioBitrate, 32000, 320000); err != nil {
		return p, fmt.Errorf("audio_bitrate: %w", err)
	}
	if d.Resolution != "source" {
		height := strings.TrimSuffix(d.Resolution, "p")
		if width, h, box := strings.Cut(d.Resolution, "x"); box {
			p.Width, err = strconv.Atoi(width)
			if err != nil || p.Width < 64 || p.Width > 7680 || p.Width%2 != 0 {
				return p, errors.New("分辨率宽度须为 64–7680 的偶数，例如 1280x720")
			}
			height = h
		}
		p.Height, err = strconv.Atoi(height)
		if err != nil || p.Height < 64 || p.Height > 4320 || p.Height%2 != 0 {
			return p, errors.New("resolution 请用 source、720p 或 1280x720，高度须为 64–4320 的偶数")
		}
	}
	if p.FPS, err = parseRate(d.FPS); err != nil {
		return p, err
	}
	p.Audio = d.Audio
	if p.Audio != "none" && p.Audio != "default" {
		n, e := strconv.Atoi(p.Audio)
		if e != nil || n < 1 {
			return p, errors.New("audio 请用 default、none 或从 1 开始的音轨序号")
		}
	}
	if subtitle != "none" {
		p.Subtitle, err = strconv.Atoi(subtitle)
		if err != nil || p.Subtitle < 1 {
			return p, errors.New("subtitle 请用 none、从 1 开始的字幕轨序号或 file:同目录字幕文件名")
		}
	}
	return p, nil
}

func resolveFile(shares map[string]string, name string) (string, os.FileInfo, error) {
	return resolvePath(shares, name, false)
}

func resolvePath(shares map[string]string, name string, directory bool) (string, os.FileInfo, error) {
	alias, rel, hasChild := strings.Cut(name, "/")
	root, known := shares[alias]
	if !known || (!hasChild && !directory) {
		return "", nil, os.ErrNotExist
	}
	if hasChild {
		if strings.ContainsAny(rel, "\\:\x00") || !filepath.IsLocal(filepath.FromSlash(rel)) {
			return "", nil, os.ErrNotExist
		}
		for _, part := range strings.Split(rel, "/") {
			if part == "" || part == "." || part == ".." || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
				return "", nil, os.ErrNotExist
			}
		}
	}
	root, err := filepath.EvalSymlinks(root)
	if err != nil {
		return "", nil, errShareUnavailable
	}
	st, err := os.Stat(root)
	if err != nil || !st.IsDir() {
		return "", nil, errShareUnavailable
	}
	if !hasChild {
		return root, st, nil
	}
	full, err := filepath.EvalSymlinks(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return "", nil, os.ErrNotExist
	}
	within, err := filepath.Rel(root, full)
	if err != nil || !filepath.IsLocal(within) {
		return "", nil, os.ErrNotExist
	}
	if !directory && !mediaName(full) {
		return "", nil, os.ErrNotExist
	}
	st, err = os.Stat(full)
	if err != nil || (directory && !st.IsDir()) || (!directory && !st.Mode().IsRegular()) {
		return "", nil, os.ErrNotExist
	}
	return full, st, nil
}

func mediaName(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mkv", ".mp4", ".m4v", ".webm", ".mov", ".ts", ".mts", ".m2ts", ".mpg", ".mpeg", ".avi", ".wmv", ".flv", ".vob", ".ogv":
		return true
	}
	return false
}
