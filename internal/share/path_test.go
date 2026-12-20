package share

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReadOnlyShare(t *testing.T) {
	root := t.TempDir()
	shares := map[string]string{"影片": root}
	for _, file := range []string{"片 名 #1.MkV", "test.txt"} {
		if err := os.WriteFile(filepath.Join(root, file), []byte("source"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := Lookup(shares, "影片/片 名 #1.MkV"); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"影片/../片 名 #1.MkV", "影片/./片 名 #1.MkV", "影片//片 名 #1.MkV", "影片/test.txt", "影片/test.txt:foo.mkv", "影片/c:/test.mkv", "影片/..\\test.mkv", "别的/片 名 #1.MkV"} {
		if _, err := Lookup(shares, name); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	other := filepath.Join(t.TempDir(), "other.mkv")
	if err := os.WriteFile(other, []byte("other"), 0600); err != nil {
		t.Fatal(err)
	}
	if os.Symlink(other, filepath.Join(root, "link.mkv")) == nil {
		if _, err := Lookup(shares, "影片/link.mkv"); err == nil {
			t.Error("link escaped share")
		}
	}
}
