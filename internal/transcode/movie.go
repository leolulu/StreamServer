// Package transcode probes media and generates HLS segments on demand.
package transcode

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"math"
	"runtime"
	"strconv"

	"streamserver/internal/config"
	"streamserver/internal/share"
)

// Movie binds a source version and playback settings to a single HLS timeline.
type Movie struct {
	share.File
	config.Params
	// An active encoder watches its own share, independent of individual HTTP requests.
	Watch        func(context.Context, context.CancelCauseFunc)
	Plan         *Plan
	ID           string
	video, audio int
	duration     float64
	frames       int
	Count        int
	sub          Track
	External     share.File
	fonts        []fontAttachment
	hdr          hdrInfo
	decoder      *d3d11Decoder
	nativeSize   bool
	audioTrack   int
}

// NewMovie selects tracks and calculates segment boundaries without starting FFmpeg.
func NewMovie(src share.File, m Info, p config.Params, encoder string) (*Movie, error) {
	a := m.preferred
	switch p.Audio {
	case "none":
		a = -1
	case "default":
	default:
		n, _ := strconv.Atoi(p.Audio)
		if n < 1 || n > len(m.audio) {
			return nil, fmt.Errorf("该文件有 %d 条音轨，audio 从 1 开始", len(m.audio))
		}
		a = m.audio[n-1]
	}
	if a < 0 {
		p.AudioBitrate = 0
	}
	p.Audio = strconv.Itoa(a)
	if p.FPS.Num == 0 {
		p.FPS = m.FPS
	}
	v := &Movie{File: src, Params: p, video: m.video, audio: a, duration: m.Duration, hdr: m.hdr}
	if runtime.GOOS == "windows" && encoder != "software" {
		v.decoder = m.decoder
	}
	v.nativeSize = (p.Width == 0 || p.Width >= m.Width) && (p.Height == 0 || p.Height >= m.Height)
	for i, index := range m.audio {
		if index == a {
			v.audioTrack = i + 1
		}
	}
	if p.Subtitle != 0 {
		if p.Subtitle < 1 || p.Subtitle > len(m.Subtitles) {
			return nil, fmt.Errorf("该文件有 %d 条字幕轨，subtitle 从 1 开始", len(m.Subtitles))
		}
		v.sub = m.Subtitles[p.Subtitle-1]
		if v.sub.Render != "text" && v.sub.Render != "bitmap" {
			return nil, errors.New("暂不支持烧录该格式的字幕")
		}
	}
	// Derive every boundary from its frame index, including 24000/1001 material.
	v.frames = int(math.Round(p.FPS.Value() * 2))
	v.Count = max(1, int(math.Ceil((v.duration-0.25)/v.span())))
	// All outputs share a mux version, including tone-mapped HDR. Older
	// segments remain eligible for normal LRU eviction but cannot be reused.
	version := "ts-v3"
	if (v.sub.Codec == "ass" || v.sub.Codec == "ssa") && len(m.fonts) > 0 {
		v.fonts = m.fonts
		version += "-fonts1"
	}
	if v.hdr.name != "" {
		version += "-sdr-" + v.hdr.name
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%q|%d|%d|%v|%d|%s", version, src.Path, src.Size, src.Modified, p, m.video, encoder)))
	v.ID = fmt.Sprintf("%x", sum[:16])
	return v, nil
}

func (m *Movie) span() float64 { return float64(m.frames) * float64(m.FPS.Den) / float64(m.FPS.Num) }
func (m *Movie) at(n int) float64 {
	if n >= m.Count {
		return m.duration
	}
	return float64(n) * m.span()
}

func (m *Movie) length(n int) float64 { return m.at(n+1) - m.at(n) }

// Playlist renders the complete VOD manifest with relative segment URLs.
func (m *Movie) Playlist() []byte {
	var b bytes.Buffer
	maxSeconds := math.Max(m.span(), m.length(m.Count-1))
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:6\n#EXT-X-TARGETDURATION:%d\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-INDEPENDENT-SEGMENTS\n", int(math.Ceil(maxSeconds)))
	for n := 0; n < m.Count; n++ {
		// Round absolute timestamps first so decimal durations cannot accumulate drift.
		micros := math.Round(m.at(n+1)*1e6) - math.Round(m.at(n)*1e6)
		fmt.Fprintf(&b, "#EXTINF:%.6f,\n_ts/%s/%d.ts\n", micros/1e6, m.ID, n)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.Bytes()
}

func seconds(t float64) string { return strconv.FormatFloat(t, 'f', 6, 64) }

// UseSidecar includes the subtitle version in the cache key before publication.
func (m *Movie) UseSidecar(src share.File, info Info) {
	m.External = src
	m.sub = Track{Codec: share.SubtitleFormat(src.Path), Render: "text"}
	if m.sub.Codec == "ass" {
		m.fonts = info.fonts
	}
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|sidecar1|%q|%d|%d", m.ID, src.Path, src.Size, src.Modified)))
	m.ID = fmt.Sprintf("%x", sum[:16])
}
