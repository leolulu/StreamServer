package config

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"streamserver/internal/share"
)

// Rate is a rational frame rate. The zero value requests the source rate.
type Rate struct{ Num, Den int }

func (r Rate) Value() float64 { return float64(r.Num) / float64(r.Den) }
func (r Rate) String() string { return fmt.Sprintf("%d/%d", r.Num, r.Den) }

func ParseRate(s string) (Rate, error) {
	if s == "source" {
		return Rate{}, nil
	}
	a, b, ok := strings.Cut(s, "/")
	if !ok {
		b = "1"
	}
	n, e := strconv.Atoi(a)
	d, f := strconv.Atoi(b)
	r := Rate{n, d}
	if e != nil || f != nil || d < 1 || d > 1000000 || n < 1 || r.Value() < 1 || r.Value() > 120 {
		return Rate{}, errors.New("fps 请用 source、1–120 的整数或 24000/1001 这样的分数")
	}
	return r, nil
}

// Params holds normalized encoding settings for one playlist.
type Params struct {
	Bitrate, Width, Height int
	FPS                    Rate
	Audio                  string
	AudioBitrate           int
	Subtitle               int
}

var bitrateRE = regexp.MustCompile(`^([0-9]{1,9}(?:\.[0-9]{1,3})?)([kKmM]?)$`)

func bits(s string, min, max int) (int, error) {
	m := bitrateRE.FindStringSubmatch(s)
	if m == nil {
		return 0, errors.New("码率格式示例 3M、1.5M 或 600k")
	}
	n, _ := strconv.ParseFloat(m[1], 64)
	switch strings.ToLower(m[2]) {
	case "k":
		n *= 1000
	case "m":
		n *= 1000000
	}
	if n < float64(min) || n > float64(max) {
		return 0, fmt.Errorf("码率范围为 %d 至 %d bit/s", min, max)
	}
	return int(n + 0.5), nil
}

// Params applies query overrides to a copy of the configured defaults.
func (c Config) Params(q url.Values) (p Params, err error) {
	d := c.Defaults
	p.Audio = "default"
	subtitle := "none"
	values := map[string]*string{"bitrate": &d.Bitrate, "resolution": &d.Resolution, "fps": &d.FPS, "audio": &p.Audio, "audio_bitrate": &d.AudioBitrate, "subtitle": &subtitle}
	for k, v := range q {
		dst, ok := values[k]
		if !ok || len(v) != 1 || v[0] == "" {
			return p, fmt.Errorf("未知参数、重复参数或参数为空 %q", k)
		}
		*dst = v[0]
	}
	if p.Bitrate, err = bits(d.Bitrate, 32000, 100000000); err != nil {
		return p, fmt.Errorf("bitrate: %w", err)
	}
	if p.AudioBitrate, err = bits(d.AudioBitrate, 32000, 320000); err != nil {
		return p, fmt.Errorf("audio_bitrate: %w", err)
	}
	if d.Resolution != "source" {
		height := strings.TrimSuffix(d.Resolution, "p")
		if width, h, box := strings.Cut(d.Resolution, "x"); box {
			p.Width, err = strconv.Atoi(width)
			if err != nil || p.Width < 64 || p.Width > 7680 || p.Width%2 != 0 {
				return p, errors.New("分辨率宽度须为 64–7680 的偶数，例如 1280x720")
			}
			height = h
		}
		p.Height, err = strconv.Atoi(height)
		if err != nil || p.Height < 64 || p.Height > 4320 || p.Height%2 != 0 {
			return p, errors.New("resolution 请用 source、720p 或 1280x720，高度须为 64–4320 的偶数")
		}
	}
	if p.FPS, err = ParseRate(d.FPS); err != nil {
		return p, err
	}
	if p.Audio != "none" && p.Audio != "default" {
		n, e := strconv.Atoi(p.Audio)
		if e != nil || n < 1 {
			return p, errors.New("audio 请用 default、none 或从 1 开始的音轨序号")
		}
	}
	if subtitle != "none" {
		p.Subtitle, err = strconv.Atoi(subtitle)
		if err != nil || p.Subtitle < 1 {
			return p, errors.New("subtitle 请用 none、从 1 开始的字幕轨序号或 file:同目录字幕文件名")
		}
	}
	return p, nil
}

// ParseLink splits out an optional filename before parsing the track and
// encoding parameters. Leave repeated keys for the normal duplicate check.
func (c Config) ParseLink(q url.Values) (Params, string, error) {
	var file string
	if name, ok := strings.CutPrefix(q.Get("subtitle"), "file:"); ok && len(q["subtitle"]) == 1 {
		if !share.SubtitleName(name) {
			return Params{}, "", errors.New("外挂字幕请使用同目录下的 SRT、ASS、SSA 或 VTT 文件名")
		}
		file = name
		q.Del("subtitle")
	}
	p, err := c.Params(q)
	return p, file, err
}
