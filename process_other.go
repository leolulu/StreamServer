//go:build !windows

package main

import (
	"os"
	"os/exec"
	"syscall"
)

func hideConsole(cmd *exec.Cmd) {}
func ownChildren() error        { return nil }
func lockCache(file *os.File) error {
	return syscall.Flock(int(file.Fd()), syscall.LOCK_EX|syscall.LOCK_NB)
}
