// Command streamserver serves local video as on-demand HLS streams.
package main

import (
	"context"
	"flag"
	"log"
	"os"
	"os/signal"
	"path/filepath"

	"streamserver/internal/server"
)

// Release builds set this to the Git tag with -ldflags -X.
var version = "dev"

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

	opts := server.Options{BinDir: dir, Version: version}
	flag.StringVar(&opts.ConfigPath, "config", filepath.Join(dir, "config.toml"), "配置文件")
	flag.StringVar(&opts.Listen, "listen", "", "临时覆盖监听地址")
	flag.StringVar(&opts.Encoder, "encoder", "", "临时覆盖编码器")
	flag.StringVar(&opts.CacheDir, "cache", filepath.Join(dir, "cache"), "片段缓存目录")
	flag.BoolVar(&opts.NoUpdateCheck, "no-update-check", false, "启动时跳过 GitHub 更新检查")
	flag.Parse()

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	return server.Run(ctx, opts)
}
