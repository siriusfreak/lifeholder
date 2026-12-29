//go:build linux

package parsebox

import (
	"bytes"
	"os"
	"strconv"
	"syscall"
)

// applyLimits sets the worker's hard limits before it reads a file. RLIMIT_DATA, not RLIMIT_AS:
// the Go runtime reserves address space it never touches (PROT_NONE arenas and their metadata),
// which counts toward RLIMIT_AS but not toward RLIMIT_DATA (Linux 4.7+ counts private writable
// mappings), so DATA bounds what the heap can really grow to. Past it the runtime's mmap fails and
// the worker dies with "out of memory"; past RLIMIT_CPU the kernel kills it (soft = hard, so the
// first signal is SIGKILL: Go ignores SIGXCPU).
func applyLimits(l limits) error {
	setMemoryLimit(l)
	set := func(res int, v uint64) error {
		return syscall.Setrlimit(res, &syscall.Rlimit{Cur: v, Max: v})
	}
	if l.DataBytes > 0 && !raceBuild {
		if err := set(syscall.RLIMIT_DATA, uint64(l.DataBytes)); err != nil {
			return err
		}
	}
	if l.CPUSeconds > 0 {
		if err := set(syscall.RLIMIT_CPU, l.CPUSeconds); err != nil {
			return err
		}
	}
	// Should a host OOM kill pick a process, it picks a worker (raising one's own score needs no
	// privilege). A container's own cgroup OOM with memory.oom.group=1 (as on k8s1) kills the
	// whole container regardless: there RLIMIT_DATA and the Runner's worker count are what keep
	// the sum under the pod limit.
	_ = os.WriteFile("/proc/self/oom_score_adj", []byte("1000"), 0)
	// No core dumps, no files written (the root file system is read-only anyway), few descriptors.
	_ = set(syscall.RLIMIT_CORE, 0)
	_ = set(syscall.RLIMIT_FSIZE, 0)
	_ = set(syscall.RLIMIT_NOFILE, 64)
	return nil
}

// peakRSS is this worker's peak resident memory in bytes: VmHWM, which belongs to the worker's
// own address space. (Its rusage would not do: Linux starts it with CLONE_VM|CLONE_VFORK, and
// exec keeps the parent's high-water mark in the child's ru_maxrss.)
func peakRSS() int64 {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return 0
	}
	for line := range bytes.Lines(b) {
		if rest, ok := bytes.CutPrefix(line, []byte("VmHWM:")); ok {
			f := bytes.Fields(rest)
			if len(f) == 0 {
				return 0
			}
			kb, err := strconv.ParseInt(string(f[0]), 10, 64)
			if err != nil {
				return 0
			}
			return kb << 10
		}
	}
	return 0
}
