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
	"os"
	"strings"
	"time"
)

const (
	executableName  = "StreamServer-Web.exe"
	connectTimeout  = 30 * time.Second
	idleTimeout     = time.Minute
	downloadTimeout = 15 * time.Minute
)

func githubRedirect(req *http.Request, via []*http.Request) error {
	if len(via) < 5 && req.URL.Scheme == "https" && req.URL.User == nil && req.URL.Port() == "" {
		switch req.URL.Hostname() {
		case "api.github.com", "github.com", "release-assets.githubusercontent.com", "objects.githubusercontent.com":
			return nil
		}
	}
	return errors.New("更新请求重定向到非预期地址")
}

// The deadline covers all three attempts. No helper process exists during network I/O.
func download(ctx context.Context, client *http.Client, endpoint string, a asset, out io.Writer) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	defer client.CloseIdleConnections()
	// The package size is bounded before allocation. Reuse the same buffer on retry.
	if a.Size <= 0 || a.Size > maxPackage {
		return nil, errors.New("更新包大小无效")
	}
	buf := make([]byte, a.Size+1)
	for attempt := 0; ; attempt++ {
		retry, err := readPackage(ctx, client, endpoint, buf, out)
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		if err == nil {
			data := buf[:a.Size]
			fmt.Fprintln(out, "正在校验更新包…")
			if !strings.EqualFold(fmt.Sprintf("sha256:%x", sha256.Sum256(data)), a.Digest) {
				return nil, errors.New("更新包 SHA-256 校验失败")
			}
			return data, nil
		}
		if !retry || attempt == 2 {
			return nil, err
		}
		fmt.Fprintf(out, "下载中断，准备重试（%d/2）…\n", attempt+1)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(2 * time.Second):
		}
	}
}

func readPackage(ctx context.Context, client *http.Client, endpoint string, buf []byte, out io.Writer) (bool, error) {
	ctx, cancel := context.WithCancelCause(ctx)
	defer cancel(nil)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("User-Agent", "StreamServer")
	req.Header.Set("Accept", "application/octet-stream")
	timeout := time.AfterFunc(connectTimeout, func() { cancel(errors.New("等待下载响应超时")) })
	resp, err := client.Do(req)
	timeout.Stop()
	if err != nil {
		// A redirect rejected by the policy is permanent. Avoid logging signed URLs.
		if ctx.Err() != nil {
			return true, context.Cause(ctx)
		}
		return resp == nil, errors.New("无法连接到 GitHub 下载服务")
	}
	defer resp.Body.Close()
	if code := resp.StatusCode; code != http.StatusOK {
		return code == 408 || code == 429 || code >= 500, fmt.Errorf("下载失败（HTTP %d）", code)
	}
	size := len(buf) - 1
	if resp.ContentLength >= 0 && resp.ContentLength != int64(size) {
		return false, errors.New("更新包大小与发布记录不符")
	}
	idle := time.AfterFunc(idleTimeout, func() { cancel(errors.New("下载长时间未收到数据")) })
	defer idle.Stop()
	defer fmt.Fprintln(out)
	for offset, last := 0, -1; ; {
		n, err := resp.Body.Read(buf[offset:])
		if n > 0 {
			idle.Reset(idleTimeout)
			offset += n
			if offset > size {
				return false, errors.New("更新包超出预期大小")
			}
			if percent := offset * 100 / size; percent != last {
				fmt.Fprintf(out, "\r正在下载更新… %3d%%", percent)
				last = percent
			}
		}
		if ctx.Err() != nil {
			return true, context.Cause(ctx)
		}
		if err == io.EOF && offset == size {
			return false, nil
		}
		if err != nil {
			return true, errors.New("更新包下载不完整")
		}
	}
}

// Extract one regular file by its exact archive name. Never interpret archive paths as destinations.
func extractExecutable(data []byte, dst string) (string, error) {
	z, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return "", err
	}
	const limit = 128 << 20
	var entry *zip.File
	for _, f := range z.File {
		if f.Name != executableName {
			continue
		}
		if entry != nil || !f.Mode().IsRegular() || f.UncompressedSize64 == 0 || f.UncompressedSize64 > limit {
			return "", errors.New("更新包中的主程序无效")
		}
		entry = f
	}
	if entry == nil {
		return "", errors.New("更新包缺少主程序")
	}
	r, err := entry.Open()
	if err != nil {
		return "", err
	}
	defer r.Close()
	return writeExecutable(dst, io.LimitReader(r, limit+1))
}

func writeExecutable(dst string, src io.Reader) (string, error) {
	f, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0700)
	if err != nil {
		return "", err
	}
	h := sha256.New()
	_, err = io.Copy(io.MultiWriter(f, h), src)
	if err == nil {
		err = f.Sync()
	}
	return fmt.Sprintf("%x", h.Sum(nil)), errors.Join(err, f.Close())
}
