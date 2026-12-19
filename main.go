package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"runtime"
)

func main() {
	if err := start(); err != nil {
		log.Fatal(err)
	}
}

func start() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	dir := filepath.Dir(exe)
	conf := flag.String("config", filepath.Join(dir, "config.toml"), "配置文件")
	listen := flag.String("listen", "", "临时覆盖监听地址")
	encoder := flag.String("encoder", "", "临时覆盖编码器")
	cache := flag.String("cache", filepath.Join(dir, "cache"), "片段缓存目录")
	flag.Parse()
	configPath, err := filepath.Abs(*conf)
	if err != nil {
		return err
	}
	file := &localConfig{path: configPath, listen: *listen, encoder: *encoder}
	file.applied, err = os.ReadFile(configPath)
	if err != nil {
		return err
	}
	cfg, err := file.decode(file.applied)
	if err != nil {
		return err
	}
	suffix := ""
	if runtime.GOOS == "windows" {
		suffix = ".exe"
	}
	ffmpeg := filepath.Join(dir, "ffmpeg"+suffix)
	ffprobe := filepath.Join(dir, "ffprobe"+suffix)
	for _, tool := range []string{ffmpeg, ffprobe} {
		if _, err := os.Stat(tool); err != nil {
			return err
		}
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	if err := ownChildren(); err != nil {
		log.Printf("Windows 子进程保护不可用，请用 Ctrl+C 停止服务：%v", err)
	}
	selected, err := detectEncoder(ctx, ffmpeg, cfg.Encoder)
	if err != nil {
		return err
	}
	ln, err := listenHTTP(cfg.Listen)
	if err != nil {
		return err
	}
	defer ln.Close()
	cacheDir, err := filepath.Abs(*cache)
	if err != nil {
		return err
	}
	disk, err := openCache(cacheDir, cfg.CacheMiB<<20)
	if err != nil {
		return err
	}
	defer disk.close()
	jobs := newScheduler(ctx, disk, ffmpeg, selected, cfg.Encoder == "auto", cfg.Workers)
	defer jobs.close()
	app := newServer(cfg, jobs, ffprobe)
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
