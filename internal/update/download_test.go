package update

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"testing/synctest"
	"time"
)

func testAsset(data string) asset {
	return asset{
		ID: 123, State: "uploaded", Name: packageName, Size: int64(len(data)),
		Digest: fmt.Sprintf("sha256:%x", sha256.Sum256([]byte(data))),
	}
}

func TestWindowsAsset(t *testing.T) {
	a := testAsset("zip")
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		fmt.Fprintf(w, `{"tag_name":"v1.2.0","assets":[{"name":"sources.zip"},
			{"id":123,"name":"%s","state":"uploaded","size":3,"digest":"%s"}]}`, a.Name, a.Digest)
	}))
	defer api.Close()
	r := checkForUpdate(t.Context(), "v1.0.1", api.URL, io.Discard)
	if r == nil {
		t.Fatal("no release found")
	}
	if got, ok := r.windowsAsset(); !ok || got != a {
		t.Fatalf("asset = %+v, %v", got, ok)
	}
	for _, change := range []func(*asset){
		func(a *asset) { a.Name = "another.zip" },
		func(a *asset) { a.Digest = "" },
		func(a *asset) { a.Digest = "sha256:zz" },
		func(a *asset) { a.Size = maxPackage + 1 },
		func(a *asset) { a.Size = 0 },
		func(a *asset) { a.State = "open" },
		func(a *asset) { a.ID = 0 },
	} {
		bad := a
		change(&bad)
		r.Assets = []asset{bad}
		if _, ok := r.windowsAsset(); ok {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestGitHubRedirect(t *testing.T) {
	for _, url := range []string{"http://github.com/a", "https://example.org/a", "https://github.com.evil.invalid/a"} {
		if githubRedirect(httptest.NewRequest("GET", url, nil), nil) == nil {
			t.Errorf("accepted %s", url)
		}
	}
	if err := githubRedirect(httptest.NewRequest("GET", "https://release-assets.githubusercontent.com/test", nil), nil); err != nil {
		t.Fatal(err)
	}
}

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

// Deliver one byte per interval until the request is cancelled or the payload is complete.
type pacedReader struct {
	ctx   context.Context
	data  string
	delay time.Duration
}

func (r *pacedReader) Read(b []byte) (int, error) {
	if r.data == "" {
		return 0, io.EOF
	}
	select {
	case <-r.ctx.Done():
		return 0, r.ctx.Err()
	case <-time.After(r.delay):
	}
	b[0], r.data = r.data[0], r.data[1:]
	return 1, nil
}

func TestDownload(t *testing.T) {
	const data = "01234567890123456789"
	for _, tc := range []struct {
		name     string
		attempts int
		ok       bool
		elapsed  time.Duration
	}{
		{"recovery", 3, true, 4 * time.Second},
		{"slow", 1, true, 400 * time.Second},
		{"headers", 3, false, 94 * time.Second},
		{"stalled", 3, false, 184 * time.Second},
		{"truncated", 3, false, 4 * time.Second},
		{"missing", 1, false, 0},
		{"oversized", 1, false, 0},
		{"checksum", 1, false, 0},
		{"deadline", 1, false, 15 * time.Minute},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				count := 0
				transport := roundTripFunc(func(r *http.Request) (*http.Response, error) {
					count++
					if r.Header.Get("Accept") != "application/octet-stream" {
						t.Error("expected a binary download")
					}
					status := http.StatusOK
					var body io.Reader = strings.NewReader(data)
					switch tc.name {
					case "recovery":
						if count <= 2 {
							status = 503
						}
					case "headers":
						<-r.Context().Done()
						return nil, r.Context().Err()
					case "stalled":
						body = &pacedReader{r.Context(), data, 2 * time.Minute}
					case "slow":
						body = &pacedReader{r.Context(), data, 20 * time.Second}
					case "deadline":
						body = &pacedReader{r.Context(), data, 55 * time.Second}
					case "truncated":
						body = strings.NewReader("ab")
					case "missing":
						status = 404
					case "oversized":
						body = strings.NewReader(data + "X")
					case "checksum":
						body = strings.NewReader("X" + data[1:])
					}
					return &http.Response{StatusCode: status, ContentLength: -1, Body: io.NopCloser(body)}, nil
				})
				var progress strings.Builder
				start := time.Now()
				got, err := download(t.Context(), &http.Client{Transport: transport}, releasesAPI, testAsset(data), &progress)
				if (err == nil) != tc.ok || count != tc.attempts || time.Since(start) != tc.elapsed {
					t.Fatalf("got %q after %d attempts in %v, err = %v", got, count, time.Since(start), err)
				}
				if tc.ok && (string(got) != data || !strings.Contains(progress.String(), "100%")) {
					t.Fatalf("data %q progress %q", got, progress.String())
				}
				if tc.name == "deadline" && !errors.Is(err, context.DeadlineExceeded) {
					t.Errorf("deadline error = %v", err)
				}
			})
		})
	}
}

func TestCancelDuringDownload(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.(http.Flusher).Flush()
		cancel()
		<-r.Context().Done()
	}))
	defer api.Close()
	if _, err := download(ctx, githubClient(), api.URL, testAsset("package"), io.Discard); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestExtractExecutable(t *testing.T) {
	archive := func(names ...string) []byte {
		t.Helper()
		var b bytes.Buffer
		zw := zip.NewWriter(&b)
		for _, name := range names {
			w, err := zw.Create(name)
			if err != nil {
				t.Fatal(err)
			}
			io.WriteString(w, "payload")
		}
		if err := zw.Close(); err != nil {
			t.Fatal(err)
		}
		return b.Bytes()
	}
	dir := t.TempDir()
	stage := filepath.Join(dir, ".streamserver-update")
	if err := os.Mkdir(stage, 0700); err != nil {
		t.Fatal(err)
	}
	dst := filepath.Join(stage, "new.exe")
	for _, data := range [][]byte{[]byte("not a zip"), archive("other.exe"), archive(executableName, executableName)} {
		if _, err := extractExecutable(data, dst); err == nil {
			t.Fatal("accepted invalid package")
		}
	}
	digest, err := extractExecutable(archive("config.toml", "../config.toml", "ffmpeg.exe", executableName), dst)
	if err != nil || digest != fmt.Sprintf("%x", sha256.Sum256([]byte("payload"))) {
		t.Fatalf("digest %q err %v", digest, err)
	}
	if _, err := extractExecutable(archive(executableName), dst); err == nil {
		t.Fatal("overwrote existing file")
	}
	for _, path := range []string{filepath.Join(dir, "config.toml"), filepath.Join(stage, "config.toml"), filepath.Join(stage, "ffmpeg.exe")} {
		if _, err := os.Stat(path); !os.IsNotExist(err) {
			t.Errorf("unexpected file %s", path)
		}
	}
}
