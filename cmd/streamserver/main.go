// Command streamserver serves local video as on-demand HLS streams.
package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"os"
	"os/signal"
	"path/filepath"

	"streamserver/internal/server"
	"streamserver/internal/update"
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
	args := os.Args[1:]
	if len(args) > 0 && args[0] == "--update-mode" {
		return update.Install(exe, version, args[1:])
	}
	var ready string
	if len(args) >= 3 && args[0] == "--update-start" {
		if args[2] != version {
			return fmt.Errorf("更新版本不匹配，期望 %s，实际 %s", args[2], version)
		}
		ready, args = args[1], args[3:]
	}

	opts := server.Options{BinDir: dir, Version: version}
	flag.StringVar(&opts.ConfigPath, "config", filepath.Join(dir, "config.toml"), "配置文件")
	flag.StringVar(&opts.Listen, "listen", "", "临时覆盖监听地址")
	flag.StringVar(&opts.Encoder, "encoder", "", "临时覆盖编码器")
	flag.StringVar(&opts.CacheDir, "cache", filepath.Join(dir, "cache"), "片段缓存目录")
	skip := flag.Bool("no-update-check", false, "启动时跳过 GitHub 更新检查")
	if err := flag.CommandLine.Parse(args); err != nil {
		return err
	}

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt)
	defer cancel()
	opts.Ready = func() error {
		return update.Start(ctx, cancel, exe, version, ready, *skip)
	}
	return server.Run(ctx, opts)
}
