package config

import (
	"net/url"
	"path/filepath"
	"testing"
)

func TestParameters(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "distribution", "config.toml"))
	if err != nil {
		t.Fatal(err)
	}
	for query, want := range map[string]string{"": "default", "audio=default": "default", "audio=none": "none", "audio=2": "2"} {
		q, _ := url.ParseQuery(query)
		p, _, err := c.ParseLink(q)
		if err != nil || p.Audio != want || p.AudioBitrate != 128000 {
			t.Errorf("query %q: %+v, %v", query, p, err)
		}
	}
	q, _ := url.ParseQuery("bitrate=1.25M&resolution=396p&fps=24000/1001&audio=3&audio_bitrate=96k")
	p, err := c.Params(q)
	if err != nil || p.Bitrate != 1250000 || p.Height != 396 || p.FPS != (Rate{24000, 1001}) || p.Audio != "3" || p.AudioBitrate != 96000 {
		t.Fatalf("%+v: %v", p, err)
	}
	p, err = c.Params(url.Values{"resolution": {"1280x720"}})
	if err != nil || p.Width != 1280 || p.Height != 720 {
		t.Fatal("invalid scaling box")
	}
	for _, s := range []string{"fps=0", "fps=123", "fps=1/0", "audio=0", "audio=2.0", "resolution=401p", "resolution=0", "resolution=1x480", "resolution=1280x481", "bitrate=-1", "bitrate=30x", "bitrate=", "audio_bitrate=1M", "fps=2&fps=5", "other=1"} {
		q, _ := url.ParseQuery(s)
		if _, err := c.Params(q); err == nil {
			t.Errorf("accepted %s", s)
		}
	}
}
