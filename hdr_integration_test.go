//go:build integration

package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestToneMap(t *testing.T) {
	cfg := testConfig(t)
	dir := cfg.Shares["影片"]
	encoder := os.Getenv("STREAMSERVER_TEST_ENCODER")
	if encoder == "" {
		encoder = "software"
	}
	ff, err := exec.LookPath("./ffmpeg")
	if err != nil {
		t.Fatal(err)
	}
	fp, err := exec.LookPath("./ffprobe")
	if err != nil {
		t.Fatal(err)
	}
	ff, _ = filepath.Abs(ff)
	fp, _ = filepath.Abs(fp)
	run := func(exe string, input []byte, args ...string) []byte {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, append([]string{"-v", "error"}, args...)...)
		hideConsole(cmd)
		cmd.Stdin = bytes.NewReader(input)
		var log bytes.Buffer
		cmd.Stderr = &log
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("%v: %s", err, log.String())
		}
		return out
	}
	jobs := newScheduler(t.Context(), makeCache(t, 8<<20), ff, encoder, false, 1)
	defer jobs.close()
	s := newServer(cfg, jobs, fp)
	srt := filepath.Join(dir, "cue.srt")
	if err := os.WriteFile(srt, []byte("1\n00:00:03,000 --> 00:00:05,000\nHDR caption\n\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct{ name, transfer string }{
		{"PQ", "smpte2084"}, {"HLG", "arib-std-b67"},
	} {
		file := c.name + ".mkv"
		// Five known gray patches. Only PQ carries complete BT.2020 tags.
		source := "nullsrc=size=320x200:rate=24:duration=7,format=yuv420p10le,geq=lum='if(lt(X,64),64,if(lt(X,128),330,if(lt(X,192),510,if(lt(X,256),720,940))))':cb=512:cr=512"
		args := []string{"-f", "lavfi", "-i", source, "-i", srt, "-map", "0:v", "-map", "1:s", "-c:v", "libx265", "-preset", "ultrafast", "-color_trc", c.transfer, "-color_range", "tv", "-c:s", "srt"}
		tags := "setparams=color_trc=" + c.transfer + ":range=limited"
		x265 := "pools=2:frame-threads=1:log-level=error:keyint=24:transfer=" + c.transfer
		if c.name == "PQ" {
			tags += ":color_primaries=bt2020:colorspace=bt2020nc"
			args = append(args, "-colorspace", "bt2020nc", "-color_primaries", "bt2020")
			x265 += ":colorprim=bt2020:colormatrix=bt2020nc:max-cll=1000,400:master-display=G(13250,34500)B(7500,3000)R(34000,16000)WP(15635,16450)L(10000000,1)"
		}
		run(ff, nil, append(args, "-vf", tags, "-x265-params", x265, filepath.Join(dir, file))...)
		path := "/影片/" + file
		meta := shareRequest(t, s, "/_ui/media?path=影片/"+file, 200)
		if !strings.Contains(meta, `"hdr":"`+c.name+`"`) {
			t.Fatal(meta)
		}
		var plain []byte
		for _, sub := range []string{"", "&subtitle=1"} {
			list := shareRequest(t, s, path+".m3u8?resolution=256x160&bitrate=500k"+sub, 200)
			var url string
			for _, line := range strings.Split(list, "\n") {
				if strings.HasSuffix(line, "/2.ts") {
					url = "/影片/" + line
				}
			}
			if url == "" {
				t.Fatal("seek segment not found")
			}
			ts := []byte(shareRequest(t, s, url, 200))
			probe := run(fp, ts, "-show_entries", "stream=color_transfer,color_space,color_primaries,color_range,pix_fmt:frame_side_data=side_data_type", "-of", "json", "pipe:0")
			var data struct{ Streams []map[string]string }
			if err := json.Unmarshal(probe, &data); err != nil || len(data.Streams) != 1 {
				t.Fatalf("invalid output: %s", probe)
			}
			v := data.Streams[0]
			if v["color_transfer"] != "bt709" || v["color_primaries"] != "bt709" || v["color_space"] != "bt709" || v["color_range"] != "tv" || v["pix_fmt"] != "yuv420p" || bytes.Contains(probe, []byte("Mastering display")) || bytes.Contains(probe, []byte("Content light")) {
				t.Fatalf("%s invalid SDR tags: %+v", c.name, v)
			}
			frame := run(ff, ts, "-i", "pipe:0", "-frames:v", "1", "-pix_fmt", "yuv420p", "-f", "rawvideo", "pipe:1")
			if len(frame) != 256*160*3/2 {
				t.Fatalf("unexpected frame size %d", len(frame))
			}
			row := frame[40*256:]
			y := []byte{row[25], row[76], row[128], row[179], row[230]}
			t.Logf("%s %s Y levels %v", encoder, c.name, y)
			if y[0] > 26 || y[1] < 80 || y[2] < 145 || y[2] > 198 || y[3] < 200 || y[4] < 220 || y[4] <= y[3] {
				t.Fatalf("invalid or unconverted gray patches: %v", y)
			}
			if sub == "" {
				plain = frame
				continue
			}
			changed := 0
			for j := 256 * 120; j < 256*160; j++ {
				d := int(frame[j]) - int(plain[j])
				if d < -35 || d > 35 {
					changed++
				}
			}
			if changed < 15 {
				t.Fatalf("%s subtitle did not appear after HDR conversion", c.name)
			}
		}
	}
}
