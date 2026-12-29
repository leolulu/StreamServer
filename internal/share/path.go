// Package share resolves read-only media and subtitle paths within configured roots.
package share

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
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
	base, rel, ok := splitPath(shares, name)
	if !ok || !MediaName(rel) {
		return File{}, os.ErrNotExist
	}
	return regularFile(base, rel)
}

// ReadDir lists through the checked handle, without reopening a user-supplied path.
func ReadDir(shares map[string]string, name string) ([]os.DirEntry, error) {
	base, rel, ok := splitPath(shares, name)
	if !ok {
		return nil, os.ErrNotExist
	}
	dir, err := openDir(base, rel)
	if err != nil {
		return nil, err
	}
	defer dir.Close()
	entries, err := fs.ReadDir(dir.FS(), ".")
	if err != nil {
		return nil, fmt.Errorf("%w: 列举目录 %q: %w", ErrUnavailable, dir.Name(), err)
	}
	return entries, nil
}

// Validate the entire URL before touching a potentially offline share.
func splitPath(shares map[string]string, name string) (string, string, bool) {
	alias, rel, hasChild := strings.Cut(name, "/")
	base, known := shares[alias]
	if !hasChild {
		return base, ".", known
	}
	if !known || strings.ContainsAny(rel, "\\:\x00\r\n") || !filepath.IsLocal(filepath.FromSlash(rel)) {
		return "", "", false
	}
	for part := range strings.SplitSeq(rel, "/") {
		if part == "" || strings.HasSuffix(part, ".") || strings.HasSuffix(part, " ") {
			return "", "", false
		}
	}
	return base, rel, true
}

// The configured path is trusted. Let Windows follow junctions in it, including
// those resolved by the SMB server. Below that point only accept real directories:
// FFmpeg will later reopen the path by name, outside of os.Root.
func openDir(base, rel string) (*os.Root, error) {
	dir, err := os.OpenRoot(base)
	if err != nil {
		return nil, fmt.Errorf("%w: 打开共享根目录: %w", ErrUnavailable, err)
	}
	if rel == "." {
		return dir, nil
	}
	for part := range strings.SplitSeq(rel, "/") {
		st, err := dir.Lstat(part)
		if err != nil {
			dir.Close()
			return nil, fmt.Errorf("检查子目录 %q: %w", dir.Name(), err)
		}
		if !st.IsDir() {
			dir.Close()
			return nil, os.ErrNotExist
		}
		next, err := dir.OpenRoot(part)
		dir.Close()
		if err != nil {
			return nil, fmt.Errorf("%w: 打开子目录 %q: %w", ErrUnavailable, dir.Name(), err)
		}
		dir = next
	}
	return dir, nil
}

func regularFile(base, rel string) (File, error) {
	dir, err := openDir(base, path.Dir(rel))
	if err != nil {
		return File{}, err
	}
	defer dir.Close()
	st, err := dir.Lstat(path.Base(rel))
	if err != nil {
		return File{}, fmt.Errorf("检查文件 %q: %w", dir.Name(), err)
	}
	if !st.Mode().IsRegular() {
		return File{}, os.ErrNotExist
	}
	return fingerprint(filepath.Join(base, filepath.FromSlash(rel)), st), nil
}

func MediaName(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".mkv", ".mp4", ".m4v", ".webm", ".mov", ".ts", ".mts", ".m2ts", ".mpg", ".mpeg", ".avi", ".wmv", ".flv", ".vob", ".ogv":
		return true
	}
	return false
}
