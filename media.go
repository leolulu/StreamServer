package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"sync"
	"time"
)

type source struct {
	path           string
	size, modified int64
}

func fingerprint(path string, st os.FileInfo) source {
	return source{path, st.Size(), st.ModTime().UnixNano()}
}

type probeInfo struct {
	duration               float64
	fps                    rate
	video                  int
	audio                  []int
	preferred              int
	width, height          int
	codec                  string
	hdr                    hdrInfo
	decoder                *d3d11Decoder
	fonts                  []fontAttachment
	audioTracks, subtitles []track
}

type track struct {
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

type probeCall struct {
	done chan struct{}
	info probeInfo
	err  error
}
type probeCache struct {
	ctx     context.Context
	mu      sync.Mutex
	entries map[source]*probeCall
	binary  string
}

func (pc *probeCache) get(ctx context.Context, src source, slots chan struct{}) (probeInfo, error) {
	pc.mu.Lock()
	call := pc.entries[src]
	if call == nil {
		call = pc.start(src, slots)
	}
	pc.mu.Unlock()
	select {
	case <-call.done:
		return call.info, call.err
	case <-ctx.Done():
		return probeInfo{}, ctx.Err()
	}
}

// Called under pc.mu. The probe is shared by every video element that
// opens the URL. Any one of them may close while others still need it.
func (pc *probeCache) start(src source, slots chan struct{}) *probeCall {
	if len(pc.entries) >= 512 {
		for k, old := range pc.entries {
			select {
			case <-old.done:
				delete(pc.entries, k)
			default:
				continue
			}
			break
		}
	}
	call := &probeCall{done: make(chan struct{})}
	pc.entries[src] = call
	go pc.run(src, call, slots)
	return call
}

func (pc *probeCache) run(src source, call *probeCall, slots chan struct{}) {
	ctx, cancel := context.WithTimeout(pc.ctx, 25*time.Second)
	defer cancel()
	select {
	case slots <- struct{}{}:
		call.info, call.err = readProbe(ctx, pc.binary, src.path)
		<-slots
	case <-ctx.Done():
		call.err = ctx.Err()
	}
	pc.mu.Lock()
	if call.err != nil {
		delete(pc.entries, src)
	}
	close(call.done)
	pc.mu.Unlock()
}

func readProbe(ctx context.Context, binary, path string) (probeInfo, error) {
	ctx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "-v", "error", "-protocol_whitelist", "file", "-show_entries",
		"format=duration:stream=index,codec_name,codec_type,width,height,channels,avg_frame_rate,r_frame_rate,duration,pix_fmt,field_order,color_transfer,color_space,color_primaries,color_range,extradata_size:stream_disposition=default,attached_pic,forced:stream_tags=language,title,filename,mimetype",
		"-of", "json", path)
	hideConsole(cmd)
	data, err := cmd.Output()
	if err != nil {
		return probeInfo{}, fmt.Errorf("ffprobe: %w", err)
	}
	return parseProbe(data)
}
func parseProbe(data []byte) (probeInfo, error) {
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
		return probeInfo{}, err
	}
	m := probeInfo{video: -1, preferred: -1}
	fontBudget := 96 << 20
	m.duration, _ = strconv.ParseFloat(raw.Format.Duration, 64)
	for _, s := range raw.Streams {
		tr := track{Index: s.Index, Codec: s.Codec, Language: s.Tags.Language, Title: s.Tags.Title, Default: s.Disposition.Default == 1, Forced: s.Disposition.Forced == 1, Channels: s.Channels}
		switch s.Kind {
		case "video":
			if s.Disposition.Picture != 0 || m.video >= 0 {
				continue
			}
			m.video = s.Index
			m.width, m.height, m.codec = s.Width, s.Height, s.Codec
			m.hdr = detectHDR(s.Transfer, s.Matrix, s.Primaries, s.Range)
			if m.hdr.name == "" {
				m.decoder = d3d11For(s.Codec, s.PixelFormat, s.FieldOrder, s.Range, s.Width, s.Height)
			}
			if d, _ := strconv.ParseFloat(s.Duration, 64); d > 0 {
				m.duration = d
			}
			for _, r := range []string{s.FPS, s.Nominal} {
				if fps, e := parseRate(r); e == nil && fps.Num > 0 {
					m.fps = fps
					break
				}
			}
		case "audio":
			if m.preferred == -1 || s.Disposition.Default == 1 {
				m.preferred = s.Index
			}
			m.audio = append(m.audio, s.Index)
			m.audioTracks = append(m.audioTracks, tr)
		case "subtitle":
			tr.Render = renderMode(s.Codec)
			m.subtitles = append(m.subtitles, tr)
		case "attachment":
			if s.Index >= 0 && s.ExtraSize >= 12 && s.ExtraSize <= 32<<20 && s.ExtraSize <= fontBudget && len(m.fonts) < 64 &&
				isFont(s.Codec, s.Tags.Filename, s.Tags.Mimetype) {
				m.fonts = append(m.fonts, fontAttachment{index: s.Index, size: s.ExtraSize})
				fontBudget -= s.ExtraSize
			}
		}
	}
	if m.video < 0 || !(m.duration > 0 && m.duration <= 7*86400) {
		return m, errors.New("缺少可播放视频或有效时长")
	}
	if m.fps.Num == 0 {
		m.fps = rate{30, 1}
	}
	return m, nil
}

type movie struct {
	source
	params
	access        *shareAccess
	plan          *encodePlan
	id            string
	video, audio  int
	duration      float64
	frames, count int
	sub           track
	external      source
	fonts         []fontAttachment
	hdr           hdrInfo
	decoder       *d3d11Decoder
	nativeSize    bool
	audioTrack    int
}

func newMovie(src source, m probeInfo, p params, encoder string) (*movie, error) {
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
		p.FPS = m.fps
	}
	v := &movie{source: src, params: p, video: m.video, audio: a, duration: m.duration, hdr: m.hdr}
	if runtime.GOOS == "windows" && encoder != "software" {
		v.decoder = m.decoder
	}
	v.nativeSize = (p.Width == 0 || p.Width >= m.width) && (p.Height == 0 || p.Height >= m.height)
	for i, index := range m.audio {
		if index == a {
			v.audioTrack = i + 1
		}
	}
	if p.Subtitle != 0 {
		if p.Subtitle < 1 || p.Subtitle > len(m.subtitles) {
			return nil, fmt.Errorf("该文件有 %d 条字幕轨，subtitle 从 1 开始", len(m.subtitles))
		}
		v.sub = m.subtitles[p.Subtitle-1]
		if v.sub.Render != "text" && v.sub.Render != "bitmap" {
			return nil, errors.New("暂不支持烧录该格式的字幕")
		}
	}
	// Derive every boundary from its frame index, including 24000/1001 material.
	v.frames = int(math.Round(p.FPS.value() * 2))
	v.count = max(1, int(math.Ceil((v.duration-0.25)/v.span())))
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
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s|%q|%d|%d|%v|%d|%s", version, src.path, src.size, src.modified, p, m.video, encoder)))
	v.id = fmt.Sprintf("%x", sum[:16])
	return v, nil
}
func (m *movie) span() float64 { return float64(m.frames) * float64(m.FPS.Den) / float64(m.FPS.Num) }
func (m *movie) at(n int) float64 {
	if n >= m.count {
		return m.duration
	}
	return float64(n) * m.span()
}
func (m *movie) length(n int) float64 { return m.at(n+1) - m.at(n) }
func (m *movie) playlist() []byte {
	var b bytes.Buffer
	maxSeconds := math.Max(m.span(), m.length(m.count-1))
	fmt.Fprintf(&b, "#EXTM3U\n#EXT-X-VERSION:6\n#EXT-X-TARGETDURATION:%d\n#EXT-X-PLAYLIST-TYPE:VOD\n#EXT-X-MEDIA-SEQUENCE:0\n#EXT-X-INDEPENDENT-SEGMENTS\n", int(math.Ceil(maxSeconds)))
	for n := 0; n < m.count; n++ {
		// Round absolute timestamps first so decimal durations cannot accumulate drift.
		micros := math.Round(m.at(n+1)*1e6) - math.Round(m.at(n)*1e6)
		fmt.Fprintf(&b, "#EXTINF:%.6f,\n_ts/%s/%d.ts\n", micros/1e6, m.id, n)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.Bytes()
}
func seconds(t float64) string { return strconv.FormatFloat(t, 'f', 6, 64) }
