// Package share resolves read-only media and subtitle paths within configured roots.
package share

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
)

// ErrUnavailable distinguishes a disconnected root from a missing file.
var ErrUnavailable = errors.New("共享目录暂时无法访问，请检查设备、网络或读取权限")

// File identifies one version of a file inside a configured share.
type File struct {
	Path           string
	Size, Modified int64
}

func fingerprint(path string, st os.FileInfo) File {
	return File{path, st.Size(), st.ModTime().UnixNano()}
}

// Lookup resolves a media URL and captures the file identity used for caching.
func Lookup(shares map[string]string, name string) (File, error) {
	path, st, err := resolvePath(shares, name, false)
	if err != nil {
		return File{}, err
	}
	return fingerprint(path, st), nil
}

// Directory checks every path component before allowing a directory listing.
func Directory(shares map[string]string, name string) (string, error) {
	path, _, err := resolvePath(shares, name, true)
	return path, err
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
		return "", nil, ErrUnavailable
	}
	st, err := os.Stat(root)
	if err != nil || !st.IsDir() {
		return "", nil, ErrUnavailable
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
	if !directory && !MediaName(full) {
		return "", nil, os.ErrNotExist
	}
	st, err = os.Stat(full)
	if err != nil || (directory && !st.IsDir()) || (!directory && !st.Mode().IsRegular()) {
		return "", nil, os.ErrNotExist
	}
	return full, st, nil
}

func MediaName(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mkv", ".mp4", ".m4v", ".webm", ".mov", ".ts", ".mts", ".m2ts", ".mpg", ".mpeg", ".avi", ".wmv", ".flv", ".vob", ".ogv":
		return true
	}
	return false
}
