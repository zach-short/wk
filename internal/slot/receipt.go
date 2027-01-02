package slot

import (
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
)

const receiptMode fs.FileMode = 0o644

type receipt struct {
	Class       string              `json:"class"`
	Held        bool                `json:"held"`
	Started     bool                `json:"started"`
	Cached      bool                `json:"cached"`
	WaitSeconds float64             `json:"wait_seconds"`
	Blocked     map[blocker]float64 `json:"blocked_seconds"`
	RunSeconds  float64             `json:"run_seconds"`
	Exit        int                 `json:"exit"`
	Signal      *string             `json:"signal"`
	CPUSeconds  *float64            `json:"cpu_seconds"`
	MaxRSSMB    *int                `json:"max_rss_mb"`
	// ProcessesEnded and ProcessesLeft count what the command started and did not stop itself.
	ProcessesEnded int `json:"processes_ended"`
	ProcessesLeft  int `json:"processes_left"`
}

func (r *runner) receiptPath() string {
	if filepath.IsAbs(r.opts.Receipt) {
		return r.opts.Receipt
	}
	return filepath.Join(r.dir, r.opts.Receipt)
}

// removeReceipt makes a receipt found after the run belong to this run. A failure is left to
// writeReceipt, which reports the path once.
func (r *runner) removeReceipt() {
	if r.opts.Receipt == "" {
		return
	}
	if fi, err := os.Lstat(r.receiptPath()); err == nil && fi.Mode().IsRegular() {
		_ = os.Remove(r.receiptPath())
	}
}

func (r *runner) receipt(o outcome) receipt {
	rc := receipt{
		Class: r.opts.Class, Held: r.heldAPlace, Started: r.startedChild, Cached: r.cachedHit,
		WaitSeconds: r.totalWait().Seconds(), Blocked: r.clock.seconds(), RunSeconds: r.ran.Seconds(), Exit: o.code,
		CPUSeconds: r.usage.cpuSeconds(), MaxRSSMB: r.usage.maxRSSMB(),
		ProcessesEnded: r.own.ended, ProcessesLeft: len(r.own.left),
	}
	if o.signal != 0 {
		name := o.String()
		rc.Signal = &name
	}
	return rc
}

func (r *runner) writeReceipt(o outcome) {
	if r.opts.Receipt == "" {
		return
	}
	if err := replaceRegularFile(r.receiptPath(), r.receipt(o)); err != nil {
		r.say("cannot write receipt %s: %v", r.opts.Receipt, err)
	}
}

// replaceRegularFile checks first because a rename would replace a link, pipe or socket.
func replaceRegularFile(path string, rc receipt) error {
	fi, err := os.Lstat(path)
	if err == nil && !fi.Mode().IsRegular() {
		return errors.New("not a regular file")
	}
	data, err := json.Marshal(rc)
	if err != nil {
		return err
	}
	return writeAtomic(path, append(data, '\n'), receiptMode)
}
