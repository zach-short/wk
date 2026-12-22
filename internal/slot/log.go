package slot

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/zach-short/wk/internal/flock"
)

const (
	runsLog   = "runs.log"
	errorsLog = "errors.log"
)

// logTimeLayout starts every log line, so ReadStatus can count the lines of the last 24 hours
// in any log of the slots directory, whoever wrote them.
const logTimeLayout = time.RFC3339

// appendLog stamps line with the time and appends it to <dir>/<name> in a single write, so the
// lines of concurrent runs never interleave. A log over logMax moves to <name>.1, so the pair
// never holds more than twice that.
func appendLog(dir, name, line string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	if fi, err := os.Stat(filepath.Join(dir, name)); err == nil && fi.Size() > logMax {
		if err := rotate(dir, name); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(time.Now().Format(logTimeLayout) + "\t" + oneLine(line) + "\n")
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

// logMax keeps about two months of runs.log in each half at the rate of December 2026.
const logMax = 16 << 20

// rotate checks the size again under a lock. Without it, two runs that both saw a full log would
// rename twice, and the second rename would replace the old half with a nearly empty one.
func rotate(dir, name string) error {
	lock, err := flock.Take(filepath.Join(dir, "rotate.lock"), true, nil)
	if err != nil {
		return err
	}
	path := filepath.Join(dir, name)
	if fi, statErr := os.Stat(path); statErr == nil && fi.Size() > logMax {
		err = os.Rename(path, path+".1")
	}
	return errors.Join(err, lock.Release())
}

// readLog returns the older half first.
func readLog(path string) ([]string, error) {
	old, err := readLines(path + ".1")
	if err != nil {
		return nil, err
	}
	lines, err := readLines(path)
	return append(old, lines...), err
}

func oneLine(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}
