package server

import (
	"embed"
	"encoding/json"
	"net/http"
	"os"
	"sort"
	"strings"

	"streamserver/internal/share"
)

//go:embed web/index.html web/app.js web/style.css web/tasks.html web/tasks.css web/tasks.js
var site embed.FS

type browseItem struct {
	Name      string `json:"name"`
	ID        string `json:"id,omitempty"` // URL component when different from Name
	Directory bool   `json:"directory"`
	Size      int64  `json:"size,omitempty"`
	Modified  int64  `json:"modified,omitempty"`
}

type browseResult struct {
	Sidecars []string          `json:"sidecars,omitempty"`
	Items    []browseItem      `json:"items"`
	Defaults map[string]string `json:"defaults"`
	Encoder  string            `json:"encoder"`
}

func (s *server) browse(name string) (browseResult, error) {
	d := s.cfg.Defaults
	result := browseResult{
		Items: []browseItem{}, Encoder: s.plan.Encoder,
		Defaults: map[string]string{"bitrate": d.Bitrate, "resolution": d.Resolution, "fps": d.FPS, "audio": d.Audio, "audio_bitrate": d.AudioBitrate},
	}
	if name == "" {
		for alias := range s.cfg.Shares {
			v := browseItem{Name: s.cfg.ShareLabel(alias), Directory: true}
			if v.Name != alias {
				v.ID = alias
			}
			result.Items = append(result.Items, v)
		}
	} else {
		dir, err := share.Directory(s.cfg.Shares, name)
		if err != nil {
			return result, err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			return result, share.ErrUnavailable
		}
		for _, e := range entries {
			// Resolve the requested directory once. Ignore links at listing time and
			// revalidate the full path again on every navigation, probe and stream.
			if e.Type()&os.ModeSymlink != 0 || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			if e.Type().IsRegular() && share.SubtitleName(e.Name()) {
				result.Sidecars = append(result.Sidecars, e.Name())
				continue
			}
			if !e.IsDir() && (!e.Type().IsRegular() || !share.MediaName(e.Name())) {
				continue
			}
			st, err := e.Info()
			if err != nil || (!st.IsDir() && !st.Mode().IsRegular()) {
				continue
			}
			v := browseItem{Name: e.Name(), Directory: st.IsDir(), Modified: st.ModTime().Unix()}
			if !v.Directory {
				v.Size = st.Size()
			}
			result.Items = append(result.Items, v)
		}
	}
	sort.Slice(result.Items, func(i, j int) bool {
		a, b := result.Items[i], result.Items[j]
		if a.Directory != b.Directory {
			return a.Directory
		}
		return strings.ToLower(a.Name) < strings.ToLower(b.Name)
	})
	return result, nil
}

func (s *server) web(w http.ResponseWriter, r *http.Request) bool {
	route := r.URL.Path
	switch route {
	case "/", "/tasks", "/_ui/style.css", "/_ui/app.js", "/_ui/tasks.css", "/_ui/tasks.js", "/_ui/list", "/_ui/media", "/_ui/tasks":
	default:
		return false
	}
	h := w.Header()
	h.Set("Cache-Control", "no-store")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cross-Origin-Resource-Policy", "same-origin")
	h.Set("X-Frame-Options", "DENY")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("Content-Security-Policy", "default-src 'self'; object-src 'none'; frame-ancestors 'none'; base-uri 'none'; form-action 'none'; img-src 'self' data:")
	if r.Method != "GET" && r.Method != "HEAD" {
		h.Set("Allow", "GET, HEAD")
		http.Error(w, "只支持读取", 405)
		return true
	}
	var asset, kind string
	switch route {
	case "/":
		asset, kind = "web/index.html", "text/html"
	case "/tasks":
		asset, kind = "web/tasks.html", "text/html"
	case "/_ui/tasks.css":
		asset, kind = "web/tasks.css", "text/css"
	case "/_ui/tasks.js":
		asset, kind = "web/tasks.js", "text/javascript"
	case "/_ui/style.css":
		asset, kind = "web/style.css", "text/css"
	case "/_ui/app.js":
		asset, kind = "web/app.js", "text/javascript"
	}
	if asset != "" {
		data, err := site.ReadFile(asset)
		if err != nil {
			http.NotFound(w, r)
			return true
		}
		h.Set("Content-Type", kind+"; charset=utf-8")
		w.Write(data)
		return true
	}
	// Browsing exposes names and track metadata. Only the actual media
	// endpoints allow arbitrary cross-origin reads.
	if r.Header.Get("X-StreamServer-UI") != "1" || r.Header.Get("Sec-Fetch-Site") == "cross-site" {
		http.Error(w, "请从管理页访问", 403)
		return true
	}
	name := r.URL.Query().Get("path")
	var response any
	if route == "/_ui/tasks" {
		response = s.jobs.Report()
	} else if route == "/_ui/list" {
		var items browseResult
		var err error
		if name == "" {
			items, err = s.browse("")
		} else {
			items, err = shareIO(r.Context(), s.shareFor(name), func() (browseResult, error) { return s.browse(name) })
		}
		if err != nil {
			shareError(w, err, 404, "目录不存在或不可访问")
			return true
		}
		response = items
	} else {
		src, err := s.lookup(r.Context(), name)
		if err != nil {
			shareError(w, err, 404, "视频不存在或已移动")
			return true
		}
		info, err := s.probes.get(r.Context(), src, s.shareFor(name).probes)
		if err != nil {
			http.Error(w, "无法读取影片信息，请检查文件与 FFprobe", 422)
			return true
		}
		response = map[string]any{"duration": info.Duration, "width": info.Width, "height": info.Height, "codec": info.Codec, "fps": info.FPS.Value(), "audio": info.AudioTracks, "subtitles": info.Subtitles, "hdr": info.HDR()}
	}
	h.Set("Content-Type", "application/json; charset=utf-8")
	json.NewEncoder(w).Encode(response)
	return true
}
