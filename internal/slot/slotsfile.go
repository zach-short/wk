package slot

import (
	"errors"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

type MatchEntry struct {
	Spelling  string   `toml:"spelling"`
	Class     string   `toml:"class"`
	TrimAfter []string `toml:"trim_after"`
	Cache     bool     `toml:"cache"`
}

type CacheConfig struct {
	TTLHours int      `toml:"ttl_hours"`
	Env      []string `toml:"env"`
}

type HookConfig struct {
	FailOpen  bool `toml:"fail_open"`
	TimeoutMS int  `toml:"timeout_ms"`
}

// SlotsFile is ~/.wk/<repo>.slots.toml (SB-4). It is a file of its own, not a table in
// ~/.wk/<repo>.toml, so that an older wk binary, which never reads it, cannot refuse the
// repository file over a key it does not know and stop every WorktreeCreate.
type SlotsFile struct {
	Match []MatchEntry
	Hook  HookConfig
	Cache CacheConfig
}

type slotsFileDoc struct {
	Slots struct {
		Match []MatchEntry `toml:"match"`
	} `toml:"slots"`
	Hook  HookConfig  `toml:"hook"`
	Cache CacheConfig `toml:"cache"`
}

func slotsFileHookDefaults() HookConfig {
	return HookConfig{FailOpen: true, TimeoutMS: 200}
}

const cacheDefaultTTLHours = 24

var slotsFileEnvName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)

var slotsFileClass = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

func LoadSlotsFile(path string) (sf SlotsFile, found bool, err error) {
	doc := slotsFileDoc{Hook: slotsFileHookDefaults(), Cache: CacheConfig{TTLHours: cacheDefaultTTLHours}}
	md, err := toml.DecodeFile(path, &doc)
	if errors.Is(err, fs.ErrNotExist) {
		return SlotsFile{Hook: slotsFileHookDefaults()}, false, nil
	}
	if err != nil {
		return SlotsFile{Hook: slotsFileHookDefaults()}, true, fmt.Errorf("%s: %w", path, err)
	}
	sf = SlotsFile{Match: doc.Slots.Match, Hook: doc.Hook, Cache: doc.Cache}
	if err := slotsFileCheck(md, sf); err != nil {
		return SlotsFile{Hook: doc.Hook}, true, fmt.Errorf("%s: %w", path, err)
	}
	return sf, true, nil
}

func slotsFileCheck(md toml.MetaData, sf SlotsFile) error {
	if err := slotsFileUnknownKeys(md); err != nil {
		return err
	}
	if sf.Hook.TimeoutMS <= 0 {
		return fmt.Errorf("hook.timeout_ms is %d; it must be above 0", sf.Hook.TimeoutMS)
	}
	if sf.Cache.TTLHours <= 0 {
		return fmt.Errorf("cache.ttl_hours is %d; it must be above 0", sf.Cache.TTLHours)
	}
	for _, name := range sf.Cache.Env {
		if !slotsFileEnvName.MatchString(name) {
			return fmt.Errorf("cache.env %q is not a variable name", name)
		}
	}
	seen := map[string]bool{}
	for i, e := range sf.Match {
		if err := slotsFileCheckEntry(e); err != nil {
			return fmt.Errorf("slots.match[%d]: %w", i, err)
		}
		key := strings.Join(strings.Fields(e.Spelling), " ")
		if seen[key] {
			return fmt.Errorf("slots.match[%d]: spelling %q is listed twice", i, key)
		}
		seen[key] = true
	}
	return nil
}

func slotsFileUnknownKeys(md toml.MetaData) error {
	undecoded := md.Undecoded()
	if len(undecoded) == 0 {
		return nil
	}
	keys := make([]string, len(undecoded))
	for i, k := range undecoded {
		keys[i] = k.String()
	}
	sort.Strings(keys)
	return fmt.Errorf("unknown keys: %s", strings.Join(keys, ", "))
}

func slotsFileCheckEntry(e MatchEntry) error {
	if len(strings.Fields(e.Spelling)) == 0 {
		return errors.New("spelling is empty")
	}
	if !slotsFileClass.MatchString(e.Class) {
		return fmt.Errorf("class %q must be letters, digits, - or _", e.Class)
	}
	for _, p := range e.TrimAfter {
		if err := slotsFileCheckTrim(p); err != nil {
			return err
		}
	}
	return nil
}

func slotsFileCheckTrim(p string) error {
	if p == "" || path.IsAbs(p) || strings.ContainsRune(p, 0) {
		return fmt.Errorf("trim_after %q must be a relative path", p)
	}
	for _, part := range strings.Split(p, "/") {
		if part == ".." {
			return fmt.Errorf("trim_after %q may not hold a .. segment", p)
		}
	}
	return nil
}
