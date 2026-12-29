package update

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/windows"
)

// Start runs after binding the listener, opening the cache and starting HTTP.
// A restarted instance acknowledges only this launch and never prompts again on rollback.
func Start(ctx context.Context, stop context.CancelFunc, exe, version, ready string, skip bool) error {
	if ready != "" {
		if err := signalReady(ready); err != nil {
			return err
		}
	}
	go func() {
		// The helper still holds the workspace lock until it sees our acknowledgement.
		for i := 0; !cleanup(exe) && ready != "" && i < 50; i++ {
			time.Sleep(100 * time.Millisecond)
		}
		if skip || ready != "" || ctx.Err() != nil {
			return
		}
		r := checkForUpdate(ctx, version, latestReleaseURL, os.Stdout)
		if r == nil || ctx.Err() != nil {
			return
		}
		a, ok := r.windowsAsset()
		if !ok || !interactive() {
			fmt.Println("请从发布页面手动下载更新。")
			return
		}
		if !confirm(version, r.Tag, a.Size) || ctx.Err() != nil {
			return
		}
		if err := prepare(ctx, exe, r.Tag, a); err != nil {
			if ctx.Err() == nil {
				fmt.Printf("更新未完成，继续运行当前版本。请稍后重试或从发布页面手动下载。原因：%v\n", err)
			}
			return
		}
		fmt.Println("更新已就绪，正在停止串流并重启…")
		stop()
	}()
	return nil
}

func interactive() bool {
	var session, mode uint32
	var si windows.StartupInfo
	return windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &session) == nil && session != 0 &&
		windows.GetStartupInfo(&si) == nil && (si.Flags&windows.STARTF_USESHOWWINDOW == 0 || si.ShowWindow != windows.SW_HIDE) &&
		windows.GetConsoleMode(windows.Handle(os.Stdin.Fd()), &mode) == nil &&
		windows.GetConsoleMode(windows.Handle(os.Stdout.Fd()), &mode) == nil
}

func confirm(current, next string, size int64) bool {
	msg := fmt.Sprintf("当前版本    %s\r\n最新版本    %s\r\n下载大小    %.1f MB\r\n\r\n"+
		"点击“确定”下载更新。安装时会重启服务，中断正在进行的串流和转码。\r\n"+
		"个人配置和媒体文件会保留。点击“取消”继续使用当前版本。", current, next, float64(size)/(1<<20))
	result, err := windows.MessageBox(0, windows.StringToUTF16Ptr(msg), windows.StringToUTF16Ptr("StreamServer 发现新版本"),
		windows.MB_OKCANCEL|windows.MB_ICONINFORMATION|windows.MB_DEFBUTTON2|windows.MB_SETFOREGROUND)
	return err == nil && result == 1 // IDOK
}

func prepare(ctx context.Context, exe, version string, a asset) error {
	lock, err := createWorkspace(exe)
	if err != nil {
		return fmt.Errorf("无法创建更新目录，请检查写入权限或是否有更新正在进行（%w）", err)
	}
	defer func() {
		lock.Close()
		cleanup(exe) // A successful handoff leaves the helper holding the same exclusive handle.
	}()

	url := fmt.Sprintf("%s/assets/%d", releasesAPI, a.ID)
	data, err := download(ctx, githubClient(), url, a, os.Stdout)
	if err != nil {
		return err
	}
	dir := workspace(exe)
	digest, err := extractExecutable(data, filepath.Join(dir, "new.exe"))
	if err != nil {
		return err
	}
	helper := filepath.Join(dir, "updater.exe")
	if _, err := copyExecutable(exe, helper); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return handoff(ctx, helper, lock, version, digest, os.Args[1:])
}
