package main

import (
	"runtime"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

var getProcessMemoryInfo = windows.NewLazySystemDLL("kernel32.dll").NewProc("K32GetProcessMemoryInfo")

type memoryCounters struct {
	size, faults                                                     uint32
	peakWorkingSet, workingSet                                       uintptr
	peakPaged, paged, peakNonpaged, nonpaged, pageFile, peakPageFile uintptr
}

type processUsage struct {
	handle  windows.Handle
	started time.Time
}

func trackProcess(pid int, started time.Time) processUsage {
	h, _ := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, uint32(pid))
	return processUsage{h, started}
}
func (p *processUsage) close() {
	if p.handle != 0 {
		windows.CloseHandle(p.handle)
		p.handle = 0
	}
}

func (p *processUsage) sample() *usageView {
	if p.handle == 0 {
		return nil
	}
	var created, exited, kernel, user windows.Filetime
	if windows.GetProcessTimes(p.handle, &created, &exited, &kernel, &user) != nil {
		return nil
	}
	asTicks := func(t windows.Filetime) uint64 { return uint64(t.HighDateTime)<<32 | uint64(t.LowDateTime) }
	cpu := float64(asTicks(kernel)+asTicks(user)) / 1e7
	v := &usageView{CPUSeconds: cpu}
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
