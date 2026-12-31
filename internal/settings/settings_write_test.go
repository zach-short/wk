//go:build unix

package settings

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"syscall"
	"testing"
)

const settingsWriteOwned = `{"model":"opus","hooks":{"PreToolUse":[{"matcher":"Bash","hooks":[{"type":"command","command":"guard.sh"}]}]}}`

const settingsWriteExe = "/opt/tools/wk"

var settingsWriteSpecialNames = []string{
	"repo(1)", "a&b", "a;b", "a|b", "a<b", "a>b", "a\tb", "a\nb", "a b", "it's", `a"b`, `a\b`,
	"a$HOME", "a`b", "a*", "a?", "[ab]", "{a,b}", "#a", "~", "!a", "a^b", "café", "a=b c",
}

func settingsWriteFile(t *testing.T, path, content string, mode os.FileMode) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, mode); err != nil {
		t.Fatal(err)
	}
}

func settingsWriteLink(t *testing.T, target, link string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(link), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(target, link); err != nil {
		t.Fatal(err)
	}
}

func settingsWriteRead(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func settingsWriteWantLink(t *testing.T, link, target string) {
	t.Helper()
	got, err := os.Readlink(link)
	if err != nil {
		t.Fatalf("%s is no longer a link: %v", link, err)
	}
	if got != target {
		t.Fatalf("%s points to %q, want %q", link, got, target)
	}
}

func settingsWriteWantMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	info, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != want {
		t.Fatalf("%s has mode %v, want a regular file with %v", path, info.Mode(), want)
	}
}

func settingsWriteWantNames(t *testing.T, dir string, want ...string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, e := range entries {
		got = append(got, e.Name())
	}
	slices.Sort(want)
	if !slices.Equal(got, want) {
		t.Fatalf("%s holds %q, want %q", dir, got, want)
	}
}

func settingsWriteWantChange(t *testing.T, changed bool, err error, want bool) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
	if changed != want {
		t.Fatalf("changed = %v, want %v", changed, want)
	}
}

func settingsWriteCommands(t *testing.T, path string) []string {
	t.Helper()
	var root struct {
		Hooks map[string][]struct {
			Hooks []struct{ Command string }
		}
	}
	if err := json.Unmarshal([]byte(settingsWriteRead(t, path)), &root); err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, groups := range root.Hooks {
		for _, g := range groups {
			for _, h := range g.Hooks {
				out = append(out, h.Command)
			}
		}
	}
	slices.Sort(out)
	return out
}

func settingsWriteWantCommands(t *testing.T, path string, want []string) {
	t.Helper()
	want = slices.Sorted(slices.Values(want))
	if got := settingsWriteCommands(t, path); !slices.Equal(got, want) {
		t.Fatalf("%s holds commands\n%q\nwant\n%q", path, got, want)
	}
}

func settingsWriteEntryCommands(exe string, entries []Entry) []string {
	var out []string
	for _, en := range entries {
		out = append(out, en.command(exe))
	}
	return out
}

func TestSettingsWriteLinks(t *testing.T) {
	for name, links := range map[string][][2]string{
		"direct":   {{"home/settings.json", "ROOT/dotfiles/claude.json"}},
		"relative": {{"home/settings.json", "../dotfiles/claude.json"}},
		"chained": {
			{"home/settings.json", "middle/one"},
			{"home/middle/one", "ROOT/other/two"},
			{"other/two", "../dotfiles/claude.json"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			target := filepath.Join(root, "dotfiles", "claude.json")
			settingsWriteFile(t, target, settingsWriteOwned, 0o640)
			for i := range links {
				links[i][0] = filepath.Join(root, links[i][0])
				links[i][1] = strings.Replace(links[i][1], "ROOT", root, 1)
				settingsWriteLink(t, links[i][1], links[i][0])
			}
			path := links[0][0]
			wantLinks := func() {
				t.Helper()
				for _, l := range links {
					settingsWriteWantLink(t, l[0], l[1])
					if filepath.Dir(l[0]) != filepath.Dir(path) {
						settingsWriteWantNames(t, filepath.Dir(l[0]), filepath.Base(l[0]))
					}
				}
				settingsWriteWantMode(t, target, 0o640)
				settingsWriteWantNames(t, filepath.Dir(target), "claude.json")
			}

			changed, err := Install(path, settingsWriteExe)
			settingsWriteWantChange(t, changed, err, true)
			wantLinks()
			settingsWriteWantCommands(t, target, append(settingsWriteEntryCommands(settingsWriteExe, Entries), "guard.sh"))

			installed := settingsWriteRead(t, target)
			changed, err = Install(path, settingsWriteExe)
			settingsWriteWantChange(t, changed, err, false)
			if got := settingsWriteRead(t, target); got != installed {
				t.Fatalf("second install rewrote the target:\n%s", got)
			}

			changed, err = Uninstall(path)
			settingsWriteWantChange(t, changed, err, true)
			wantLinks()
			settingsWriteWantCommands(t, target, []string{"guard.sh"})
		})
	}
}

func TestSettingsWriteLinkFromWorkingDirectory(t *testing.T) {
	root := t.TempDir()
	settingsWriteFile(t, filepath.Join(root, "dotfiles", "claude.json"), settingsWriteOwned, 0o600)
	settingsWriteLink(t, "dotfiles/claude.json", filepath.Join(root, "settings.json"))
	t.Chdir(root)
	changed, err := Install("settings.json", settingsWriteExe)
	settingsWriteWantChange(t, changed, err, true)
	settingsWriteWantLink(t, "settings.json", "dotfiles/claude.json")
	settingsWriteWantNames(t, ".", "dotfiles", "settings.json")
	settingsWriteWantNames(t, "dotfiles", "claude.json")
	settingsWriteWantCommands(t, "dotfiles/claude.json", append(settingsWriteEntryCommands(settingsWriteExe, Entries), "guard.sh"))
}

func TestSettingsWriteTwinsThroughLink(t *testing.T) {
	root := t.TempDir()
	target, link := filepath.Join(root, "dotfiles", "claude.json"), filepath.Join(root, "home", "settings.json")
	const rules = `{"permissions":{"deny":["Bash(bun run build:*)"]}}`
	settingsWriteFile(t, target, rules, 0o600)
	settingsWriteLink(t, target, link)
	twins := []Twin{{Spelling: "bun run build", Prefix: settingsWriteExe + " run --slot build -- "}}
	twin := "Bash(" + twins[0].Prefix + "bun run build:*)"

	changed, err := InstallTwins(link, [][]byte{[]byte(rules)}, twins)
	settingsWriteWantChange(t, changed, err, true)
	settingsWriteWantLink(t, link, target)
	settingsWriteWantMode(t, target, 0o600)
	if got := settingsWriteRead(t, target); !strings.Contains(got, twin) {
		t.Fatalf("target lacks %q:\n%s", twin, got)
	}
	changed, err = InstallTwins(link, [][]byte{[]byte(rules)}, twins)
	settingsWriteWantChange(t, changed, err, false)

	changed, err = Uninstall(link)
	settingsWriteWantChange(t, changed, err, true)
	settingsWriteWantLink(t, link, target)
	settingsWriteWantNames(t, filepath.Dir(link), "settings.json")
	settingsWriteWantNames(t, filepath.Dir(target), "claude.json")
	if got := settingsWriteRead(t, target); !sameJSON([]byte(got), []byte(rules)) {
		t.Fatalf("after uninstall the target holds\n%s", got)
	}
}

func TestSettingsWriteBrokenLinks(t *testing.T) {
	edits := map[string]func(path string) (bool, error){
		"Install":      func(path string) (bool, error) { return Install(path, settingsWriteExe) },
		"InstallTwins": func(path string) (bool, error) { return InstallTwins(path, nil, nil) },
		"Uninstall":    Uninstall,
	}
	for name, links := range map[string]map[string]string{
		"missing target":           {"settings.json": "gone.json"},
		"missing target directory": {"settings.json": "gone/claude.json"},
		"missing end of chain":     {"settings.json": "one", "one": "gone.json"},
		"self loop":                {"settings.json": "settings.json"},
		"loop":                     {"settings.json": "one", "one": "settings.json"},
	} {
		for verb, run := range edits {
			t.Run(name+"/"+verb, func(t *testing.T) {
				dir := t.TempDir()
				var names []string
				for link, target := range links {
					settingsWriteLink(t, target, filepath.Join(dir, link))
					names = append(names, link)
				}
				path := filepath.Join(dir, "settings.json")
				changed, err := run(path)
				if err == nil || !strings.Contains(err.Error(), path) {
					t.Errorf("err = %v, want one that names %s", err, path)
				}
				if changed {
					t.Error("changed = true, want false")
				}
				for link, target := range links {
					settingsWriteWantLink(t, filepath.Join(dir, link), target)
				}
				settingsWriteWantNames(t, dir, names...)
			})
		}
	}
}

func TestSettingsWriteModes(t *testing.T) {
	for _, umask := range []int{0o022, 0o077, 0o777} {
		for _, mode := range []os.FileMode{0o600, 0o640, 0o664} {
			for _, linked := range []bool{false, true} {
				t.Run(fmt.Sprintf("umask %03o mode %04o linked %v", umask, mode, linked), func(t *testing.T) {
					dir := t.TempDir()
					target := filepath.Join(dir, "claude.json")
					settingsWriteFile(t, target, settingsWriteOwned, mode)
					path, names := target, []string{"claude.json"}
					if linked {
						path = filepath.Join(dir, "settings.json")
						names = append(names, "settings.json")
						settingsWriteLink(t, "claude.json", path)
					}
					old := syscall.Umask(umask)
					changed, err := Install(path, settingsWriteExe)
					syscall.Umask(old)
					settingsWriteWantChange(t, changed, err, true)
					settingsWriteWantMode(t, target, mode)
					settingsWriteWantNames(t, dir, names...)
				})
			}
		}
	}
}

func TestSettingsWriteNewFile(t *testing.T) {
	for umask, want := range map[int]os.FileMode{0o022: 0o644, 0o077: 0o600} {
		t.Run(fmt.Sprintf("umask %03o", umask), func(t *testing.T) {
			path := filepath.Join(t.TempDir(), "new", "settings.json")
			changed, err := Uninstall(path)
			settingsWriteWantChange(t, changed, err, false)
			old := syscall.Umask(umask)
			changed, err = Install(path, settingsWriteExe)
			syscall.Umask(old)
			settingsWriteWantChange(t, changed, err, true)
			settingsWriteWantMode(t, path, want)
			settingsWriteWantNames(t, filepath.Dir(path), "settings.json")
		})
	}
}

func TestSettingsWriteUnchangedEdit(t *testing.T) {
	dir := t.TempDir()
	target, link := filepath.Join(dir, "claude.json"), filepath.Join(dir, "settings.json")
	settingsWriteFile(t, target, settingsWriteOwned, 0o600)
	settingsWriteLink(t, "claude.json", link)
	before, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	changed, err := Uninstall(link)
	settingsWriteWantChange(t, changed, err, false)
	changed, err = InstallTwins(link, nil, nil)
	settingsWriteWantChange(t, changed, err, false)
	after, err := os.Stat(target)
	if err != nil {
		t.Fatal(err)
	}
	if !os.SameFile(before, after) || !before.ModTime().Equal(after.ModTime()) {
		t.Error("an edit that changes nothing replaced or wrote the target")
	}
	if got := settingsWriteRead(t, target); got != settingsWriteOwned {
		t.Errorf("target holds %s", got)
	}
	settingsWriteWantLink(t, link, "claude.json")
	settingsWriteWantNames(t, dir, "claude.json", "settings.json")
}

func TestSettingsWriteLeavesFixedTemporaryNameAlone(t *testing.T) {
	path := filepath.Join(t.TempDir(), "settings.json")
	settingsWriteFile(t, path+".wk.tmp", "another install", 0o600)
	changed, err := Install(path, settingsWriteExe)
	settingsWriteWantChange(t, changed, err, true)
	if got := settingsWriteRead(t, path+".wk.tmp"); got != "another install" {
		t.Fatalf("the other file holds %q", got)
	}
}

func TestSettingsWriteRemovesTemporaryFileOnFailure(t *testing.T) {
	dir := t.TempDir()
	occupied := filepath.Join(dir, "settings.json")
	settingsWriteFile(t, filepath.Join(occupied, "kept"), "", 0o600)
	if err := writeAtomic(occupied, []byte("{}\n")); err == nil {
		t.Fatal("writeAtomic replaced a directory")
	}
	settingsWriteWantNames(t, dir, "settings.json")
	settingsWriteWantNames(t, occupied, "kept")
}

func TestSettingsWriteConcurrentInstalls(t *testing.T) {
	dir := t.TempDir()
	target, link := filepath.Join(dir, "claude.json"), filepath.Join(dir, "settings.json")
	settingsWriteFile(t, target, settingsWriteOwned, 0o600)
	settingsWriteLink(t, "claude.json", link)
	errs := make([]error, 16)
	var wg sync.WaitGroup
	for i := range errs {
		wg.Add(1)
		go func() {
			defer wg.Done()
			_, errs[i] = Install(link, settingsWriteExe)
		}()
	}
	wg.Wait()
	for _, err := range errs {
		if err != nil {
			t.Error(err)
		}
	}
	settingsWriteWantLink(t, link, "claude.json")
	settingsWriteWantMode(t, target, 0o600)
	settingsWriteWantNames(t, dir, "claude.json", "settings.json")
	settingsWriteWantCommands(t, target, append(settingsWriteEntryCommands(settingsWriteExe, Entries), "guard.sh"))
}

func TestSettingsWriteQuote(t *testing.T) {
	const plain = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_./:,+@%="
	if got := quote(plain); got != plain {
		t.Errorf("quote(%q) = %q", plain, got)
	}
	if got := quote(""); got != "''" {
		t.Errorf("quote of an empty word = %q", got)
	}
	if got := quote("it's"); got != `'it'\''s'` {
		t.Errorf("quote(it's) = %q", got)
	}
	for c := rune(1); c < 0x100; c++ {
		if strings.ContainsRune(plain, c) || c == '\'' {
			continue
		}
		word := "a" + string(c)
		if got := quote(word); got != "'"+word+"'" {
			t.Errorf("quote(%q) = %q", word, got)
		}
	}
	if got := quote("a\xff"); got != "'a\xff'" {
		t.Errorf("quote of an invalid byte = %q", got)
	}
}

func TestSettingsWriteOrdinaryCommandsStayTheSame(t *testing.T) {
	got := settingsWriteEntryCommands("/opt/tools-1.2/wk", append(slices.Clone(Entries), LeaseEntries("/srv/my_repo@2,x+y=z:50%")...))
	want := []string{
		"/opt/tools-1.2/wk hook worktree-create",
		"/opt/tools-1.2/wk hook worktree-remove",
		"/opt/tools-1.2/wk hook subagent-stop",
		"/opt/tools-1.2/wk hook pre-tool-use || true",
		"/opt/tools-1.2/wk hook lease --repo /srv/my_repo@2,x+y=z:50%",
		"/opt/tools-1.2/wk hook lease --repo /srv/my_repo@2,x+y=z:50% || true",
	}
	if !slices.Equal(got, want) {
		t.Errorf("commands\n%q\nwant\n%q", got, want)
	}
	if got := Command("/opt/my tools/wk", "hook x"); got != "'/opt/my tools/wk' hook x" {
		t.Errorf("a path with a space gives %q", got)
	}
}

func settingsWriteScript(t *testing.T, dir string) string {
	t.Helper()
	exe := filepath.Join(dir, "wk")
	settingsWriteFile(t, exe, "#!/bin/sh\nprintf '%s\\0' \"$@\"\n", 0o755)
	return exe
}

func settingsWriteWantArguments(t *testing.T, command string, want ...string) {
	t.Helper()
	cmd := exec.Command("/bin/sh", "-c", command)
	cmd.Dir = t.TempDir()
	var stderr strings.Builder
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil || stderr.Len() > 0 {
		t.Errorf("/bin/sh -c %q: %v: %s", command, err, stderr.String())
		return
	}
	got := strings.Split(strings.TrimSuffix(string(out), "\x00"), "\x00")
	if !slices.Equal(got, want) {
		t.Errorf("/bin/sh -c %q passes %q, want %q", command, got, want)
	}
}

func TestSettingsWriteShellPassesExactArguments(t *testing.T) {
	for _, name := range settingsWriteSpecialNames {
		t.Run(name, func(t *testing.T) {
			dir := filepath.Join(t.TempDir(), name)
			exe := settingsWriteScript(t, dir)
			for _, en := range LeaseEntries(dir) {
				settingsWriteWantArguments(t, en.command(exe), "hook", "lease", "--repo", dir)
			}
			for _, en := range LeaseEntries(name) {
				settingsWriteWantArguments(t, en.command(exe), "hook", "lease", "--repo", name)
			}
			for _, en := range Entries {
				settingsWriteWantArguments(t, en.command(exe), strings.Fields(en.Verb)...)
			}
		})
	}
	t.Run("empty", func(t *testing.T) {
		exe := settingsWriteScript(t, t.TempDir())
		for _, en := range LeaseEntries("") {
			settingsWriteWantArguments(t, en.command(exe), "hook", "lease", "--repo", "")
		}
	})
}

func settingsWriteUnquoted(exe, primary string) []string {
	var out []string
	for _, en := range append(slices.Clone(Entries), LeaseEntries(primary)...) {
		verb := en.Verb
		if strings.HasPrefix(verb, leaseVerb) {
			verb = leaseVerb + primary
		}
		command := exe + " " + verb
		if en.Guarded {
			command += guard
		}
		out = append(out, command)
	}
	return out
}

func settingsWriteUnquotedSettings(t *testing.T, exe, primary string) string {
	t.Helper()
	hooks := map[string][]hookGroup{}
	for i, en := range append(slices.Clone(Entries), LeaseEntries(primary)...) {
		hook := map[string]any{"type": "command", "command": settingsWriteUnquoted(exe, primary)[i], "timeout": en.TimeoutSeconds}
		hooks[en.Event] = append(hooks[en.Event], hookGroup{Matcher: en.Matcher, Hooks: []map[string]any{hook}})
	}
	hooks["PreToolUse"] = append(hooks["PreToolUse"], hookGroup{Hooks: []map[string]any{{"type": "command", "command": "guard.sh"}}})
	data, err := marshal(map[string]any{"hooks": hooks})
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestSettingsWriteIsWKKnowsBothForms(t *testing.T) {
	for _, name := range append([]string{"", "plain"}, settingsWriteSpecialNames...) {
		exe, primary := filepath.Join("/opt", name, "wk"), name
		commands := append(settingsWriteUnquoted(exe, primary), settingsWriteEntryCommands(exe, append(slices.Clone(Entries), LeaseEntries(primary)...))...)
		for _, command := range commands {
			for _, prefix := range []string{"", "WK_HOOK_FAIL=1 "} {
				if !IsWK(prefix + command) {
					t.Errorf("IsWK(%q) = false", prefix+command)
				}
			}
		}
	}
	for _, command := range []string{"", "guard.sh", "'/opt/repo(1)/other' hook lease --repo '/opt/repo(1)'", "'/opt/a&b/wk' status"} {
		if IsWK(command) {
			t.Errorf("IsWK(%q) = true", command)
		}
	}
}

func TestSettingsWriteReplacesUnquotedEntries(t *testing.T) {
	for _, name := range settingsWriteSpecialNames {
		t.Run(name, func(t *testing.T) {
			root := t.TempDir()
			checkout := filepath.Join(root, name)
			exe := settingsWriteScript(t, checkout)
			path := filepath.Join(root, "settings", "settings.json")
			unquoted := settingsWriteUnquotedSettings(t, exe, checkout)
			settingsWriteFile(t, path, unquoted, 0o600)
			lease := LeaseEntries(checkout)

			changed, err := Install(path, exe, lease...)
			settingsWriteWantChange(t, changed, err, true)
			want := append(settingsWriteEntryCommands(exe, append(slices.Clone(Entries), lease...)), "guard.sh")
			settingsWriteWantCommands(t, path, want)
			for _, command := range settingsWriteCommands(t, path) {
				if strings.Contains(command, leaseVerb) {
					settingsWriteWantArguments(t, command, "hook", "lease", "--repo", checkout)
				}
			}

			installed := settingsWriteRead(t, path)
			changed, err = Install(path, exe, lease...)
			settingsWriteWantChange(t, changed, err, false)
			if got := settingsWriteRead(t, path); got != installed {
				t.Fatalf("second install rewrote the file:\n%s", got)
			}

			changed, err = Uninstall(path)
			settingsWriteWantChange(t, changed, err, true)
			settingsWriteWantCommands(t, path, []string{"guard.sh"})

			settingsWriteFile(t, path, unquoted, 0o600)
			changed, err = Uninstall(path)
			settingsWriteWantChange(t, changed, err, true)
			settingsWriteWantCommands(t, path, []string{"guard.sh"})
			settingsWriteWantNames(t, filepath.Dir(path), "settings.json")
		})
	}
}
