package sysinfo

import (
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
)

// GPU busy on Linux. There is no single source, so the first reading probes
// what this machine has and later readings reuse it:
//   - NVIDIA: nvidia-smi, which ships with the driver.
//   - AMD: gpu_busy_percent in sysfs (amdgpu driver), readable without privileges.
//   - Anything else (Intel, no GPU): not measured, reads 0.
// With several GPUs the reading is their average.

var (
	gpuOnce  sync.Once
	gpuSmi   string   // path to nvidia-smi, if found
	gpuFiles []string // amdgpu gpu_busy_percent files
)

func probeGPU() {
	if p, err := exec.LookPath("nvidia-smi"); err == nil {
		if _, ok := parseNvidiaSMI(run(p, "--query-gpu=utilization.gpu", "--format=csv,noheader,nounits")); ok {
			gpuSmi = p
			return
		}
	}
	gpuFiles, _ = filepath.Glob("/sys/class/drm/card*/device/gpu_busy_percent")
}

func gpu() float64 {
	gpuOnce.Do(probeGPU)
	if gpuSmi != "" {
		v, _ := parseNvidiaSMI(run(gpuSmi, "--query-gpu=utilization.gpu", "--format=csv,noheader,nounits"))
		return v
	}
	sum, n := 0.0, 0
	for _, f := range gpuFiles {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		if v, err := strconv.ParseFloat(strings.TrimSpace(string(b)), 64); err == nil {
			sum += v
			n++
		}
	}
	if n == 0 {
		return 0
	}
	return sum / float64(n)
}
