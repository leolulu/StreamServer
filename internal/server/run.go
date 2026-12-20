// Package server handles the web UI, HTTP streaming and configuration reloads.
package server

import (
	"context"
	"fmt"
	"log"
	"net"
	"os"
	"path/filepath"
	"runtime"

	"streamserver/internal/process"
	"streamserver/internal/transcode"
)

// Options holds the executable directory and command-line settings.
type Options struct {
	BinDir, ConfigPath, CacheDir string
	Listen, Encoder              string
}

func toolPath(dir, name string) string {
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	return filepath.Join(dir, name)
}

// Run starts the read-only HTTP service and watches its local configuration.
func Run(ctx context.Context, opts Options) error {
	configPath, err := filepath.Abs(opts.ConfigPath)
	if err != nil {
		return err
	}
	file := &localConfig{path: configPath, listen: opts.Listen, encoder: opts.Encoder}
	file.applied, err = os.ReadFile(configPath)
	if err != nil {
		return err
	}
	cfg, err := file.decode(file.applied)
	if err != nil {
		return err
	}
	ffmpeg := toolPath(opts.BinDir, "ffmpeg")
	ffprobe := toolPath(opts.BinDir, "ffprobe")
	for _, tool := range []string{ffmpeg, ffprobe} {
		if _, err := os.Stat(tool); err != nil {
			return err
		}
	}
	if err := process.OwnChildren(); err != nil {
		log.Printf("Windows 子进程保护不可用，请用 Ctrl+C 停止服务：%v", err)
	}
	selected, err := transcode.DetectEncoder(ctx, ffmpeg, cfg.Encoder)
	if err != nil {
		return err
	}
	ln, err := listenHTTP(cfg.Listen)
	if err != nil {
		return err
	}
	defer ln.Close()
	cacheDir, err := filepath.Abs(opts.CacheDir)
	if err != nil {
		return err
	}
	disk, err := transcode.OpenCache(cacheDir, cfg.CacheMiB<<20)
	if err != nil {
		return err
	}
	defer disk.Close()
	jobs := transcode.NewScheduler(ctx, disk, ffmpeg, selected, cfg.Encoder == "auto", cfg.Workers)
	defer jobs.Close()
	app := newServer(cfg, jobs, newProbeCache(ctx, ffprobe))
	host, port, _ := net.SplitHostPort(ln.Addr().String())
	if host == "0.0.0.0" || host == "::" {
		host = "127.0.0.1"
	}
	origin := "http://" + net.JoinHostPort(host, port)
	fmt.Printf("StreamServer  ·  %s  ·  H.264  ·  %d workers\n直链管理页  %s/\n转码任务    %s/tasks\n服务状态    %s/health\n", selected, cfg.Workers, origin, origin, origin)
	if !net.ParseIP(host).IsLoopback() || ln.Addr().(*net.TCPAddr).IP.IsUnspecified() {
		fmt.Println("注意：无身份验证，访问者可以浏览共享目录及生成直链。仅适用于可信网络。")
	}
	app.printShares()
	fmt.Println("按 Ctrl+C 停止。")
	return runHTTP(ctx, ln, app, file)
}
