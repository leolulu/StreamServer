// Package update checks official releases and coordinates local Windows updates.
package update

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"
)

const (
	releasesAPI      = "https://api.github.com/repos/leolulu/StreamServer/releases"
	latestReleaseURL = releasesAPI + "/latest"
	packageName      = "StreamServer-Web-Windows-x64.zip"
	maxPackage       = 64 << 20
)

type asset struct {
	ID     int64
	Name   string
	Size   int64
	State  string
	Digest string
}

type release struct {
	Tag        string `json:"tag_name"`
	Draft      bool
	Prerelease bool
	Assets     []asset
}

func (r *release) windowsAsset() (asset, bool) {
	for _, a := range r.Assets {
		if a.Name != packageName || a.State != "uploaded" || a.ID <= 0 || a.Size <= 0 || a.Size > maxPackage {
			continue
		}
		raw, ok := strings.CutPrefix(a.Digest, "sha256:")
		sum, err := hex.DecodeString(raw)
		if ok && err == nil && len(sum) == sha256.Size {
			return a, true
		}
	}
	return asset{}, false
}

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

func githubClient() *http.Client {
	return &http.Client{
		Transport:     &http.Transport{Proxy: http.ProxyFromEnvironment, DisableCompression: true},
		CheckRedirect: githubRedirect,
	}
}

// The service also runs on offline networks. Only a confirmed update warrants output.
func checkForUpdate(ctx context.Context, current, endpoint string, out io.Writer) *release {
	installed, ok := parseReleaseTag(current)
	if !ok {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil
	}
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("User-Agent", "StreamServer")

	// A one-off check has no use for pooled connections or pending proxy dials.
	client := githubClient()
	client.Timeout = 5 * time.Second
	defer client.CloseIdleConnections()
	resp, err := client.Do(req)
	if err != nil {
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil
	}

	var r release
	decoder := json.NewDecoder(io.LimitReader(resp.Body, 1<<20))
	if err := decoder.Decode(&r); err != nil || r.Draft || r.Prerelease {
		return nil
	}
	latest, ok := parseReleaseTag(r.Tag)
	if !ok || slices.Compare(latest[:], installed[:]) <= 0 {
		return nil
	}
	fmt.Fprintf(out, "\n发现新版本  %s → %s，发布包 %s\n"+
		"发布页面    https://github.com/leolulu/StreamServer/releases/tag/%s\n", current, r.Tag, packageName, r.Tag)
	return &r
}
