//go:build integration

package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"streamserver/internal/process"
	"streamserver/internal/transcode"
)

// Treat the module root as the executable directory, with the same PATH fallback.
func testTools(t *testing.T) (ffmpeg, ffprobe string) {
	t.Helper()
	root, err := filepath.Abs(filepath.Join("..", ".."))
	if err != nil {
		t.Fatal(err)
	}
	ffmpeg, ffprobe, err = mediaTools(root)
	if err != nil {
		t.Fatal(err)
	}
	return ffmpeg, ffprobe
}

// Exercise the actual HTTP pipeline with generated media. No personal files
// or network services are needed.
func TestTranscode(t *testing.T) {
	cfg := testConfig(t)
	dir := cfg.Shares["影片"]
	ff, fp := testTools(t)
	run := func(input []byte, args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, ff, append([]string{"-nostdin", "-v", "error"}, args...)...)
		cmd.Stdin = bytes.NewReader(input)
		var log bytes.Buffer
		cmd.Stderr = &log
		process.HideConsole(cmd)
		data, err := cmd.Output()
		if err != nil {
			t.Fatalf("ffmpeg %v: %s", err, log.String())
		}
		return data
	}
	mkv := filepath.Join(dir, "两轨.mkv")
	mp4 := filepath.Join(dir, "silent.mp4")
	run(nil, "-f", "lavfi", "-i", "testsrc2=size=320x240:rate=25", "-f", "lavfi", "-i", "sine=frequency=440", "-f", "lavfi", "-i", "sine=frequency=880", "-map", "0:v", "-map", "1:a", "-map", "2:a", "-disposition:a:0", "0", "-disposition:a:1", "default", "-t", "8.16", "-c:v", "libx264", "-g", "25", "-preset", "ultrafast", "-c:a", "pcm_s16le", mkv)
	run(nil, "-i", mkv, "-map", "0:v", "-c:v", "copy", mp4)
	cache := makeCache(t, 8<<20)
	encoder := os.Getenv("STREAMSERVER_TEST_ENCODER")
	if encoder == "" {
		encoder = "software"
	}
	jobs := transcode.NewScheduler(t.Context(), cache, ff, encoder, false, 2)
	defer jobs.Close()
	srv := httptest.NewServer(newServer(cfg, jobs, newProbeCache(t.Context(), fp)))
	defer srv.Close()
	base := srv.URL + "/影片/"
	client := &http.Client{Timeout: 25 * time.Second}
	get := func(u string) []byte {
		t.Helper()
		r, err := client.Get(u)
		if err != nil {
			t.Fatal(err)
		}
		defer r.Body.Close()
		body, err := io.ReadAll(r.Body)
		if err != nil || r.StatusCode != 200 {
			t.Fatalf("HTTP %d %s %v", r.StatusCode, body, err)
		}
		return body
	}
	list := func(name string) []string {
		t.Helper()
		var urls []string
		for _, line := range strings.Split(string(get(base+name)), "\n") {
			if strings.HasSuffix(line, ".ts") {
				urls = append(urls, base+line)
			}
		}
		if len(urls) != 4 {
			t.Fatalf("expected a merged short tail, got %d segments", len(urls))
		}
		return urls
	}
	manifest := list("两轨.mkv?resolution=180p&fps=25&bitrate=320k")
	if jobs.Snapshot().Starts != 0 {
		t.Fatal("eager transcode")
	}
	last := get(manifest[3])
	if !transcode.ValidTS(last) {
		t.Fatal("bad TS")
	}
	checkMuxedSegment(t, fp, last, 6)
	if jobs.Snapshot().Completed != 1 {
		t.Fatal("seek generated other positions")
	}
	// Check actual pitch after transcoding, including automatic default selection.
	checkTone := func(data []byte, freq int) {
		t.Helper()
		pcm := run(data, "-i", "pipe:0", "-map", "0:a:0", "-ar", "16000", "-ac", "1", "-f", "s16le", "pipe:1")
		if len(pcm) < 48000 {
			t.Fatalf("short audio: %d", len(pcm))
		}
		zeroCross := 0
		for i := 8002; i < 40000; i += 2 {
			if int16(binary.LittleEndian.Uint16(pcm[i-2:])) <= 0 && int16(binary.LittleEndian.Uint16(pcm[i:])) > 0 {
				zeroCross++
			}
		}
		if zeroCross < freq-5 || zeroCross > freq+5 {
			t.Errorf("measured %d Hz, want %d", zeroCross, freq)
		}
	}
	checkTone(last, 880)
	if !bytes.Equal(last, get(manifest[3])) || jobs.Snapshot().Hits < 1 {
		t.Error("no cache hit")
	}
	first := get(list("两轨.mkv.m3u8?audio=1&audio_bitrate=96k")[1])
	checkMuxedSegment(t, fp, first, 2)
	checkTone(first, 440)
	run(nil, "-i", mkv, "-map", "0", "-c", "copy", "-disposition:a:0", "default", "-disposition:a:1", "default", filepath.Join(dir, "双默认.mkv"))
	checkTone(get(list("双默认.mkv.m3u8?audio=default")[1]), 440)
	for _, name := range []string{"两轨.mkv.m3u8?audio=none", "silent.mp4.m3u8"} {
		u, err := url.Parse(name)
		if err != nil {
			t.Fatal(err)
		}
		q := u.Query()
		q.Set("fps", "12")
		q.Set("resolution", "192x192")
		u.RawQuery = q.Encode()
		ts := get(list(u.String())[3])
		filename := filepath.Join(dir, "out.ts")
		if err := os.WriteFile(filename, ts, 0600); err != nil {
			t.Fatal(err)
		}
		info, err := transcode.ReadProbe(t.Context(), fp, filename)
		if err != nil || len(info.AudioTracks) != 0 || info.FPS.Value() != 12 || info.Duration < 2.1 {
			t.Errorf("invalid output %s: %+v %v", name, info, err)
		}
		// Ensure the result is decoded and scaled even from compatible MP4.
		raw := run(ts, "-i", "pipe:0", "-frames:v", "1", "-pix_fmt", "rgb24", "-f", "rawvideo", "pipe:1")
		if want := 192 * 144 * 3; len(raw) != want {
			t.Errorf("scaled frame %s: %d, want %d", name, len(raw), want)
		}
	}
	// A cue spans the segment boundary at 66s. Seek directly into it with
	// different subtitle formats and verify decoded pixels, not only URLs.
	srt := filepath.Join(dir, "cue.srt")
	if err := os.WriteFile(srt, []byte("1\n00:01:05,000 --> 00:01:07,000\nVisible subtitle\n\n"), 0600); err != nil {
		t.Fatal(err)
	}
	font, err := base64.StdEncoding.DecodeString(testFont)
	if err != nil {
		t.Fatal(err)
	}
	const vtt = "其他 + #1 & 20%.vtt"
	for name, content := range map[string][]byte{"face.ttf": font, "字幕测试.zh.ass": []byte(testASS), vtt: []byte("WEBVTT\n\n00:01:05.000 --> 00:01:07.000\nVisible subtitle\n\n")} {
		if err := os.WriteFile(filepath.Join(dir, name), content, 0600); err != nil {
			t.Fatal(err)
		}
	}
	run(nil, "-f", "lavfi", "-i", "color=black:size=320x240:rate=24:duration=72", "-i", srt, "-i", filepath.Join(dir, "字幕测试.zh.ass"),
		"-map", "0:v", "-map", "1:s", "-map", "1:s", "-map", "2:s", "-c:v", "libx264", "-g", "24", "-preset", "ultrafast",
		"-c:s:0", "srt", "-c:s:1", "ass", "-c:s:2", "copy", "-attach", filepath.Join(dir, "face.ttf"), "-metadata:s:t", "mimetype=font/ttf", "-metadata:s:t", "filename=../escaped.ttf", filepath.Join(dir, "字幕测试.mkv"))
	for _, sub := range []string{"", "?subtitle=1", "?subtitle=2", "?subtitle=3", "?subtitle=file:cue.srt", "?subtitle=file:字幕测试.zh.ass", "?subtitle=file:" + url.QueryEscape(vtt)} {
		body := get(base + "字幕测试.mkv.m3u8" + sub)
		var target string
		for _, line := range strings.Split(string(body), "\n") {
			if strings.HasSuffix(line, "/33.ts") {
				target = base + line
			}
		}
		if target == "" {
			t.Fatal("missing seek target")
		}
		part := get(target)
		for _, pos := range []string{"0.1", "0.8", "1.6"} {
			frame := run(part, "-i", "pipe:0", "-ss", pos, "-frames:v", "1", "-pix_fmt", "gray", "-f", "rawvideo", "pipe:1")
			if len(frame) != 320*240 {
				t.Fatal("missing frame")
			}
			white, x := 0, 0
			for i, pixel := range frame {
				if pixel > 120 {
					white++
					x += i % 320
				}
			}
			if (white > 10) != (sub != "" && pos != "1.6") {
				t.Errorf("subtitle mismatch %q +%s: %d bright pixels", sub, pos, white)
			}
			if (sub == "?subtitle=3" || strings.HasSuffix(sub, ".ass")) && pos != "1.6" {
				if white < 6000 || (pos == "0.1" && x/white > 190) || (pos == "0.8" && x/white < 210) {
					t.Errorf("font or move effect missing %q +%s: %d pixels, x=%d", sub, pos, white, x/max(1, white))
				}
			}
		}
	}
	for end := time.Now().Add(8 * time.Second); jobs.Snapshot().Workers != 0 || jobs.Snapshot().Pending != 0; {
		if time.Now().After(end) {
			t.Fatal("orphaned encoder")
		}
		time.Sleep(20 * time.Millisecond)
	}
	if jobs.Snapshot().Failures != 0 {
		t.Fatalf("encoding errors: %+v", jobs.Snapshot())
	}
}

// A synthetic TrueType fixture with a single solid rectangular A. A system
// fallback font cannot produce the expected area even if the text is visible.
const testFont = "AAEAAAAKAIAAAwAgT1MvMlpdUFEAAACsAAAATmNtYXAADAB0AAAA/AAAACxnbHlmBCIIDAAAASgAAAAkaGVhZGKaRAUAAAFM" +
	"AAAANmhoZWEGpgOHAAABhAAAACRobXR4B9AAAAAAAagAAAAIbG9jYQASAAAAAAGwAAAABm1heHAABAAFAAABuAAAACBuYW1l" +
	"DjsliwAAAdgAAADWcG9zdP+fADIAAAKwAAAAIAAAA+gBkAAFAAACigJYAAAASwKKAlgAAAFeADIA+gAAAAAAAAAAAAAAAAAA" +
	"AAEAAAAAAAAAAAAAAABERU1PAEAAQQBBAyD/OAAAAyAAyAAAAAAAAQADAAEAAAAMAAQAIAAAAAQABAABAAAAQf//AAAAQf//" +
	"/8AAAQAAAAAAAQAAAAADhAMgAAMAAAEBAQEAAAAAA4QAAAAAAyAAAPzgAAAAAQAAAAEAAOqBD5lfDzz1AAMD6AAAAAAAAAAA" +
	"AAAAAAAAAAAAAAAAA4QDIAAAAAgAAgAAAAAAAAABAAADIP84AAAD6AAAAGQDhAABAAAAAAAAAAAAAAAAAAAAAgPoAAAD6AAA" +
	"AAAAAAASAAAAAQAAAAIABAABAAAAAAABAAAAAAAAAAAAAAAAAAAAAAAAAAYATgADAAEECQABABQAAAADAAEECQACAA4AFAAD" +
	"AAEECQADACQAIgADAAEECQAEABQARgADAAEECQAFABoAWgADAAEECQAGABQAdABPAG4AbAB5AEkAbgBGAGkAbABtAFIAZQBn" +
	"AHUAbABhAHIATwBuAGwAeQBJAG4ARgBpAGwAbQAgAFIAZQBnAHUAbABhAHIATwBuAGwAeQBJAG4ARgBpAGwAbQBWAGUAcgBz" +
	"AGkAbwBuACAAMQAuADAAMAAwAE8AbgBsAHkASQBuAEYAaQBsAG0AAAADAAAAAAAA/5wAMgAAAAAAAAAAAAAAAAAAAAAAAAAA"

const testASS = `[Script Info]
ScriptType: v4.00+
PlayResX: 320
PlayResY: 240

[V4+ Styles]
Format: Name, Fontname, Fontsize, PrimaryColour, SecondaryColour, OutlineColour, BackColour, Bold, Italic, Underline, StrikeOut, ScaleX, ScaleY, Spacing, Angle, BorderStyle, Outline, Shadow, Alignment, MarginL, MarginR, MarginV, Encoding
Style: Default,OnlyInFilm,100,&H00FFFFFF,&H000000FF,&H00000000,&H00000000,0,0,0,0,100,100,0,0,1,0,0,5,10,10,10,1

[Events]
Format: Layer, Start, End, Style, Name, MarginL, MarginR, MarginV, Effect, Text
Dialogue: 0,0:01:05.00,0:01:07.00,Default,,0,0,0,,{\move(80,120,240,120,0,2000)}A
`

// Inspect real, independently requested ~2-second segments. The muxer should
// aggregate AAC frames without adding its buffering delay to the media clock.
func checkMuxedSegment(t *testing.T, probe string, data []byte, start float64) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, probe, "-v", "error", "-show_entries", "stream=codec_type,id,start_time", "-of", "json", "pipe:0")
	process.HideConsole(cmd)
	cmd.Stdin = bytes.NewReader(data)
	raw, err := cmd.Output()
	if err != nil {
		t.Fatal(err)
	}
	var info struct {
		Streams []struct {
			Kind  string `json:"codec_type"`
			ID    string `json:"id"`
			Start string `json:"start_time"`
		}
	}
	if err := json.Unmarshal(raw, &info); err != nil {
		t.Fatal(err)
	}
	pids := map[string]int{}
	for _, stream := range info.Streams {
		pid, err := strconv.ParseInt(stream.ID, 0, 32)
		if err != nil {
			t.Fatal(err)
		}
		pids[stream.Kind] = int(pid)
		pts, err := strconv.ParseFloat(stream.Start, 64)
		// AAC at 48 kHz starts on a 1024-sample boundary.
		if err != nil || math.Abs(pts-start) > 0.022 {
			t.Fatalf("%s starts at %s, expected %.3f", stream.Kind, stream.Start, start)
		}
	}
	if pids["video"] == 0 || pids["audio"] == 0 {
		t.Fatalf("missing audio/video in standalone TS: %s", raw)
	}
	starts := map[int]int{}
	for len(data) >= 188 {
		if data[1]&0x40 != 0 { // payload_unit_start_indicator
			starts[int(binary.BigEndian.Uint16(data[1:3])&0x1fff)]++
		}
		data = data[188:]
	}
	// Check PAT and SDT repetition and PES starts. Unbatched AAC produces
	// roughly 94 starts per two seconds with this fixture.
	if pat, sdt, audio := starts[0], starts[0x11], starts[pids["audio"]]; pat < 1 || pat > 7 || sdt < 1 || sdt > 2 || audio < 1 || audio > 30 {
		t.Fatalf("unexpected TS overhead: PAT=%d SDT=%d audio PES=%d", pat, sdt, audio)
	}
}
