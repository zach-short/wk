package changeset

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"strings"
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
	f, err := os.OpenFile(q.Path, os.O_WRONLY|os.O_APPEND|os.O_CREATE, 0o644)
	if err != nil {
		return err
	}
	if _, err = f.Write(append(line, '\n')); err == nil {
		err = f.Sync()
	}
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}

func (q Queue) Load() ([]Record, error) {
	data, err := os.ReadFile(q.Path)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var out []Record
	at := map[string]int{}
	for n, line := range strings.Split(string(data), "\n") {
		if line == "" {
			continue
		}
		var r Record
		if err := json.Unmarshal([]byte(line), &r); err != nil {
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

func NewID(tree, base string, at time.Time) string {
	sum := sha1.Sum([]byte(tree + "\n" + base + "\n" + at.UTC().Format(time.RFC3339Nano)))
	return hex.EncodeToString(sum[:])[:12]
}
