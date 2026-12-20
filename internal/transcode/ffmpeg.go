package transcode

import (
	"context"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"time"

	"streamserver/internal/process"
	"streamserver/internal/share"
)

// Shared by all playlists for one probed source. A failing file must not
// disable acceleration for other sources, or be retried on every seek.
type d3d11Decoder struct {
	surface, planar string
	retryAfter      time.Time // guarded by scheduler.mu
}

func d3d11For(codec, format, fieldOrder, colorRange string, width, height int) *d3d11Decoder {
	if width <= 0 || height <= 0 || colorRange == "pc" {
		return nil
	}
	if fieldOrder != "" && fieldOrder != "unknown" && fieldOrder != "progressive" {
		return nil
	}
	switch {
	case (codec == "h264" || codec == "hevc") && format == "yuv420p":
		return &d3d11Decoder{surface: "nv12", planar: "yuv420p"}
	case codec == "hevc" && format == "yuv420p10le":
		// Even without tone mapping, downloading full 4K P010 frames
		// cost more time and memory than software decoding in our tests.
		if int64(width)*int64(height) >= 3840*2160 {
			return nil
		}
		return &d3d11Decoder{surface: "p010le", planar: "yuv420p10le"}
	}
	return nil
}

func videoOptions(encoder string, rate, frames int) []string {
	var args []string
	target := rate
	switch encoder {
	case "amf":
		// On the tested Radeon, short GOPs overshot the requested average
		// by 6–13% even with HRD. Leave room for I-frames in the AMF target.
		target = rate * 88 / 100
		args = []string{"-c:v", "h264_amf", "-quality", "speed", "-rc", "vbr_peak", "-enforce_hrd", "1", "-filler_data", "0"}
	case "nvenc":
		args = []string{"-c:v", "h264_nvenc", "-preset", "p3", "-rc", "vbr", "-forced-idr", "1"}
	case "qsv":
		args = []string{"-c:v", "h264_qsv", "-preset", "veryfast", "-look_ahead", "0", "-forced_idr", "1"}
	default:
		args = []string{"-c:v", "libx264", "-preset", "veryfast", "-tune", "zerolatency", "-sc_threshold", "0", "-threads", "3"}
	}
	return append(args, "-b:v", strconv.Itoa(target), "-maxrate", strconv.Itoa(rate), "-bufsize", strconv.Itoa(rate),
		"-bf", "0", "-g", strconv.Itoa(frames), "-force_key_frames", fmt.Sprintf("expr:gte(n,n_forced*%d)", frames))
}

func pixelFormat(encoder string) string {
	if encoder == "software" {
		return "yuv420p"
	}
	return "nv12"
}

// DetectEncoder verifies the requested encoder or selects the first working one.
func DetectEncoder(ctx context.Context, binary, pref string) (string, error) {
	encoders := []string{"qsv", "nvenc", "amf", "software"}
	for _, encoder := range encoders {
		if pref != "auto" && pref != encoder {
			continue
		}
		args := []string{"-nostdin", "-v", "error", "-f", "lavfi", "-i", "color=size=640x360:rate=24", "-frames:v", "4", "-pix_fmt", pixelFormat(encoder)}
		args = append(args, videoOptions(encoder, 1500000, 48)...)
		args = append(args, "-f", "null", "-")
		short, cancel := context.WithTimeout(ctx, 8*time.Second)
		cmd := exec.CommandContext(short, binary, args...)
		process.HideConsole(cmd)
		err := cmd.Run()
		cancel()
		if err == nil {
			return encoder, nil
		}
	}
	return "", fmt.Errorf("没有可用的 H.264 编码器 (%s)，请检查 FFmpeg 或设为 software", pref)
}

// Keep the filter input independent of the source path. The subtitles filter
// on an entire MKV would read its packets to EOF each time a viewer seeks.
func (m *Movie) subtitleStart(first int) float64 {
	return math.Max(0, m.at(first)-60)
}

func (m *Movie) prepareText(ctx context.Context, binary, dir string, first, end int) error {
	from := m.subtitleStart(first)
	codec := "ass"
	if m.sub.Codec == "ass" || m.sub.Codec == "ssa" {
		codec = "copy"
	}
	// -t belongs on the output. Keeping it before -i may leave sparse
	// subtitle streams unbounded even when the video input is seekable.
	extract := func(fonts []fontAttachment) ([]byte, error) {
		args := []string{"-nostdin", "-v", "error", "-y", "-protocol_whitelist", "file"}
		for _, f := range fonts {
			args = append(args, "-dump_attachment:"+strconv.Itoa(f.index), f.path())
		}
		if m.External.Path == "" {
			args = append(args, "-ss", seconds(from), "-i", m.Path, "-map", fmt.Sprintf("0:%d", m.sub.Index))
		} else {
			stream := "0:s:0"
			if len(fonts) != 0 {
				// Read attachments from the movie only. The second input
				// supplies the dialogue and has its own protocol whitelist.
				args = append(args, "-i", m.Path, "-protocol_whitelist", "file")
				stream = "1:s:0"
			}
			args = append(args, "-ss", seconds(from), "-f", share.SubtitleFormat(m.External.Path), "-i", m.External.Path, "-map", stream)
		}
		args = append(args, "-t", seconds(m.at(end)-from+1), "-c:s", codec, "-f", "ass", "window.ass")
		cmd := exec.CommandContext(ctx, binary, args...)
		process.HideConsole(cmd)
		cmd.Dir = dir
		return cmd.CombinedOutput()
	}
	if len(m.fonts) != 0 && os.Mkdir(filepath.Join(dir, "fonts"), 0700) != nil {
		m.fonts = nil
	}
	output, err := extract(m.fonts)
	if len(m.fonts) != 0 {
		if err != nil && ctx.Err() == nil {
			// Optional attachments must not prevent subtitle playback.
			m.fonts = nil
			output, err = extract(nil)
		} else if !usableFonts(dir, m.fonts) {
			m.fonts = nil
		}
	}
	if err != nil {
		return fmt.Errorf("无法提取选中的字幕: %w %.400s", err, output)
	}
	// A window without dialogue is a valid segment.
	st, err := os.Stat(filepath.Join(dir, "window.ass"))
	if err != nil {
		return err
	}
	if st.Size() == 0 {
		return os.Remove(filepath.Join(dir, "window.ass"))
	}
	return nil
}

// Each file gets the global TS timeline while the segment muxer uses relative
// splitting times. It reports completed files on stdout as soon as they close.
func (m *Movie) command(encoder string, decoder *d3d11Decoder, first, end int, pattern string) []string {
	start := m.at(first)
	w, h := "iw", "ih"
	if m.Width != 0 {
		w = fmt.Sprintf("min(iw,%d)", m.Width)
	}
	if m.Height != 0 {
		h = fmt.Sprintf("min(ih,%d)", m.Height)
	}
	fps := fmt.Sprintf("fps=fps=%s:start_time=0,", m.FPS)
	resize := fmt.Sprintf("scale=w='%s':h='%s':force_original_aspect_ratio=decrease:force_divisible_by=2:flags=fast_bilinear,", w, h)
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "error", "-y", "-protocol_whitelist", "file",
		"-threads", "3", "-filter_threads", "2"}
	beforeSub := ""
	if decoder != nil {
		args = append(args, "-hwaccel", "d3d11va", "-hwaccel_output_format", "d3d11")
		download := "hwdownload,format=" + decoder.surface + ","
		// Restore the original planes before compositing. At native size
		// direct P010 -> NV12 also rounds differently from the software path.
		if m.sub.Render != "" || (m.nativeSize && decoder.surface == "p010le") {
			download += "format=" + decoder.planar + ","
		}
		if m.sub.Render == "" {
			// Drop unused preview frames before transferring them to the CPU.
			fps += download
		} else {
			beforeSub = download
		}
	}
	args = append(args, "-ss", seconds(start), "-i", m.Path)
	filter := fps + resize + "format=" + pixelFormat(encoder)
	if m.hdr.name != "" {
		// Resize before the expensive RGB path, except for bitmap overlays
		// which need the original canvas. Burn all subtitles in SDR.
		beforeSub, filter = fps, "format="+pixelFormat(encoder)
		if m.sub.Render == "bitmap" {
			filter = resize + filter
		} else {
			beforeSub += resize + "format=yuv420p10le,"
		}
		beforeSub += m.hdr.toSDR() + ","
	}
	if m.sub.Render == "bitmap" {
		// A separate subtitle input can retain a cue which began before the
		// requested frame. Composite at source resolution before resizing.
		from := m.subtitleStart(first)
		// Shift the video forward and back. Negative subtitle timestamps can
		// otherwise drop a bitmap which should remain visible after seeking.
		overlay := fmt.Sprintf("[0:%d]%ssettb=AVTB,setpts=PTS+%s/TB[base];[base][1:%d]overlay=eof_action=pass,setpts=PTS-STARTPTS,%s[out]",
			m.video, beforeSub, seconds(start-from), m.sub.Index, filter)
		args = append(args, "-protocol_whitelist", "file", "-ss", seconds(from), "-i", m.Path,
			"-filter_complex_threads", "2", "-filter_complex", overlay, "-map", "[out]")
	} else {
		if m.sub.Render == "text" {
			// Align the short ASS window with the absolute seek position,
			// then restore the video's relative time before segmenting.
			ass := "ass=window.ass"
			if len(m.fonts) != 0 {
				ass += ":fontsdir=fonts"
			}
			filter = fmt.Sprintf("settb=AVTB,setpts=PTS+%s/TB,%s,setpts=PTS-STARTPTS,%s", seconds(start-m.subtitleStart(first)), ass, filter)
		}
		args = append(args, "-map", fmt.Sprintf("0:%d", m.video), "-vf", beforeSub+filter)
	}
	args = append(args, "-sn", "-dn", "-t", seconds(m.at(end)-start), "-map_metadata", "-1", "-map_chapters", "-1")
	args = append(args, videoOptions(encoder, m.Bitrate, m.frames)...)
	if m.hdr.name != "" {
		args = append(args, "-color_range", "tv", "-color_primaries", "bt709", "-color_trc", "bt709", "-colorspace", "bt709")
	}
	if m.audio >= 0 {
		// Keep AAC packets aligned on the same 1024-sample grid after a seek.
		firstSample := int64(math.Round(start * 48000))
		trim := (1024 - firstSample%1024) % 1024
		af := fmt.Sprintf("aresample=48000:async=1:first_pts=0,apad,atrim=start_sample=%d", trim)
		args = append(args, "-map", fmt.Sprintf("0:%d", m.audio), "-af", af, "-c:a", "aac", "-ac", "2", "-ar", "48000",
			"-b:a", strconv.Itoa(m.AudioBitrate), "-bsf:a", "noise=drop='lt(pts,0)'")
	} else {
		args = append(args, "-an")
	}
	span := m.span()
	if first == m.Count-1 {
		// A sub-250ms remainder is merged into the final segment in the VOD
		// playlist. Do not let the muxer split that remainder off again.
		span = m.length(first) + 1
	}
	// Group AAC frames into fewer PES packets and repeat tables less often.
	// copyts prevents the mux delay from shifting the absolute HLS timeline.
	const tsOptions = "mpegts_flags=+initial_discontinuity:mpegts_copyts=1:pat_period=0.4:sdt_period=2"
	args = append(args, "-f", "segment", "-segment_format", "mpegts", "-segment_format_options", tsOptions,
		"-muxdelay", "0.35", "-initial_offset", seconds(start), "-segment_time", seconds(span), "-segment_time_delta", "0.001",
		"-segment_start_number", strconv.Itoa(first), "-segment_list_type", "csv", "-segment_list", "pipe:1", pattern)
	return args
}
