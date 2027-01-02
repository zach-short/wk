package proctree

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sys/unix"
)

// ticksPerSecond is USER_HZ, which the kernel fixes at 100 for what it prints in /proc.
const ticksPerSecond = 100

// System is the process table in /proc.
type System struct{}

func (System) Processes() ([]Process, error) {
	boot, err := bootTime()
	if err != nil {
		return nil, err
	}
	names, err := filepath.Glob("/proc/[0-9]*")
	if err != nil {
		return nil, err
	}
	out := make([]Process, 0, len(names))
	for _, name := range names {
		pid, err := strconv.Atoi(filepath.Base(name))
		if err != nil {
			continue
		}
		p, err := readProcess(pid, boot)
		if isGone(err) {
			continue
		}
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, nil
}

// Find reads the row of one process. ok is false when there is no such process.
func Find(pid int) (p Process, ok bool) {
	boot, err := bootTime()
	if err != nil {
		return Process{}, false
	}
	p, err = readProcess(pid, boot)
	return p, err == nil
}

func (System) Environ(pid int) ([]string, error) {
	raw, err := os.ReadFile(fmt.Sprintf("/proc/%d/environ", pid))
	if err != nil || len(raw) == 0 {
		return nil, err
	}
	return strings.Split(strings.TrimSuffix(string(raw), "\x00"), "\x00"), nil
}

func (System) Session(pid int) (int, error) { return unix.Getsid(pid) }

func (System) Signal(pid int, sig syscall.Signal) error { return unix.Kill(pid, sig) }

func isGone(err error) bool {
	return errors.Is(err, fs.ErrNotExist) || errors.Is(err, unix.ESRCH)
}

func bootTime() (time.Time, error) {
	data, err := os.ReadFile("/proc/stat")
	if err != nil {
		return time.Time{}, err
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		if value, ok := strings.CutPrefix(line, "btime "); ok {
			seconds, err := strconv.ParseInt(value, 10, 64)
			return time.Unix(seconds, 0), err
		}
	}
	return time.Time{}, errors.New("/proc/stat: no btime line")
}

func readProcess(pid int, boot time.Time) (Process, error) {
	dir := fmt.Sprintf("/proc/%d", pid)
	data, err := os.ReadFile(dir + "/stat")
	if err != nil {
		return Process{}, err
	}
	var owner unix.Stat_t
	if err := unix.Stat(dir, &owner); err != nil {
		return Process{}, &os.PathError{Op: "stat", Path: dir, Err: err}
	}
	p, err := parseStat(data, boot)
	if err != nil {
		return Process{}, fmt.Errorf("%s/stat: %w", dir, err)
	}
	p.UID = int(owner.Uid)
	return p, nil
}

// parseStat never sets Traced: Linux shows the real parent of a process under a debugger.
func parseStat(stat []byte, boot time.Time) (Process, error) {
	open, end := bytes.IndexByte(stat, '('), bytes.LastIndexByte(stat, ')')
	if open < 0 || end < open {
		return Process{}, errors.New("no program name")
	}
	fields := strings.Fields(string(stat[end+1:]))
	if len(fields) < 20 {
		return Process{}, errors.New("cut short")
	}
	pid, pidErr := strconv.Atoi(strings.TrimSpace(string(stat[:open])))
	ppid, ppidErr := strconv.Atoi(fields[1])
	ticks, ticksErr := strconv.ParseInt(fields[19], 10, 64)
	if err := errors.Join(pidErr, ppidErr, ticksErr); err != nil {
		return Process{}, err
	}
	return Process{
		PID:    pid,
		PPID:   ppid,
		Start:  boot.Add(time.Duration(ticks) * (time.Second / ticksPerSecond)),
		Name:   string(stat[open+1 : end]),
		Zombie: fields[0] == "Z" || fields[0] == "X",
	}, nil
}
