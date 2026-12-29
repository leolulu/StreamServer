package update

import (
	"errors"
	"io"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
)

const marker = "owner.lock"

func workspace(exe string) string {
	return filepath.Join(filepath.Dir(exe), ".streamserver-update")
}

func copyExecutable(src, dst string) (string, error) {
	f, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer f.Close()
	return writeExecutable(dst, f)
}

// The download and helper share an exclusive handle. Windows releases it even
// on a crash. A different process cannot clean or reuse a live workspace.
func openMarker(dir string, mode uint32) (*os.File, error) {
	path := filepath.Join(dir, marker)
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE, 0, nil, mode,
		windows.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(h), path), nil
}

func owner(exe string) string {
	return "StreamServer update\n" + filepath.Base(exe)
}

func createWorkspace(exe string) (*os.File, error) {
	dir := workspace(exe)
	if err := os.Mkdir(dir, 0700); err != nil {
		return nil, err
	}
	f, err := openMarker(dir, windows.CREATE_NEW)
	if err != nil {
		os.Remove(dir)
		return nil, err
	}
	if _, err := f.WriteString(owner(exe)); err != nil {
		f.Close()
		os.Remove(f.Name())
		os.Remove(dir)
		return nil, err
	}
	return f, nil
}

// Never recursively delete an installation subdirectory. Ignore unrecognized
// directories, junctions and files left by the user.
func cleanup(exe string) bool {
	dir := workspace(exe)
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return true
	}
	f, err := openMarker(dir, windows.OPEN_EXISTING)
	if err != nil {
		return !errors.Is(err, windows.ERROR_SHARING_VIOLATION)
	}
	text, err := io.ReadAll(io.LimitReader(f, 4096))
	if err != nil || string(text) != owner(exe) {
		f.Close()
		return true
	}
	for _, name := range []string{"new.exe", "updater.exe", "old.exe"} {
		path := filepath.Join(dir, name)
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
			if err := os.Remove(path); err != nil {
				f.Close()
				return false
			}
		}
	}
	f.Close()
	if os.Remove(f.Name()) == nil {
		os.Remove(dir)
	}
	return true
}
