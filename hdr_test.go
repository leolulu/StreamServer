package main

import (
	"strings"
	"testing"
)

func TestHDRDetection(t *testing.T) {
	p, _ := testConfig(t).parse(nil)
	ids := map[string]string{}
	for _, tt := range []struct{ transfer, want string }{
		{"", ""}, {"unknown", ""}, {"bt709", ""}, {"bt2020-10", ""},
		{"smpte2084", "PQ"}, {"arib-std-b67", "HLG"},
	} {
		raw := `{"format":{"duration":"5"},"streams":[
		{"codec_type":"video","index":0,"disposition":{"attached_pic":1},"color_transfer":"smpte2084"},
		{"codec_type":"video","index":1,"pix_fmt":"yuv420p10le","color_primaries":"bt2020","color_transfer":"` + tt.transfer + `"}]}`
		info, err := parseProbe([]byte(raw))
		if err != nil || info.hdr.name != tt.want {
			t.Fatalf("transfer %q: %q (%v)", tt.transfer, info.hdr.name, err)
		}
		m, err := newMovie(source{path: "movie.mkv"}, info, p, "software")
		if err != nil {
			t.Fatal(err)
		}
		ids[tt.want] = m.id
		args := strings.Join(m.command("software", nil, 0, 1, "%d.part"), " ")
		if strings.Contains(args, "tonemap=") != (tt.want != "") {
			t.Fatalf("unexpected filter for %q", tt.transfer)
		}
	}
	if ids[""] == ids["PQ"] || ids[""] == ids["HLG"] || ids["PQ"] == ids["HLG"] {
		t.Fatal("different color conversions share a cache key")
	}
}
