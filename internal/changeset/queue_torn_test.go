package changeset

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"
)

const tornFragment = `{"id":"bbb","sta`

func tornRecord(id string) Record {
	return Record{ID: id, State: Submitted, Tree: "tree-" + id, Base: "base", Message: "message " + id,
		Workspace: "ws", At: time.Date(2026, 12, 31, 0, 0, 0, 0, time.UTC)}
}

func tornJSON(t *testing.T, r Record) string {
	t.Helper()
	line, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	return string(line)
}

func tornLine(t *testing.T, id string) string {
	t.Helper()
	return tornJSON(t, tornRecord(id)) + "\n"
}

func tornQueue(t *testing.T, content string) Queue {
	t.Helper()
	q := Queue{Path: filepath.Join(t.TempDir(), "queue.jsonl")}
	if err := os.WriteFile(q.Path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
	return q
}

func tornAppend(t *testing.T, q Queue, id string) {
	t.Helper()
	if err := q.Append(tornRecord(id)); err != nil {
		t.Fatalf("Append %s: %v", id, err)
	}
}

func tornWantContent(t *testing.T, q Queue, want string) {
	t.Helper()
	got, err := os.ReadFile(q.Path)
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != want {
		t.Fatalf("queue file is %d bytes, want %d\ngot tail  %q\nwant tail %q",
			len(got), len(want), tornTail(string(got)), tornTail(want))
	}
}

func tornTail(s string) string {
	return s[max(0, len(s)-300):]
}

func tornWantIDs(t *testing.T, q Queue, want ...string) []Record {
	t.Helper()
	records, err := q.Load()
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	got := make([]string, len(records))
	for i, r := range records {
		got[i] = r.ID
	}
	if strings.Join(got, " ") != strings.Join(want, " ") {
		t.Fatalf("Load returned %q, want %q", got, want)
	}
	return records
}

func TestTornQueueLoadSkipsTheUnfinishedLine(t *testing.T) {
	complete := tornLine(t, "aaa") + tornLine(t, "abb")
	record := tornJSON(t, tornRecord("bbb"))
	for _, cut := range []int{1, 2, len(tornFragment), len(record) - 1} {
		t.Run(fmt.Sprint(cut), func(t *testing.T) {
			q := tornQueue(t, complete+record[:cut])
			tornWantIDs(t, q, "aaa", "abb")
			tornWantContent(t, q, complete+record[:cut])
		})
	}
}

func TestTornQueueLoadKeepsAnUnfinishedCompleteRecord(t *testing.T) {
	content := tornLine(t, "aaa") + tornJSON(t, tornRecord("bbb"))
	q := tornQueue(t, content)
	records := tornWantIDs(t, q, "aaa", "bbb")
	if got, want := tornJSON(t, records[1]), tornJSON(t, tornRecord("bbb")); got != want {
		t.Fatalf("unfinished record is %s, want %s", got, want)
	}
	tornWantContent(t, q, content)
}

func TestTornQueueAppendReplacesTheFragment(t *testing.T) {
	q := tornQueue(t, "")
	tornAppend(t, q, "aaa")
	f, err := os.OpenFile(q.Path, os.O_WRONLY|os.O_APPEND, 0)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.WriteString(tornFragment); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	tornAppend(t, q, "ccc")
	tornWantContent(t, q, tornLine(t, "aaa")+tornLine(t, "ccc"))
	tornWantIDs(t, q, "aaa", "ccc")
}

func TestTornQueueAppendDropsCompleteJSONThatIsNoRecord(t *testing.T) {
	q := tornQueue(t, tornLine(t, "aaa")+`{"id":7}`)
	tornWantIDs(t, q, "aaa")
	tornAppend(t, q, "ccc")
	tornWantContent(t, q, tornLine(t, "aaa")+tornLine(t, "ccc"))
}

func TestTornQueueAppendFinishesACompleteRecord(t *testing.T) {
	for _, before := range []string{"", tornLine(t, "aaa")} {
		q := tornQueue(t, before+tornJSON(t, tornRecord("bbb")))
		tornAppend(t, q, "ccc")
		tornWantContent(t, q, before+tornLine(t, "bbb")+tornLine(t, "ccc"))
	}
}

func TestTornQueueFileOfOnlyAFragment(t *testing.T) {
	q := tornQueue(t, tornFragment)
	tornWantIDs(t, q)
	tornAppend(t, q, "ccc")
	tornWantContent(t, q, tornLine(t, "ccc"))
	tornWantIDs(t, q, "ccc")
}

func TestTornQueueFinalLineLongerThanOneReadBlock(t *testing.T) {
	long := tornRecord("bbb")
	long.Message = strings.Repeat("m", 200<<10)
	record := tornJSON(t, long)
	for _, before := range []string{"", tornLine(t, "aaa")} {
		ids := []string{"aaa"}
		if before == "" {
			ids = nil
		}
		q := tornQueue(t, before+record[:len(record)-1])
		tornWantIDs(t, q, ids...)
		tornAppend(t, q, "ccc")
		tornWantContent(t, q, before+tornLine(t, "ccc"))

		q = tornQueue(t, before+record)
		tornWantIDs(t, q, append(ids, "bbb")...)
		tornAppend(t, q, "ccc")
		tornWantContent(t, q, before+record+"\n"+tornLine(t, "ccc"))
	}
}

func TestTornQueueFragmentAtReadBlockEdges(t *testing.T) {
	before := tornLine(t, "aaa")
	for _, block := range []int{4 << 10, 8 << 10, 64 << 10} {
		for size := block - 2; size <= block+2; size++ {
			fragment := tornFragment + strings.Repeat("x", size-len(tornFragment))
			q := tornQueue(t, before+fragment)
			tornWantIDs(t, q, "aaa")
			tornAppend(t, q, "ccc")
			tornWantContent(t, q, before+tornLine(t, "ccc"))
		}
	}
}

func TestTornQueueCorruptFinishedLineStaysAnError(t *testing.T) {
	for name, content := range map[string]string{
		"last":             tornLine(t, "aaa") + tornFragment + "\n",
		"middle":           tornLine(t, "aaa") + tornFragment + "\n" + tornLine(t, "ddd"),
		"before fragment":  tornLine(t, "aaa") + tornFragment + "\n" + tornFragment,
		"joined by a tear": tornLine(t, "aaa") + tornFragment + tornLine(t, "ddd"),
	} {
		t.Run(name, func(t *testing.T) {
			q := tornQueue(t, content)
			wantLineTwo := func() {
				t.Helper()
				if records, err := q.Load(); err == nil || !strings.Contains(err.Error(), "line 2") {
					t.Fatalf("Load returned %d records and %v, want an error that names line 2", len(records), err)
				}
			}
			wantLineTwo()
			tornAppend(t, q, "ccc")
			finished := content[:strings.LastIndex(content, "\n")+1]
			tornWantContent(t, q, finished+tornLine(t, "ccc"))
			wantLineTwo()
		})
	}
}

func TestTornQueueConcurrentAppendsKeepEveryRecord(t *testing.T) {
	const writers, each = 16, 20
	q := tornQueue(t, tornLine(t, "aaa")+tornFragment)
	errs := make(chan error, writers*each)
	var wg sync.WaitGroup
	for w := range writers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			own := Queue{Path: q.Path}
			for i := range each {
				errs <- own.Append(tornRecord(fmt.Sprintf("w%d-%d", w, i)))
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	records, err := q.Load()
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	for _, r := range records {
		seen[r.ID] = true
	}
	for w := range writers {
		for i := range each {
			if id := fmt.Sprintf("w%d-%d", w, i); !seen[id] {
				t.Errorf("record %s is lost", id)
			}
		}
	}
	data, err := os.ReadFile(q.Path)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := bytes.Count(data, []byte("\n")), 1+writers*each; got != want || len(records) != want {
		t.Fatalf("%d lines and %d records, want %d of each", got, len(records), want)
	}
}

func TestTornQueueAppendWaitsForTheLockAndLoadDoesNot(t *testing.T) {
	content := tornLine(t, "aaa") + tornFragment
	q := tornQueue(t, content)
	holder, err := os.Open(q.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = holder.Close() }()
	if err := syscall.Flock(int(holder.Fd()), syscall.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- q.Append(tornRecord("ccc")) }()
	select {
	case err := <-done:
		t.Fatalf("Append returned %v while another handle held the lock", err)
	case <-time.After(200 * time.Millisecond):
	}
	tornWantContent(t, q, content)
	tornWantIDs(t, q, "aaa")
	if err := holder.Close(); err != nil {
		t.Fatal(err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("Append still waits after the lock was released")
	}
	tornWantContent(t, q, tornLine(t, "aaa")+tornLine(t, "ccc"))
}

func TestTornQueueAppendReleasesTheLock(t *testing.T) {
	q := tornQueue(t, "")
	tornAppend(t, q, "aaa")
	f, err := os.Open(q.Path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()
	if err := syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		t.Fatalf("lock after Append: %v", err)
	}
}

func TestTornQueueAppendReadsOnlyTheTail(t *testing.T) {
	const size = 4 << 20
	line := tornLine(t, "aaa")
	q := tornQueue(t, strings.Repeat(line, size/len(line))+tornFragment)
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	tornAppend(t, q, "ccc")
	runtime.ReadMemStats(&after)
	if used := after.TotalAlloc - before.TotalAlloc; used > size/32 {
		t.Fatalf("Append allocated %d bytes for a %d byte queue", used, size)
	}
	tornWantIDs(t, q, "aaa", "ccc")
}

func TestTornQueueAppendReturnsWriteAndSyncErrors(t *testing.T) {
	if runtime.GOOS != "linux" {
		t.Skip("needs the Linux behavior of /dev/full and /dev/null")
	}
	if err := (Queue{Path: "/dev/full"}).Append(tornRecord("aaa")); !errors.Is(err, syscall.ENOSPC) {
		t.Errorf("failed write returned %v, want ENOSPC", err)
	}
	if err := (Queue{Path: "/dev/null"}).Append(tornRecord("aaa")); !errors.Is(err, syscall.EINVAL) {
		t.Errorf("failed sync returned %v, want EINVAL", err)
	}
}

func TestTornQueueMissingFileIsEmpty(t *testing.T) {
	q := Queue{Path: filepath.Join(t.TempDir(), "queue.jsonl")}
	tornWantIDs(t, q)
	if _, err := os.Stat(q.Path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("Load left a file behind: %v", err)
	}
	tornAppend(t, q, "aaa")
	tornWantContent(t, q, tornLine(t, "aaa"))
}

func TestTornQueueUnfinishedRecordFoldsAtTheFirstPosition(t *testing.T) {
	landed := tornRecord("aaa")
	landed.State = Landed
	q := tornQueue(t, tornLine(t, "aaa")+tornLine(t, "bbb")+tornJSON(t, landed))
	for range 2 {
		if records := tornWantIDs(t, q, "aaa", "bbb"); records[0].State != Landed {
			t.Fatalf("aaa is %s, want %s", records[0].State, Landed)
		}
		tornAppend(t, q, "bbb")
	}
}
