package server

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

const latestReleaseURL = "https://api.github.com/repos/leolulu/StreamServer/releases/latest"

// Only the vMAJOR.MINOR.PATCH tags accepted by the release workflow qualify.
func parseReleaseTag(tag string) ([3]uint64, bool) {
	var version [3]uint64
	raw, ok := strings.CutPrefix(tag, "v")
	parts := strings.Split(raw, ".")
	if !ok || len(parts) != len(version) {
		return version, false
	}
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 64)
		if err != nil {
			return version, false
		}
		version[i] = n
	}
	return version, true
}

// The service also runs on offline networks. Only a confirmed update warrants output.
func checkForUpdate(ctx context.Context, current, endpoint string, out io.Writer) {
	installed, ok := parseReleaseTag(current)
	if !ok {
		return
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "StreamServer")

	// A one-off check has no use for pooled connections or pending proxy dials.
	client := &http.Client{
		Transport: &http.Transport{Proxy: http.ProxyFromEnvironment},
		Timeout:   5 * time.Second,
	}
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return
	}

	var release struct {
		Tag        string `json:"tag_name"`
		Draft      bool   `json:"draft"`
		Prerelease bool   `json:"prerelease"`
	}
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 1<<20))
	if err := decoder.Decode(&release); err != nil || release.Draft || release.Prerelease {
		return
	}
	latest, ok := parseReleaseTag(release.Tag)
	if !ok || slices.Compare(latest[:], installed[:]) <= 0 {
		return
	}
	fmt.Fprintf(out, "\n发现新版本  %s → %s，请下载 StreamServer-Web-Windows-x64.zip\n"+
		"发布页面    https://github.com/leolulu/StreamServer/releases/tag/%s\n", current, release.Tag, release.Tag)
}
