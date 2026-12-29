package transcode

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"time"

	"streamserver/internal/config"
	"streamserver/internal/process"
)

// Info contains the selected video stream and all candidate audio and subtitle tracks.
type Info struct {
	Duration               float64
	FPS                    config.Rate
	video                  int
	audio                  []int
	preferred              int
	Width, Height          int
	Codec                  string
	hdr                    hdrInfo
	decoder                *d3d11Decoder
	fonts                  []fontAttachment
	AudioTracks, Subtitles []Track
}

func (m Info) HDR() string { return m.hdr.name }

// Track describes a stream without exposing its FFmpeg index to the client.
type Track struct {
	Index    int    `json:"-"`
	Codec    string `json:"codec"`
	Language string `json:"language,omitempty"`
	Title    string `json:"title,omitempty"`
	Default  bool   `json:"default,omitempty"`
	Forced   bool   `json:"forced,omitempty"`
	Channels int    `json:"channels,omitempty"`
	Render   string `json:"render,omitempty"`
}

func renderMode(codec string) string {
	switch codec {
	case "ass", "ssa", "subrip", "webvtt", "mov_text", "text", "microdvd", "sami", "subviewer", "mpl2":
		return "text"
	case "hdmv_pgs_subtitle", "dvd_subtitle", "dvb_subtitle", "xsub":
		return "bitmap"
	}
	return "unsupported"
}

// ReadProbe reads only the fields needed to construct a playlist and show tracks.
func ReadProbe(ctx context.Context, binary, path string) (Info, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "-v", "error", "-protocol_whitelist", "file", "-show_entries",
		"format=duration:stream=index,codec_name,codec_type,width,height,channels,avg_frame_rate,r_frame_rate,duration,pix_fmt,field_order,color_transfer,color_space,color_primaries,color_range,extradata_size:stream_disposition=default,attached_pic,forced:stream_tags=language,title,filename,mimetype",
		"-of", "json", path)
	process.HideConsole(cmd)
	data, err := cmd.Output()
	if err != nil {
		return Info{}, fmt.Errorf("ffprobe: %w", err)
	}
	return ParseProbe(data)
}

// ParseProbe selects the primary video and validates duration and track metadata.
func ParseProbe(data []byte) (Info, error) {
	var raw struct {
		Format  struct{ Duration string }
		Streams []struct {
			Index                   int
			Kind                    string `json:"codec_type"`
			Codec                   string `json:"codec_name"`
			Width, Height, Channels int
			Tags                    struct{ Language, Title, Filename, Mimetype string }
			ExtraSize               int    `json:"extradata_size"`
			FPS                     string `json:"avg_frame_rate"`
			Nominal                 string `json:"r_frame_rate"`
			PixelFormat             string `json:"pix_fmt"`
			FieldOrder              string `json:"field_order"`
			Transfer                string `json:"color_transfer"`
			Matrix                  string `json:"color_space"`
			Primaries               string `json:"color_primaries"`
			Range                   string `json:"color_range"`
			Duration                string
			Disposition             struct {
				Default int
				Forced  int
				Picture int `json:"attached_pic"`
			}
		}
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return Info{}, err
	}
	m := Info{video: -1, preferred: -1}
	fontBudget := 96 << 20
	m.Duration, _ = strconv.ParseFloat(raw.Format.Duration, 64)
	for _, s := range raw.Streams {
		tr := Track{Index: s.Index, Codec: s.Codec, Language: s.Tags.Language, Title: s.Tags.Title, Default: s.Disposition.Default == 1, Forced: s.Disposition.Forced == 1, Channels: s.Channels}
		switch s.Kind {
		case "video":
			if s.Disposition.Picture != 0 || m.video >= 0 {
				continue
			}
			m.video = s.Index
			m.Width, m.Height, m.Codec = s.Width, s.Height, s.Codec
			m.hdr = detectHDR(s.Transfer, s.Matrix, s.Primaries, s.Range)
			if m.hdr.name == "" {
				m.decoder = d3d11For(s.Codec, s.PixelFormat, s.FieldOrder, s.Range, s.Width, s.Height)
			}
			if d, _ := strconv.ParseFloat(s.Duration, 64); d > 0 {
				m.Duration = d
			}
			for _, r := range []string{s.FPS, s.Nominal} {
				if fps, e := config.ParseRate(r); e == nil && fps.Num > 0 {
					m.FPS = fps
					break
				}
			}
		case "audio":
			// Match the web panel when several audio tracks are marked default.
			if m.preferred == -1 && tr.Default {
				m.preferred = s.Index
			}
			m.audio = append(m.audio, s.Index)
			m.AudioTracks = append(m.AudioTracks, tr)
		case "subtitle":
			tr.Render = renderMode(s.Codec)
			m.Subtitles = append(m.Subtitles, tr)
		case "attachment":
			if s.Index >= 0 && s.ExtraSize >= 12 && s.ExtraSize <= 32<<20 && s.ExtraSize <= fontBudget && len(m.fonts) < 64 &&
				isFont(s.Codec, s.Tags.Filename, s.Tags.Mimetype) {
				m.fonts = append(m.fonts, fontAttachment{index: s.Index, size: s.ExtraSize})
				fontBudget -= s.ExtraSize
			}
		}
	}
	if m.video < 0 || !(m.Duration > 0 && m.Duration <= 7*86400) {
		return m, errors.New("缺少可播放视频或有效时长")
	}
	if m.preferred == -1 && len(m.audio) > 0 {
		m.preferred = m.audio[0]
	}
	if m.FPS.Num == 0 {
		m.FPS = config.Rate{Num: 30, Den: 1}
	}
	return m, nil
}
