package share

import (
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// Use an explicit demuxer. This input can only be a text subtitle, even if
// someone gives another type of file a subtitle extension.
func SubtitleFormat(name string) string {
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

func SubtitleName(name string) bool {
	return SubtitleFormat(name) != "" && !strings.HasPrefix(name, ".") &&
		utf8.ValidString(name) && !strings.ContainsAny(name, "/\\:\x00\r\n") && filepath.IsLocal(name)
}

// Sidecar only accepts a regular subtitle file next to the verified video.
func Sidecar(root string, video File, name string) (File, error) {
	if !SubtitleName(name) {
		return File{}, os.ErrNotExist
	}
	rel, err := filepath.Rel(root, filepath.Join(filepath.Dir(video.Path), name))
	if err != nil || !filepath.IsLocal(rel) {
		return File{}, os.ErrNotExist
	}
	return regularFile(root, filepath.ToSlash(rel))
}
