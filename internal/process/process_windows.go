package process

import (
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

func HideConsole(cmd *exec.Cmd) { cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true} }

// A private, non-inheritable handle lives for exactly the server's lifetime.
// This also stops encoders when the console is closed without a Ctrl+C event.
func OwnChildren() error {
	job, err := windows.CreateJobObject(nil, nil)
	if err != nil {
		return err
	}
	var info windows.JOBOBJECT_EXTENDED_LIMIT_INFORMATION
	// Only the updater explicitly requests breakaway. FFmpeg and FFprobe stay in the job.
	info.BasicLimitInformation.LimitFlags = windows.JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE | windows.JOB_OBJECT_LIMIT_BREAKAWAY_OK
	_, err = windows.SetInformationJobObject(job, windows.JobObjectExtendedLimitInformation,
		uintptr(unsafe.Pointer(&info)), uint32(unsafe.Sizeof(info)))
	if err == nil {
		err = windows.AssignProcessToJobObject(job, windows.CurrentProcess())
	}
	if err != nil {
		windows.CloseHandle(job)
	}
	return err
}

func LockFile(file *os.File) error {
	return windows.LockFileEx(windows.Handle(file.Fd()), windows.LOCKFILE_FAIL_IMMEDIATELY|windows.LOCKFILE_EXCLUSIVE_LOCK, 0, 1, 0, new(windows.Overlapped))
}

var getProcessMemoryInfo = windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

type memoryCounters struct {
	size, faults                                                     uint32
	peakWorkingSet, workingSet                                       uintptr
	peakPaged, paged, peakNonpaged, nonpaged, pageFile, peakPageFile uintptr
}

type Tracker struct {
	handle  windows.Handle
	started time.Time
}

func Track(pid int, started time.Time) Tracker {
	h, _ := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	return Tracker{h, started}
}

func (p *Tracker) Close() {
	if p.handle != 0 {
		windows.CloseHandle(p.handle)
		p.handle = 0
	}
}

func (p *Tracker) Sample() *Usage {
	if p.handle == 0 {
		return nil
	}
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(p.handle, &created, &exited, &kernel, &user) != nil {
		return nil
	}
	asTicks := func(t windows.Filetime) uint64 { return uint64(t.HighDateTime)<<32 | uint64(t.LowDateTime) }
	cpu := float64(asTicks(kernel)+asTicks(user)) / 1e7
	v := &Usage{CPUSeconds: cpu}
	if elapsed := time.Since(p.started).Seconds(); elapsed > 0 {
		v.CPUPercent = min(100, 100*cpu/elapsed/float64(runtime.NumCPU()))
	}
	var m memoryCounters
	m.size = uint32(unsafe.Sizeof(m))
	if ok, _, _ := getProcessMemoryInfo.Call(uintptr(p.handle), uintptr(unsafe.Pointer(&m)), uintptr(m.size)); ok != 0 {
		v.MemoryBytes = uint64(m.workingSet)
		v.PeakBytes = uint64(m.peakWorkingSet)
	}
	return v
}
