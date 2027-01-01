package disk

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	sampleEvery = 30 * time.Second
	// samplesMax is about 2 MB of lines, a week at one line every 30 seconds.
	samplesMax = 2 << 20
)

type sample struct {
	at time.Time
	mb int
}

func (l *Ledger) samplesPath() string { return filepath.Join(l.cfg.Dir, "free.tsv") }

// note records a free-space reading, so a forecast can say how fast the disk fills. The caller
// holds the ledger lock.
func (l *Ledger) note(mb int, now time.Time) error {
	path := l.samplesPath()
	fi, err := os.Stat(path)
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	if err == nil {
		if age := now.Sub(fi.ModTime()); age >= 0 && age < sampleEvery {
			return nil
		}
	}
	if err == nil && fi.Size() > samplesMax {
		if err := os.Rename(path, path+".1"); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_RDWR, 0o644)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "%s%d\t%d\n", endOfCutLine(f), now.Unix(), mb)
	return errors.Join(err, f.Close())
}

// endOfCutLine closes a line that a crash or a full disk cut short, in a way that samples cannot
// read as a number: the first digits of a reading are a wrong reading.
func endOfCutLine(f *os.File) string {
	fi, err := f.Stat()
	if err != nil || fi.Size() == 0 {
		return ""
	}
	last := make([]byte, 1)
	if _, err := f.ReadAt(last, fi.Size()-1); err != nil || last[0] == '\n' {
		return ""
	}
	return "\tcut\n"
}

// samples leaves out a line from after now, which a wrong clock wrote.
func (l *Ledger) samples(since, now time.Time) []sample {
	var out []sample
	for _, path := range []string{l.samplesPath() + ".1", l.samplesPath()} {
		data, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			a, b, _ := strings.Cut(line, "\t")
			sec, err1 := strconv.ParseInt(a, 10, 64)
			mb, err2 := strconv.Atoi(b)
			if at := time.Unix(sec, 0); err1 == nil && err2 == nil && !at.Before(since) && !at.After(now) {
				out = append(out, sample{at, mb})
			}
		}
	}
	return out
}

// written adds up the falls between readings and leaves out the rises. A cleanup during the hour
// would otherwise hide how fast the jobs write.
func written(s []sample) (mb int, span time.Duration) {
	for i := 1; i < len(s); i++ {
		mb += max(0, s[i-1].mb-s[i].mb)
	}
	if len(s) > 1 {
		span = s[len(s)-1].at.Sub(s[0].at)
	}
	return mb, span
}
