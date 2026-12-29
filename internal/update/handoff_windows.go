package update

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"strconv"
	"syscall"
	"time"

	"golang.org/x/sys/windows"
)

// Handles are explicitly inherited, never looked up by a public name.
func handleArg(h windows.Handle) string { return strconv.FormatUint(uint64(h), 10) }

func parseHandle(s string) (windows.Handle, error) {
	n, err := strconv.ParseUint(s, 10, strconv.IntSize)
	if err != nil || n == 0 {
		return 0, errors.New("更新交接参数无效")
	}
	return windows.Handle(n), nil
}

func signalReady(arg string) error {
	h, err := parseHandle(arg)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(h)
	return windows.SetEvent(h)
}

func handoff(ctx context.Context, helper string, lock *os.File, version, digest string, args []string) error {
	parent, err := windows.OpenProcess(windows.SYNCHRONIZE|windows.PROCESS_QUERY_LIMITED_INFORMATION, true, windows.GetCurrentProcessId())
	if err != nil {
		return err
	}
	defer windows.CloseHandle(parent)
	approved, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(approved)
	params := []string{handleArg(parent), handleArg(approved), version, digest}
	err = launch(helper, "--update-mode", append(params, args...), 10*time.Second,
		parent, approved, windows.Handle(lock.Fd()))
	runtime.KeepAlive(lock)
	if err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// A crash or cancellation before this point must never install anything.
	return windows.SetEvent(approved)
}

// Wait for either an acknowledgement from this exact process or its exit.
// Only terminate our own unresponsive child, never a process found by name.
func launch(exe, mode string, args []string, timeout time.Duration, handles ...windows.Handle) error {
	ready, err := windows.CreateEvent(nil, 1, 0, nil)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(ready)
	attr := &syscall.SysProcAttr{}
	if mode == "--update-mode" {
		attr.CreationFlags = windows.CREATE_BREAKAWAY_FROM_JOB
	}
	for _, h := range append(handles, ready) {
		if err := windows.SetHandleInformation(h, windows.HANDLE_FLAG_INHERIT, windows.HANDLE_FLAG_INHERIT); err != nil {
			return err
		}
		attr.AdditionalInheritedHandles = append(attr.AdditionalInheritedHandles, syscall.Handle(h))
	}
	cmd := exec.Command(exe, append([]string{mode, handleArg(ready)}, args...)...)
	cmd.SysProcAttr = attr
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		return err
	}
	proc, err := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(cmd.Process.Pid))
	if err == nil {
		defer windows.CloseHandle(proc)
		var state uint32
		state, err = windows.WaitForMultipleObjects([]windows.Handle{proc, ready}, false, uint32(timeout.Milliseconds()))
		switch state {
		case windows.WAIT_OBJECT_0 + 1:
			cmd.Process.Release()
			return nil
		case windows.WAIT_OBJECT_0:
			cmd.Wait()
			return errors.New("程序未就绪就已退出")
		case uint32(windows.WAIT_TIMEOUT):
			err = errors.New("等待程序启动超时")
		}
	}
	cmd.Process.Kill()
	cmd.Wait()
	return fmt.Errorf("无法完成更新交接（%w）", err)
}
