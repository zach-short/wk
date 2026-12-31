package changeset

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"syscall"
	"time"
)

const (
	Submitted = "submitted"
	Landing   = "landing"
	Refused   = "refused"
	Landed    = "landed"
	Gated     = "gated"
	Failed    = "failed"
)

const queueTailBlock = 4096

// Record is one line of the queue: a changeset at one state. Tree is the submitted tree for the
// record's whole life; Predicted is the merged tree the landing line journals, which is only
// right against the tip it was predicted on (row 4 audit 1, F1). Commit is set on landed,
// Paths on refused (the conflicts) and failed (the paths the gate named), Gate and Reason on
// gated and failed. Review names the changeset's review, which landing.require_review demands.
type Record struct {
	ID        string    `json:"id"`
	State     string    `json:"state"`
	Tree      string    `json:"tree"`
	Predicted string    `json:"predicted,omitempty"`
	Base      string    `json:"base"`
	Message   string    `json:"message"`
	Row       string    `json:"row,omitempty"`
	Workspace string    `json:"workspace"`
	Review    string    `json:"review,omitempty"`
	Commit    string    `json:"commit,omitempty"`
	Paths     []string  `json:"paths,omitempty"`
	Gate      string    `json:"gate,omitempty"`
	Reason    string    `json:"reason,omitempty"`
	At        time.Time `json:"at"`
}

type Queue struct {
	Path string
}

func (q Queue) Append(r Record) error {
	line, err := json.Marshal(r)
	if err != nil {
		return err
	}
	f, err := os.OpenFile(q.Path, os.O_RDWR|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	err = appendQueueLine(f, append(line, '\n'))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func appendQueueLine(f *os.File, line []byte) error {
	if err := lockQueueFile(f); err != nil {
		return err
	}
	if err := settleUnfinishedLine(f); err != nil {
		return err
	}
	if _, err := f.Write(line); err != nil {
		return err
	}
	return f.Sync()
}

func lockQueueFile(f *os.File) error {
	for {
		err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX)
		if err == nil {
			return nil
		}
		if !errors.Is(err, syscall.EINTR) {
			return &fs.PathError{Op: "flock", Path: f.Name(), Err: err}
		}
	}
}

func settleUnfinishedLine(f *os.File) error {
	info, err := f.Stat()
	if err != nil {
		return err
	}
	size := info.Size()
	start, err := finalLineStart(f, size)
	if err != nil || start == size {
		return err
	}
	unfinished := make([]byte, size-start)
	if _, err := f.ReadAt(unfinished, start); err != nil {
		return err
	}
	if _, err := parseQueueLine(unfinished); err != nil {
		return f.Truncate(start)
	}
	_, err = f.Write([]byte{'\n'})
	return err
}

func finalLineStart(f *os.File, size int64) (int64, error) {
	block := make([]byte, min(size, queueTailBlock))
	for end := size; end > 0; {
		block = block[:min(end, queueTailBlock)]
		end -= int64(len(block))
		if _, err := f.ReadAt(block, end); err != nil {
			return 0, err
		}
		if i := bytes.LastIndexByte(block, '\n'); i >= 0 {
			return end + int64(i) + 1, nil
		}
	}
	return 0, nil
}

func parseQueueLine(line []byte) (Record, error) {
	var r Record
	err := json.Unmarshal(line, &r)
	return r, err
}

func (q Queue) Load() ([]Record, error) {
	data, err := readQueueSnapshot(q.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Record
	at := map[string]int{}
	lines := bytes.Split(data, []byte{'\n'})
	for n, line := range lines {
		if len(line) == 0 {
			continue
		}
		r, err := parseQueueLine(line)
		if err != nil {
			if unfinished := n == len(lines)-1; unfinished {
				break
			}
			return nil, fmt.Errorf("%s line %d: %w", q.Path, n+1, err)
		}
		if i, seen := at[r.ID]; seen {
			out[i] = r
			continue
		}
		at[r.ID] = len(out)
		out = append(out, r)
	}
	return out, nil
}

// readQueueSnapshot stops at the size it first saw. Reading on to the end of the file, as
// os.ReadFile does, could join a fragment to the rest of the record that replaced it when an
// Append truncates and writes between two reads.
func readQueueSnapshot(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return nil, err
	}
	data := make([]byte, info.Size())
	n, err := io.ReadFull(f, data)
	if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
		err = nil
	}
	return data[:n], err
}

func NewID(tree, base string, at time.Time) string {
	sum := sha1.Sum([]byte(tree + "\n" + base + "\n" + at.UTC().Format(time.RFC3339Nano)))
	return hex.EncodeToString(sum[:])[:12]
}
