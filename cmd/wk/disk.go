package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/zach-short/wk/internal/disk"
)

// exitNoSpace is EX_TEMPFAIL, the code wk run gives when it stops waiting: try again later.
const exitNoSpace = 75

type diskCmd struct {
	led            *disk.Ledger
	cfg            disk.Config
	stdout, stderr io.Writer
}

func runDisk(home string, args []string, stdout, stderr io.Writer) int {
	verb := ""
	if len(args) > 0 && !strings.HasPrefix(args[0], "-") {
		verb, args = args[0], args[1:]
	}
	// These two read a folder and need no disk.toml, so they work before there is one.
	switch verb {
	case "size":
		return diskSize(args, stdout, stderr)
	case "volume":
		return diskVolume(args, stdout, stderr)
	}
	cfg, found, err := disk.Load(home)
	if err != nil {
		return fail(stderr, err, exitError)
	}
	if !found {
		return fail(stderr, fmt.Errorf("no %s/disk.toml; REFERENCE.md, \"Share the disk\", has one to start from", home), exitError)
	}
	d := diskCmd{led: disk.NewLedger(cfg, nil), cfg: cfg, stdout: stdout, stderr: stderr}
	verbs := map[string]func([]string) (int, error){"": d.report, "plan": d.plan, "apply": d.apply, "check": d.check,
		"hold": d.hold, "drop": d.drop, "own": d.own, "done": d.done}
	run, ok := verbs[verb]
	if !ok {
		return fail(stderr, fmt.Errorf("unknown wk disk command %q", verb), exitUsage)
	}
	code, err := run(args)
	var bad usageError
	if errors.As(err, &bad) {
		return fail(stderr, bad.error, exitUsage)
	}
	if err != nil {
		return fail(stderr, err, exitError)
	}
	return code
}

type usageError struct{ error }

// parse takes flags before and after the plain words, because the folder reads best first.
func parse(fs *flag.FlagSet, args []string) ([]string, error) {
	fs.SetOutput(io.Discard)
	var words []string
	for {
		if err := fs.Parse(args); err != nil {
			return nil, usageError{err}
		}
		if fs.NArg() == 0 {
			return words, nil
		}
		words, args = append(words, fs.Arg(0)), fs.Args()[1:]
	}
}

// once is an option with one value. The flag package keeps the last value of a repeated option and
// says nothing.
type once struct {
	value string
	given bool
}

func (o *once) String() string { return o.value }

func (o *once) Set(s string) error {
	if o.given {
		return errors.New("it is given twice")
	}
	o.value, o.given = s, true
	return nil
}

type list []string

func (l *list) String() string     { return strings.Join(*l, ",") }
func (l *list) Set(v string) error { *l = append(*l, v); return nil }

func (d diskCmd) print(asJSON bool, v interface{ Text() string }) (int, error) {
	if !asJSON {
		_, err := fmt.Fprint(d.stdout, v.Text())
		return exitOK, err
	}
	enc := json.NewEncoder(d.stdout)
	enc.SetIndent("", "  ")
	return exitOK, enc.Encode(v)
}

func (d diskCmd) report(args []string) (int, error) {
	fs := flag.NewFlagSet("disk", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	if words, err := parse(fs, args); err != nil || len(words) > 0 {
		return 0, usageError{errors.Join(err, errors.New("wk disk takes only --json"))}
	}
	r, err := d.led.Report(time.Now())
	if err != nil {
		return 0, err
	}
	return d.print(*asJSON, r)
}

func (d diskCmd) plan(args []string) (int, error) {
	fs := flag.NewFlagSet("plan", flag.ContinueOnError)
	asJSON := fs.Bool("json", false, "")
	roots, err := parse(fs, args)
	if err != nil {
		return 0, err
	}
	if len(roots) == 0 {
		r, err := d.led.Report(time.Now())
		if err != nil {
			return 0, err
		}
		for _, run := range r.Runs {
			roots = append(roots, run.Root)
		}
	}
	if len(roots) == 0 {
		return 0, usageError{errors.New("no run is registered; name a folder")}
	}
	p, err := disk.NewCleaner(d.led).Plan(roots)
	if err != nil {
		return 0, err
	}
	return d.print(*asJSON, p)
}

func (d diskCmd) apply(args []string) (int, error) {
	fs := flag.NewFlagSet("apply", flag.ContinueOnError)
	var only once
	fs.Var(&only, "only", "")
	words, err := parse(fs, args)
	if err != nil {
		return 0, err
	}
	if len(words) != 1 {
		return 0, usageError{errors.New("wk disk apply needs one plan")}
	}
	var picks []int
	if only.given {
		for _, s := range strings.Split(only.value, ",") {
			n, err := strconv.Atoi(strings.TrimSpace(s))
			if err != nil || n < 1 {
				return 0, usageError{fmt.Errorf("--only takes action numbers, not %q", s)}
			}
			picks = append(picks, n)
		}
	}
	res, err := disk.NewCleaner(d.led).Apply(words[0], picks)
	_, printErr := d.print(false, res)
	return exitOK, errors.Join(err, printErr)
}

func (d diskCmd) check(args []string) (int, error) {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	class := fs.String("class", "", "")
	need := fs.Int("need", 0, "")
	if words, err := parse(fs, args); err != nil || len(words) > 0 {
		return 0, usageError{errors.Join(err, errors.New("wk disk check takes --class and --need"))}
	}
	mb := d.cfg.Need(*class, *need)
	ok, st, _, err := d.led.Status(*class, mb)
	if err != nil {
		return 0, err
	}
	if !ok {
		_, _ = fmt.Fprintln(d.stdout, "wait:", st.Why(mb))
		return exitNoSpace, nil
	}
	_, _ = fmt.Fprintf(d.stdout, "go: %d MB free, %d MB for a new job\n", st.FreeMB, st.HeadroomMB)
	return exitOK, nil
}

func (d diskCmd) hold(args []string) (int, error) {
	fs := flag.NewFlagSet("hold", flag.ContinueOnError)
	pid, need := fs.Int("pid", 0, ""), fs.Int("need", 0, "")
	class, note := fs.String("class", "", ""), fs.String("note", "", "")
	if words, err := parse(fs, args); err != nil || len(words) > 0 || *need < 1 {
		return 0, usageError{errors.Join(err, errors.New("wk disk hold needs --pid and --need"))}
	}
	o, ok := disk.OwnerOf(*pid)
	if !ok {
		return 0, fmt.Errorf("no process %d", *pid)
	}
	id, st, err := d.led.Hold(o, *class, *need, *note)
	if err != nil {
		return 0, err
	}
	if id == "" {
		_, _ = fmt.Fprintln(d.stderr, "wait:", st.Why(*need))
		return exitNoSpace, nil
	}
	_, err = fmt.Fprintln(d.stdout, id)
	return exitOK, err
}

func (d diskCmd) drop(args []string) (int, error) {
	if len(args) != 1 {
		return 0, usageError{errors.New("wk disk drop needs one claim")}
	}
	return exitOK, d.led.Drop(args[0])
}

func (d diskCmd) own(args []string) (int, error) {
	fs := flag.NewFlagSet("own", flag.ContinueOnError)
	var keep list
	owner, pid, caches := fs.String("owner", "", ""), fs.Int("pid", 0, ""), fs.Bool("caches", false, "")
	fs.Var(&keep, "keep", "")
	dir, err := oneDir(fs, args)
	if err != nil {
		return 0, err
	}
	return exitOK, d.led.Register(dir, *owner, *pid, *caches, keep)
}

func (d diskCmd) done(args []string) (int, error) {
	fs := flag.NewFlagSet("done", flag.ContinueOnError)
	var keep list
	owner := fs.String("owner", "", "")
	fs.Var(&keep, "keep", "")
	dir, err := oneDir(fs, args)
	if err != nil {
		return 0, err
	}
	return exitOK, d.led.Finish(dir, *owner, keep)
}

func oneDir(fs *flag.FlagSet, args []string) (string, error) {
	words, err := parse(fs, args)
	if err != nil {
		return "", err
	}
	if len(words) != 1 {
		return "", usageError{errors.New("name one folder")}
	}
	return words[0], nil
}

func diskSize(args []string, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		return fail(stderr, errors.New("wk disk size needs a folder"), exitUsage)
	}
	_, _ = fmt.Fprintf(stdout, "%12s %12s %12s %10s  %s\n", "logical", "allocated", "private", "entries", "folder")
	for _, dir := range args {
		s, err := disk.Scan(dir)
		if err != nil {
			return fail(stderr, err, exitError)
		}
		_, _ = fmt.Fprintf(stdout, "%12s %12s %12s %10d  %s\n", disk.GiB(s.Logical), disk.GiB(s.Allocated), disk.GiB(s.Private), s.Files+s.Dirs, dir)
		if s.Unread+s.Mounts > 0 {
			_, _ = fmt.Fprintf(stderr, "%s: %d entries could not be read and %d mounted volumes were left out\n", dir, s.Unread, s.Mounts)
		}
	}
	return exitOK
}

func diskVolume(args []string, stdout, stderr io.Writer) int {
	if len(args) != 1 {
		return fail(stderr, errors.New("wk disk volume needs one folder"), exitUsage)
	}
	id, err := disk.VolumeUUID(args[0])
	if err == nil {
		_, err = fmt.Fprintln(stdout, id)
	}
	return fail(stderr, err, exitError)
}
