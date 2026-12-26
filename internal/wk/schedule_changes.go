package wk

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
)

type scheduleChanges struct{ done []string }

func (c *scheduleChanges) note(format string, args ...any) {
	c.done = append(c.done, fmt.Sprintf(format, args...))
}

func (c *scheduleChanges) write(path string, body []byte) error {
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, body) {
		return nil
	}
	tmp := path + ".tmp"
	err := os.WriteFile(tmp, body, 0o644)
	if err == nil {
		err = os.Rename(tmp, path)
	}
	if err != nil {
		return errors.Join(err, removeIfThere(tmp))
	}
	c.note("wrote %s", path)
	return nil
}

func (c *scheduleChanges) remove(path string) error {
	err := os.Remove(path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	c.note("removed %s", path)
	return nil
}

// A failed bootout is the usual case for a job that was not loaded, so only a loaded one is noted.
func (c *scheduleChanges) bootout(l Launchd, label string, job launchdJob) {
	target := l.Domain + "/" + label
	err := l.Control("bootout", target)
	if err == nil {
		c.note("unloaded the launchd job %s", target)
		return
	}
	if job.loaded {
		c.note("run launchctl bootout %s, which failed (%v), so that job can still be loaded", target, err)
	}
}

func (c *scheduleChanges) explain(err error) error {
	if err == nil {
		return nil
	}
	if len(c.done) == 0 {
		return fmt.Errorf("%w; wk did not change a launchd job, a plist or the schedule", err)
	}
	return fmt.Errorf("%w; before this error wk had %s; wk made no other change to a launchd job, a plist or the schedule",
		err, strings.Join(c.done, ", and had "))
}
