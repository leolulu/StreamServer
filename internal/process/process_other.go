//go:build !windows

package process

import (
	"os"
	"os/exec"
	"syscall"
	"time"
)

func HideConsole(cmd *exec.Cmd) {}
func OwnChildren() error        { return nil }
func LockFile(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}

type Tracker struct{}

func Track(_ int, _ time.Time) Tracker { return Tracker{} }
func (*Tracker) Close()                {}
func (*Tracker) Sample() *Usage        { return nil }
