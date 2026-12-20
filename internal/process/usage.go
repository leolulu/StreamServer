// Package process manages child processes, resource sampling and file locks.
package process

// Usage is a snapshot of CPU and working set measurements for one encoder.
type Usage struct {
	CPUSeconds  float64 `json:"cpu_seconds"`
	CPUPercent  float64 `json:"cpu_percent"`
	MemoryBytes uint64  `json:"memory_bytes"`
	PeakBytes   uint64  `json:"peak_bytes"`
}
