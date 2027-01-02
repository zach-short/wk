package gate

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strconv"
	"time"
)

var (
	availableMemory = regexp.MustCompile(`(?m)^MemAvailable:\s+(\d+) kB$`)

	pageSize  = regexp.MustCompile(`page size of (\d+) bytes`)
	pageCount = regexp.MustCompile(`(?m)^Pages (free|inactive|speculative):\s+(\d+)\.`)
)

func FreeMB() (int, error) {
	if runtime.GOOS == "linux" {
		data, err := os.ReadFile("/proc/meminfo")
		if err != nil {
			return 0, err
		}
		return parseMeminfo(string(data))
	}
	out, err := exec.Command("vm_stat").Output()
	if err != nil {
		return 0, fmt.Errorf("vm_stat: %w", err)
	}
	return parseVMStat(string(out))
}

func parseMeminfo(text string) (int, error) {
	m := availableMemory.FindStringSubmatch(text)
	if m == nil {
		return 0, errors.New("/proc/meminfo: no MemAvailable line")
	}
	kib, err := strconv.Atoi(m[1])
	return kib >> 10, err
}

func parseVMStat(text string) (int, error) {
	size := pageSize.FindStringSubmatch(text)
	if size == nil {
		return 0, fmt.Errorf("vm_stat: no page size in the first line")
	}
	bytesPerPage, _ := strconv.Atoi(size[1])
	found := map[string]int{}
	for _, m := range pageCount.FindAllStringSubmatch(text, -1) {
		found[m[1]], _ = strconv.Atoi(m[2])
	}
	pages := 0
	for _, kind := range []string{"free", "inactive", "speculative"} {
		n, ok := found[kind]
		if !ok {
			return 0, fmt.Errorf("vm_stat: no %q pages line", kind)
		}
		pages += n
	}
	return pages * bytesPerPage / (1 << 20), nil
}

func WaitForMemory(min int, sample time.Duration, log io.Writer) error {
	return waitFor(min, sample, log, FreeMB)
}

func waitFor(min int, sample time.Duration, log io.Writer, free func() (int, error)) error {
	start := time.Now()
	for waiting := false; ; waiting = true {
		mb, err := free()
		if err != nil {
			return err
		}
		if mb >= min {
			if waiting {
				_, _ = fmt.Fprintf(log, "gate: %d MB free, resuming after %.0fs\n", mb, time.Since(start).Seconds())
			}
			return nil
		}
		if !waiting {
			_, _ = fmt.Fprintf(log, "gate: %d MB free is under %d MB, waiting\n", mb, min)
		}
		time.Sleep(sample)
	}
}
