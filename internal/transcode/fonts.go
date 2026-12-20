package transcode

import (
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

type fontAttachment struct{ index, size int }

// Never pass attachment filenames to FFmpeg as output paths. Use one local
// directory per active task. libass identifies faces by their internal names.
func (f fontAttachment) path() string {
	return filepath.Join("fonts", "face-"+strconv.Itoa(f.index)+".ttf")
}

func isFont(codec, name, mime string) bool {
	switch strings.ToLower(codec) {
	case "ttf", "otf":
		return true
	}
	switch strings.ToLower(filepath.Ext(name)) {
	case ".ttf", ".otf", ".ttc", ".otc":
		return true
	}
	switch strings.ToLower(mime) {
	case "application/x-truetype-font", "application/vnd.ms-opentype", "application/x-font-ttf",
		"application/x-font-opentype", "font/ttf", "font/otf", "font/collection":
		return true
	}
	return false
}

func usableFonts(dir string, fonts []fontAttachment) bool {
	found := false
	for _, font := range fonts {
		name := filepath.Join(dir, font.path())
		if validFont(name, font.size) {
			found = true
		} else if err := os.Remove(name); err != nil && !os.IsNotExist(err) {
			return false
		}
	}
	return found
}

func validFont(name string, size int) bool {
	st, err := os.Lstat(name)
	if err != nil || !st.Mode().IsRegular() || st.Size() != int64(size) {
		return false
	}
	f, err := os.Open(name)
	if err != nil {
		return false
	}
	defer f.Close()
	var sig [4]byte
	if _, err := io.ReadFull(f, sig[:]); err != nil {
		return false
	}
	switch string(sig[:]) {
	case "\x00\x01\x00\x00", "OTTO", "ttcf", "true":
		return true
	}
	return false
}

var fontPattern = regexp.MustCompile(`^face-[0-9]+\.ttf$`)

func cleanFonts(dir string) {
	files, err := os.ReadDir(dir)
	if err != nil {
		return
	}
	for _, file := range files {
		if file.Type().IsRegular() && fontPattern.MatchString(file.Name()) {
			os.Remove(filepath.Join(dir, file.Name()))
		}
	}
	os.Remove(dir)
}
