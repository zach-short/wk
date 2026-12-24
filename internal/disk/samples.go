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
	if err == nil && now.Sub(fi.ModTime()) < sampleEvery {
		return nil
	}
	if err == nil && fi.Size() > samplesMax {
		if err := os.Rename(path, path+".1"); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(f, "%d\t%d\n", now.Unix(), mb)
	return errors.Join(err, f.Close())
}

func (l *Ledger) samples(since time.Time) []sample {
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
			if at := time.Unix(sec, 0); err1 == nil && err2 == nil && !at.Before(since) {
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
