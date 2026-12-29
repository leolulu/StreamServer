package transcode

import (
	"math"
	"strconv"
	"strings"
	"testing"

	"streamserver/internal/config"
	"streamserver/internal/share"
)

func testParams() config.Params {
	return config.Params{Bitrate: 3000000, Height: 720, Audio: "default", AudioBitrate: 128000}
}

func TestTimelineAndAudio(t *testing.T) {
	info, err := ParseProbe([]byte(`{"format":{"duration":"11840.736"},"streams":[{"index":0,"codec_type":"video","disposition":{"attached_pic":1}},{"index":1,"codec_type":"audio"},{"index":2,"codec_type":"video","avg_frame_rate":"24000/1001"},{"index":3,"codec_type":"audio","disposition":{"default":1}}]}`))
	if err != nil {
		t.Fatal(err)
	}
	p := testParams()
	m, err := NewMovie(share.File{Path: "a"}, info, p, "software")
	if err != nil || m.audio != 3 || m.video != 2 || m.frames != 48 || m.Count != 5915 || math.Abs(m.at(3596)-7199.192) > 1e-6 {
		t.Fatalf("%+v %v", m, err)
	}
	manifest := string(m.Playlist())
	if !strings.HasPrefix(manifest, "#EXTM3U\n") || !strings.HasSuffix(manifest, "#EXT-X-ENDLIST\n") {
		t.Fatal("invalid VOD")
	}
	total := 0.0
	count := 0
	for _, line := range strings.Split(manifest, "\n") {
		if strings.HasPrefix(line, "#EXTINF:") {
			d, err := strconv.ParseFloat(strings.TrimSuffix(strings.TrimPrefix(line, "#EXTINF:"), ","), 64)
			if err != nil || d <= 0 {
				t.Fatalf("invalid duration %q", line)
			}
			total += d
			count++
			if math.Abs(total-m.at(count)) > 1e-6 {
				t.Fatalf("drift at %d", count)
			}
		}
	}
	if count != m.Count || math.Abs(total-info.Duration) > 1e-6 {
		t.Fatalf("count=%d duration=%v", count, total)
	}
	p.Audio = "1"
	alt, err := NewMovie(m.File, info, p, "software")
	if err != nil || alt.audio != 1 || alt.ID == m.ID {
		t.Fatal("track selection or isolation")
	}
	p.Audio = "none"
	silent, _ := NewMovie(m.File, info, p, "software")
	if silent.audio != -1 || silent.ID == alt.ID {
		t.Fatal("audio=none")
	}
	p.Audio = "3"
	if _, err = NewMovie(m.File, info, p, "software"); err == nil {
		t.Fatal("accepted absent track")
	}
}

func TestDefaultAudioSelection(t *testing.T) {
	const first = `{"index":1,"codec_type":"audio"}`
	const second = `{"index":2,"codec_type":"audio","disposition":{"default":1}}`
	const third = `{"index":3,"codec_type":"audio","disposition":{"default":1}}`
	for _, tc := range []struct {
		name   string
		tracks []string
		want   int
	}{
		{"no audio", nil, -1},
		{"no default", []string{first, `{"index":2,"codec_type":"audio"}`}, 1},
		{"multiple defaults", []string{first, second, third}, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			streams := append([]string{`{"index":0,"codec_type":"video"}`}, tc.tracks...)
			info, err := ParseProbe([]byte(`{"format":{"duration":"10"},"streams":[` + strings.Join(streams, ",") + `]}`))
			if err != nil {
				t.Fatal(err)
			}
			m, err := NewMovie(share.File{}, info, testParams(), "software")
			if err != nil {
				t.Fatal(err)
			}
			if m.audio != tc.want {
				t.Errorf("selected audio stream %d, want %d", m.audio, tc.want)
			}
		})
	}
}

func TestSidecarFormat(t *testing.T) {
	var m Movie
	m.UseSidecar(share.File{Path: "另一版 + #1 & 20%.VTT"}, Info{})
	if m.sub.Render != "text" || m.sub.Codec != "webvtt" {
		t.Fatal(m.sub)
	}
}
