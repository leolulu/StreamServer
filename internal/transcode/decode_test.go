package transcode

import (
	"context"
	"errors"
	"fmt"
	"os"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"streamserver/internal/config"
	"streamserver/internal/share"
)

func TestDecodeSelection(t *testing.T) {
	p := testParams()
	for _, tc := range []struct {
		codec, format, fields, want string
	}{
		{"h264", "yuv420p", `"field_order":"progressive"`, "nv12"},
		{"hevc", "yuv420p", `"color_transfer":"bt709"`, "nv12"},
		{"hevc", "yuv420p10le", `"field_order":"unknown"`, "p010le"},
		{"hevc", "yuv420p10le", `"color_transfer":"smpte2084"`, ""},
		{"hevc", "yuv420p10le", `"color_transfer":"arib-std-b67"`, ""},
		{"h264", "yuv420p", `"color_range":"pc"`, ""},
		{"hevc", "yuv420p", `"field_order":"tt"`, ""},
		{"h264", "yuv420p10le", `"color_range":"tv"`, ""},
		{"hevc", "yuv422p10le", `"color_range":"tv"`, ""},
		{"av1", "yuv420p", `"color_range":"tv"`, ""},
		{"h264", "", `"color_range":"tv"`, ""},
	} {
		raw := fmt.Sprintf(`{"format":{"duration":"12"},"streams":[
			{"codec_type":"video","index":0,"disposition":{"attached_pic":1}},
			{"codec_type":"video","index":1,"width":1920,"height":1080,"codec_name":%q,"pix_fmt":%q,%s}]}`, tc.codec, tc.format, tc.fields)
		info, err := ParseProbe([]byte(raw))
		if err != nil {
			t.Fatal(err)
		}
		got := ""
		if info.decoder != nil {
			got = info.decoder.surface
		}
		if got != tc.want {
			t.Fatalf("%+v picked %q", tc, got)
		}
		for _, enc := range []string{"amf", "qsv", "nvenc", "software"} {
			m, err := NewMovie(share.File{Path: "test.mkv"}, info, p, enc)
			if err != nil {
				t.Fatal(err)
			}
			want := runtime.GOOS == "windows" && enc != "software" && tc.want != ""
			if (m.decoder != nil) != want || (want && m.decoder != info.decoder) {
				t.Fatalf("%+v %s: unexpected decoder", tc, enc)
			}
			// Decoder selection never changes the playlist or invalidates old chunks.
			sw := info
			sw.decoder = nil
			old, err := NewMovie(m.File, sw, p, enc)
			if err != nil || old.ID != m.ID {
				t.Fatal("decoder changed cache identity")
			}
		}
	}
	if d3d11For("hevc", "yuv420p10le", "", "tv", 3840, 2160) != nil {
		t.Fatal("4K P010 readback should stay off")
	}
}

func TestDecodeFilters(t *testing.T) {
	p := testParams()
	d := d3d11For("hevc", "yuv420p10le", "progressive", "tv", 1920, 1040)
	info := Info{Width: 1920, Height: 1040, Duration: 12, FPS: config.Rate{Num: 24, Den: 1}, preferred: -1, decoder: d}
	for _, tc := range []struct {
		height      int
		sub, filter string
	}{
		{720, "", "fps=fps=24/1:start_time=0,hwdownload,format=p010le,scale="},
		{0, "", "hwdownload,format=p010le,format=yuv420p10le,scale="},
		{1080, "", "hwdownload,format=p010le,format=yuv420p10le,scale="},
		{720, "text", "hwdownload,format=p010le,format=yuv420p10le,settb=AVTB,setpts=PTS+2.000000/TB,ass=window.ass"},
		{720, "bitmap", "[0:0]hwdownload,format=p010le,format=yuv420p10le,settb=AVTB"},
	} {
		p.Height = tc.height
		m, err := NewMovie(share.File{Path: "test.mkv"}, info, p, "amf")
		if err != nil {
			t.Fatal(err)
		}
		m.sub = Track{Index: 2, Render: tc.sub}
		args := strings.Join(m.command("amf", d, 1, 3, "%d.part"), " ")
		if !strings.Contains(args, "-hwaccel d3d11va -hwaccel_output_format d3d11 -ss 2.000000 -i") ||
			!strings.Contains(args, tc.filter) || strings.Count(args, "hwdownload") != 1 ||
			!strings.Contains(args, "flags=fast_bilinear,format=nv12") || !strings.Contains(args, "-c:v h264_amf") {
			t.Fatalf("unexpected pipeline for %+v: %s", tc, args)
		}
		soft := strings.Join(m.command("amf", nil, 1, 3, "%d.part"), " ")
		if strings.Contains(soft, "-hwaccel") || strings.Contains(soft, "hwdownload") || !strings.Contains(soft, "-c:v h264_amf") {
			t.Fatal(soft)
		}
	}
}

// Reuse the test executable as a deterministic segmenter, even without a GPU.
// The first run can fail after one published segment or before any output.
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == "-nostdin" && os.Getenv("STREAMSERVER_FAKE_FFMPEG") == "1" {
		os.Exit(fakeSegment())
	}
	os.Exit(m.Run())
}

func fakeSegment() int {
	arg := func(key string) string { return os.Args[slices.Index(os.Args, key)+1] }
	n, _ := strconv.Atoi(arg("-segment_start_number"))
	hw := slices.Contains(os.Args, "-hwaccel")
	if arg("-i") == "cancel.mkv" {
		time.Sleep(10 * time.Second)
		return 1
	}
	if arg("-i") == "fail-encoder.mkv" && arg("-c:v") == "h264_amf" {
		return 1
	}
	if hw && n != 1 {
		return 1
	}
	packet := make([]byte, 188)
	packet[0], packet[1] = 0x47, byte(n)
	name := strconv.Itoa(n) + ".part"
	if err := os.WriteFile(name, packet, 0600); err != nil {
		return 1
	}
	fmt.Printf("%s,0,2\n", name)
	if hw {
		return 1
	}
	return 0
}

func TestDecodeRetry(t *testing.T) {
	t.Setenv("STREAMSERVER_FAKE_FFMPEG", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	p := testParams()
	build := func(path string) *Movie {
		m, err := NewMovie(share.File{Path: path}, Info{Duration: 8, FPS: config.Rate{Num: 24, Den: 1}, preferred: -1}, p, "amf")
		if err != nil {
			t.Fatal(err)
		}
		m.decoder = d3d11For("h264", "yuv420p", "", "tv", 640, 360)
		return m
	}
	s := NewScheduler(t.Context(), makeCache(t, 1<<20), exe, "amf", false, 1)
	defer s.Close()
	get := func(m *Movie, n int) {
		t.Helper()
		data, err := s.Get(t.Context(), m, n)
		if err != nil || !ValidTS(data) || int(data[1]) != n {
			t.Fatalf("segment %d: %v", n, err)
		}
	}
	m := build("partial.mkv")
	get(m, 1)
	s.wg.Wait() // Let the adjacent reservation finish without a racing cache hit.
	r := s.Report()
	if r.Starts != 2 || r.Completed != 2 || r.Failures != 0 || len(r.Recent) < 2 || r.Recent[0].Encoder != "amf" ||
		r.Recent[0].Decoder != "software" || r.Recent[1].Decoder != "d3d11va" {
		t.Fatalf("did not resume from first unpublished segment: %+v", r)
	}
	get(m, 2)
	get(m, 3)
	if s.Snapshot().Starts != 3 {
		t.Fatal("repeated a known failed decode")
	}
	get(build("other.mkv"), 3)
	if s.Snapshot().Starts != 5 {
		t.Fatal("cooldown leaked to another file")
	}
	s.mu.Lock()
	m.decoder.retryAfter = time.Now().Add(-time.Second)
	s.mu.Unlock()
	get(m, 0)
	if s.Snapshot().Starts != 7 {
		t.Fatal("did not retry after cooldown")
	}
}

func TestDecodeThenEncodeFallback(t *testing.T) {
	t.Setenv("STREAMSERVER_FAKE_FFMPEG", "1")
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	s := NewScheduler(t.Context(), makeCache(t, 1<<20), exe, "amf", true, 1)
	defer s.Close()
	p := testParams()
	m, err := NewMovie(share.File{Path: "fail-encoder.mkv"}, Info{Duration: 8, FPS: config.Rate{Num: 24, Den: 1}, preferred: -1}, p, "amf")
	if err != nil {
		t.Fatal(err)
	}
	m.decoder = d3d11For("h264", "yuv420p", "", "tv", 640, 360)
	if _, err = s.Get(t.Context(), m, 3); err != nil {
		t.Fatal(err)
	}
	r := s.Report()
	if r.Starts != 3 || r.Failures != 0 || len(r.Recent) != 1 || r.Recent[0].Encoder != "software" || r.Recent[0].Decoder != "software" {
		t.Fatalf("unexpected fallback %+v", r)
	}
	m, err = NewMovie(share.File{Path: "cancel.mkv"}, Info{Duration: 8, FPS: config.Rate{Num: 24, Den: 1}, preferred: -1}, p, "amf")
	if err != nil {
		t.Fatal(err)
	}
	m.decoder = d3d11For("h264", "yuv420p", "", "tv", 640, 360)
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	result := make(chan error, 1)
	go func() { _, err := s.Get(ctx, m, 3); result <- err }()
	for end := time.Now().Add(3 * time.Second); s.Snapshot().Starts < 4; {
		if time.Now().After(end) {
			t.Fatal("cancel test did not start")
		}
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	if !errors.Is(<-result, context.Canceled) {
		t.Fatal("unexpected cancellation result")
	}
	s.wg.Wait()
	if !m.decoder.retryAfter.IsZero() || s.Snapshot().Starts != 4 || s.Snapshot().Failures != 0 {
		t.Fatal("cancelled seek caused a fallback or cooldown")
	}
}
