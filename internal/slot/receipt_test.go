package slot

import (
	"encoding/json"
	"maps"
	"os"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

func readReceipt(t *testing.T, path string) receipt {
	t.Helper()
	data := []byte(readFile(t, path))
	var keys map[string]any
	var rc receipt
	if err := json.Unmarshal(data, &keys); err != nil {
		t.Fatalf("receipt %q: %v", data, err)
	}
	want := []string{"blocked_seconds", "cached", "class", "cpu_seconds", "exit", "held", "max_rss_mb", "processes_ended", "processes_left", "run_seconds", "signal", "started", "wait_seconds"}
	if got := slices.Sorted(maps.Keys(keys)); !slices.Equal(got, want) {
		t.Fatalf("receipt keys %v, want %v", got, want)
	}
	if err := json.Unmarshal(data, &rc); err != nil {
		t.Fatalf("receipt %q: %v", data, err)
	}
	return rc
}

func signalOf(rc receipt) string {
	if rc.Signal == nil {
		return ""
	}
	return *rc.Signal
}

type receiptFacts struct {
	class                 string
	held, started, cached bool
	exit                  int
	signal                string
}

func wantReceipt(t *testing.T, path string, want receiptFacts) receipt {
	t.Helper()
	rc := readReceipt(t, path)
	got := receiptFacts{rc.Class, rc.Held, rc.Started, rc.Cached, rc.Exit, signalOf(rc)}
	if got != want {
		t.Fatalf("receipt %+v, want %+v", got, want)
	}
	if !rc.Started && rc.RunSeconds != 0 {
		t.Fatalf("run_seconds %v for a command that did not run", rc.RunSeconds)
	}
	return rc
}

func receiptSpec(f fixture, class string) spec {
	s := f.spec(class)
	s.Receipt = "receipt.json"
	return s
}

func TestReceiptForEachEnd(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		class string
		argv  []string
		code  int
		want  receiptFacts
	}{
		"pass":          {"heavy", []string{"true"}, 0, receiptFacts{class: "heavy", held: true, started: true}},
		"failure":       {"heavy", []string{"sh", "-c", "exit 7"}, 7, receiptFacts{class: "heavy", held: true, started: true, exit: 7}},
		"unslotted":     {"", []string{"true"}, 0, receiptFacts{started: true}},
		"unknown class": {"nope", []string{"true"}, 0, receiptFacts{class: "nope", started: true}},
		"not found":     {"heavy", []string{"wk-selftest-no-such-command"}, 127, receiptFacts{class: "heavy", exit: 127}},
		"start failure": {"heavy", []string{"./bad-interpreter"}, 126, receiptFacts{class: "heavy", held: true, exit: 126}},
		"other signal": {"heavy", []string{"sh", "-c", "kill -" + strconv.Itoa(int(syscall.SIGQUIT)) + " $$"}, 128 + int(syscall.SIGQUIT),
			receiptFacts{class: "heavy", held: true, started: true, exit: 128 + int(syscall.SIGQUIT)}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, capacityOne)
			if err := os.WriteFile(f.path("bad-interpreter"), []byte("#!/wk-selftest/none\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			start(t, receiptSpec(f, tc.class), tc.argv...).waitCode(tc.code)
			wantReceipt(t, f.path("receipt.json"), tc.want)
			if fi, err := os.Stat(f.path("receipt.json")); err != nil || fi.Mode().Perm() != receiptMode {
				t.Fatalf("receipt mode %v (%v), want %v", fi.Mode(), err, receiptMode)
			}
		})
	}
}

func TestReceiptNamesTheSignalThatEndedTheCommand(t *testing.T) {
	t.Parallel()
	skipIfIgnored(t, syscall.SIGTERM)
	f := newFixture(t, capacityOne)
	p := start(t, receiptSpec(f, "heavy"), "sh", "-c", "kill -TERM $$")
	if _, sig := p.wait(); sig != syscall.SIGTERM {
		t.Fatalf("signal %v, want SIGTERM", sig)
	}
	wantReceipt(t, f.path("receipt.json"), receiptFacts{class: "heavy", held: true, started: true,
		exit: 128 + int(syscall.SIGTERM), signal: "SIGTERM"})
}

func TestReceiptAfterASignalWhileWaiting(t *testing.T) {
	t.Parallel()
	skipIfIgnored(t, syscall.SIGTERM)
	f := newFixture(t, capacityOne)
	holder := start(t, f.spec("heavy"), "sh", "-c", "touch held; sleep 60")
	eventually(t, "the holder", func() bool { return exists(f.path("held")) })
	s := receiptSpec(f, "heavy")
	s.Dir = t.TempDir()
	s.Receipt = f.path("receipt.json")
	waiter := start(t, s, "true")
	eventually(t, "the wait", func() bool { return strings.Contains(waiter.stderrText(), "waiting for a heavy place") })
	if err := syscall.Kill(waiter.pid(), syscall.SIGTERM); err != nil {
		t.Fatal(err)
	}
	if _, sig := waiter.wait(); sig != syscall.SIGTERM {
		t.Fatalf("signal %v, want SIGTERM\n%s", sig, waiter.stderrText())
	}
	rc := wantReceipt(t, s.Receipt, receiptFacts{class: "heavy", exit: 128 + int(syscall.SIGTERM), signal: "SIGTERM"})
	if rc.WaitSeconds <= 0 {
		t.Fatalf("wait_seconds %v, want the time waited", rc.WaitSeconds)
	}
	holder.killGroup()
}

func TestReceiptAfterGivingUpTheWait(t *testing.T) {
	t.Parallel()
	f := newFixture(t, "[slots]\nmax_wait_seconds = 1\n\n"+capacityOne)
	holder := start(t, f.spec("heavy"), "sh", "-c", "touch held; sleep 60")
	eventually(t, "the holder", func() bool { return exists(f.path("held")) })
	s := receiptSpec(f, "heavy")
	s.Dir = t.TempDir()
	s.Receipt = f.path("receipt.json")
	start(t, s, "true").waitCode(exitTempFail)
	rc := wantReceipt(t, s.Receipt, receiptFacts{class: "heavy", exit: exitTempFail})
	if rc.WaitSeconds < 1 {
		t.Fatalf("wait_seconds %v, want at least max_wait_seconds", rc.WaitSeconds)
	}
	holder.killGroup()
}

func TestReceiptAfterAScratchRefusal(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	s := receiptSpec(f, "heavy")
	s.Scratch = true
	start(t, s, "true").waitCode(exitTempFail)
	wantReceipt(t, f.path("receipt.json"), receiptFacts{class: "heavy", exit: exitTempFail})
}

func TestReceiptOfANestedRunHoldsNoPlace(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	dir := t.TempDir()
	errOut := createFile(t, f.path("stderr"))
	opts := receiptSpec(f, "heavy").options(nil, createFile(t, dir+"/stdout"), errOut)
	opts.Env = append(os.Environ(), heldEnv+"=heavy")
	if code := Run(opts, []string{"true"}); code != 0 {
		t.Fatalf("exit %d\n%s", code, readFile(t, errOut.Name()))
	}
	wantReceipt(t, f.path("receipt.json"), receiptFacts{class: "heavy", started: true})
}

func TestReceiptOfACachedPass(t *testing.T) {
	t.Parallel()
	f := newCacheFixture(t, cacheSlotsTOML)
	path := f.repo.Root + "/receipt.json"
	for _, want := range []receiptFacts{
		{class: "check", held: true, started: true},
		{class: "check", cached: true},
	} {
		errOut := createFile(t, f.repo.Root+"/stderr")
		opts := RunOptions{Class: "check", Dir: f.repo.Repo, Home: f.repo.Home, Stderr: errOut, Receipt: path}
		if code := Run(opts, f.counted("0")); code != 0 {
			t.Fatalf("exit %d\n%s", code, readFile(t, errOut.Name()))
		}
		wantReceipt(t, path, want)
	}
}

func TestReceiptIsRemovedWhenTheRunBegins(t *testing.T) {
	t.Parallel()
	f := newFixture(t, capacityOne)
	writeFile(t, f.path("receipt.json"), "from an earlier run")
	start(t, receiptSpec(f, "heavy"), "sh", "-c", "test ! -e receipt.json").waitCode(0)
	wantReceipt(t, f.path("receipt.json"), receiptFacts{class: "heavy", held: true, started: true})
}

func TestReceiptThatCannotBeWrittenKeepsTheExitStatus(t *testing.T) {
	t.Parallel()
	for name, path := range map[string]string{"a directory": "adir", "a link": "link", "no parent": "none/receipt.json"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			f := newFixture(t, capacityOne)
			if err := os.Mkdir(f.path("adir"), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.Symlink("adir", f.path("link")); err != nil {
				t.Fatal(err)
			}
			s := f.spec("heavy")
			s.Receipt = path
			p := start(t, s, "sh", "-c", "exit 3")
			p.waitCode(3)
			got := p.stderrText()
			if !strings.HasPrefix(got, "wk run: cannot write receipt "+path+": ") || strings.Count(got, "\n") != 1 {
				t.Fatalf("stderr %q, want one line about the receipt", got)
			}
			if fi, err := os.Lstat(f.path("link")); err != nil || fi.Mode()&os.ModeSymlink == 0 || !exists(f.path("adir")) {
				t.Fatalf("a non-regular file was removed (%v)", err)
			}
		})
	}
}
