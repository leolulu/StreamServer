package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Use an explicit demuxer. This input can only be a text subtitle, even if
// someone gives another type of file a subtitle extension.
func subtitleFormat(name string) string {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".ass", ".ssa":
		return "ass"
	case ".srt":
		return "srt"
	case ".vtt":
		return "webvtt"
	}
	return ""
}

func subtitleName(name string) bool {
	return subtitleFormat(name) != "" && !strings.HasPrefix(name, ".") &&
		utf8.ValidString(name) && !strings.ContainsAny(name, "/\\:\x00\r\n") && filepath.IsLocal(name)
}

// Split out the optional filename before parsing the existing track and
// encoding parameters. Leave repeated keys for the normal duplicate check.
func (c config) parseLink(q url.Values) (params, string, error) {
	var file string
	if name, ok := strings.CutPrefix(q.Get("subtitle"), "file:"); ok && len(q["subtitle"]) == 1 {
		if !subtitleName(name) {
			return params{}, "", errors.New("外挂字幕请使用同目录下的 SRT、ASS、SSA 或 VTT 文件名")
		}
		file = name
		q.Del("subtitle")
	}
	p, err := c.parse(q)
	return p, file, err
}

func (share *shareAccess) sidecar(ctx context.Context, video source, name string) (source, error) {
	if !subtitleName(name) {
		return source{}, os.ErrNotExist
	}
	return shareIO(ctx, share, func() (source, error) {
		// video.path is the canonical path verified against the current share.
		dir := filepath.Dir(video.path)
		path := filepath.Join(dir, name)
		st, err := os.Lstat(path)
		if err != nil || !st.Mode().IsRegular() {
			return source{}, os.ErrNotExist
		}
		real, err := filepath.EvalSymlinks(path)
		if err != nil || filepath.Dir(real) != dir || !subtitleName(filepath.Base(real)) {
			return source{}, os.ErrNotExist
		}
		return fingerprint(real, st), nil
	})
}

func (m *movie) useSidecar(src source, info probeInfo) {
	m.external = src
	m.sub = track{Codec: subtitleFormat(src.path), Render: "text"}
	if m.sub.Codec == "ass" {
		m.fonts = info.fonts
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|sidecar1|%q|%d|%d", m.id, src.path, src.size, src.modified)))
	m.id = fmt.Sprintf("%x", sum[:16])
}
