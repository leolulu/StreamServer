package transcode

import (
	"os"
	"path/filepath"
	"slices"
	"testing"

	"streamserver/internal/share"
)

func TestAttachmentBoundsAndCleanup(t *testing.T) {
	info, err := ParseProbe([]byte(`{"format":{"duration":"12"},"streams":[
      {"index":0,"codec_type":"video","codec_name":"h264"},
      {"index":1,"codec_type":"subtitle","codec_name":"ass"},
      {"index":2,"codec_type":"attachment","tags":{"filename":"../../bad.OTF"},"extradata_size":12},
      {"index":3,"codec_type":"attachment","tags":{"mimetype":"font/ttf"},"extradata_size":16},
      {"index":4,"codec_type":"attachment","codec_name":"ttf","extradata_size":33554433},
      {"index":5,"codec_type":"attachment","codec_name":"ttf","extradata_size":0},
      {"index":6,"codec_type":"attachment","tags":{"filename":"cover.jpg"},"extradata_size":88}
    ]}`))
	if err != nil || !slices.Equal(info.fonts, []fontAttachment{{2, 12}, {3, 16}}) {
		t.Fatalf("unexpected attachments %+v %v", info.fonts, err)
	}
	p := testParams()
	p.Subtitle = 1
	m, err := NewMovie(share.File{Path: "film.mkv"}, info, p, "software")
	if err != nil {
		t.Fatal(err)
	}
	info.fonts = nil
	plain, err := NewMovie(m.File, info, p, "software")
	if err != nil || plain.ID == m.ID || len(m.fonts) != 2 {
		t.Fatal("missing font cache partition")
	}
	dir := t.TempDir()
	folder := filepath.Join(dir, "fonts")
	if err := os.Mkdir(folder, 0700); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string]string{"face-2.ttf": "OTTOabcdefgh", "face-3.ttf": "INVALIDabcdefghi", "mine.ttf": "unrelated"} {
		if err := os.WriteFile(filepath.Join(folder, name), []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if !usableFonts(dir, m.fonts) {
		t.Fatal("no usable font")
	}
	if _, err := os.Stat(filepath.Join(folder, "face-3.ttf")); !os.IsNotExist(err) {
		t.Error("invalid font left for libass")
	}
	cleanParts(dir)
	left, err := os.ReadDir(folder)
	if err != nil || len(left) != 1 || left[0].Name() != "mine.ttf" {
		t.Fatal("unexpected cleanup", left, err)
	}
}
