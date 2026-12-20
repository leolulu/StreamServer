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
func Sidecar(video File, name string) (File, error) {
	if !SubtitleName(name) {
		return File{}, os.ErrNotExist
	}
	// video.Path is the canonical path verified against the current share.
	dir := filepath.Dir(video.Path)
	path := filepath.Join(dir, name)
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() {
		return File{}, os.ErrNotExist
	}
	real, err := filepath.EvalSymlinks(path)
	if err != nil || filepath.Dir(real) != dir || !SubtitleName(filepath.Base(real)) {
		return File{}, os.ErrNotExist
	}
	return fingerprint(real, st), nil
}
