package update

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

// Install runs only in the temporary copy. It has no network work, user
// interaction or retry loop that could keep it alive after the server exits.
func Install(helper, current string, args []string) error {
	watchdog := time.AfterFunc(time.Minute, func() { os.Exit(1) })
	defer watchdog.Stop()
	if len(args) < 5 {
		return errors.New("更新交接参数不完整")
	}
	parent, err := parseHandle(args[1])
	if err != nil {
		return err
	}
	defer windows.CloseHandle(parent)
	approved, err := parseHandle(args[2])
	if err != nil {
		return err
	}
	defer windows.CloseHandle(approved)
	target, err := parentExecutable(parent, helper)
	if err != nil {
		return err
	}
	version, hash := args[3], args[4]
	dir := filepath.Dir(helper)
	backup, staged := filepath.Join(dir, "old.exe"), filepath.Join(dir, "new.exe")
	oldHash, err := copyExecutable(target, backup)
	if err != nil {
		return err
	}
	if err := verifyFile(helper, oldHash); err != nil {
		return err
	}
	if err := verifyFile(staged, hash); err != nil {
		return err
	}
	if err := signalReady(args[0]); err != nil {
		return err
	}
	if err := waitForExit(parent, approved, 15*time.Second); err != nil {
		return err
	}
	return replaceAndRestart(target, staged, backup, current, version, hash, args[5:])
}

// Only the parent image can be replaced. Never take a destination path from
// a downloaded file, command line or stale workspace.
func parentExecutable(parent windows.Handle, helper string) (string, error) {
	pid, err := windows.GetProcessId(parent)
	if err != nil || int(pid) != os.Getppid() {
		return "", errors.New("无法确认更新发起进程")
	}
	buf := make([]uint16, 32768)
	n := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(parent, 0, &buf[0], &n); err != nil {
		return "", err
	}
	target := windows.UTF16ToString(buf[:n])
	if !strings.EqualFold(filepath.Join(workspace(target), "updater.exe"), helper) {
		return "", errors.New("更新程序位置不正确")
	}
	return target, nil
}

func waitForExit(parent, approved windows.Handle, timeout time.Duration) error {
	if state, err := windows.WaitForSingleObject(parent, uint32(timeout.Milliseconds())); err != nil || state != windows.WAIT_OBJECT_0 {
		return errors.New("旧程序未按时退出，已取消更新")
	}
	if state, err := windows.WaitForSingleObject(approved, 0); err != nil || state != windows.WAIT_OBJECT_0 {
		return errors.New("旧程序未确认交接，已取消更新")
	}
	return nil
}

func verifyFile(path, expected string) error {
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return err
	}
	if fmt.Sprintf("%x", h.Sum(nil)) != expected {
		return errors.New("更新文件已改变，校验失败")
	}
	return nil
}

// Both files are on the installation volume. Keep the old path populated
// during replacement, allowing a short delay for Windows to release the EXE.
func replace(src, dst string) error {
	for i := 0; ; i++ {
		err := os.Rename(src, dst)
		if i >= 15 || (!errors.Is(err, windows.ERROR_SHARING_VIOLATION) && !errors.Is(err, windows.ERROR_ACCESS_DENIED)) {
			return err
		}
		time.Sleep(100 * time.Millisecond)
	}
}

func replaceAndRestart(target, staged, backup, current, next, hash string, args []string) error {
	restart := func(version string) error {
		return launch(target, "--update-start", append([]string{version}, args...), 35*time.Second)
	}
	fmt.Println("正在安装更新…")
	err := verifyFile(staged, hash)
	if err == nil {
		err = replace(staged, target)
	}
	if err == nil {
		err = restart(next)
		if err == nil {
			fmt.Printf("已更新到 %s。\n", next)
			return nil
		}
		if restoreErr := replace(backup, target); restoreErr != nil {
			return fmt.Errorf("新版启动失败（%v），无法恢复旧版，请保留备份 %s（%w）", err, backup, restoreErr)
		}
	}
	fmt.Printf("更新未完成（%v），正在重新启动 %s…\n", err, current)
	return restart(current)
}
