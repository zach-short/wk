// Package disk keeps parallel jobs from filling one APFS volume together: a ledger of space that
// running jobs have claimed, the gate that admits the next one, and a cleanup that removes only
// build output it has verified.
package disk

import (
	"errors"
	"fmt"
	"io/fs"
	"path/filepath"
	"sort"
	"strings"

	"github.com/BurntSushi/toml"
)

// configFile is separate from machine.toml on purpose: wk 0.3.5 and older refuse an unknown key
// there and then run every job unslotted, so a rollback would lose the slot caps as well.
const configFile = "disk.toml"

// Config is <WK_HOME>/disk.toml, the one place on the machine that holds disk thresholds.
type Config struct {
	Path      string           `toml:"path"`
	FloorMB   int              `toml:"floor_mb"`
	ResumeMB  int              `toml:"resume_mb"`
	OutsideMB int              `toml:"outside_mb"`
	DefaultMB int              `toml:"default_mb"`
	Classes   map[string]Class `toml:"classes"`
	Protect   []string         `toml:"protect"`
	QuietMin  int              `toml:"quiet_minutes"`
	Scratch   Scratch          `toml:"scratch"`
	GoCache   GoCache          `toml:"go_cache"`
	Dir       string           `toml:"-"`
}

// Class is what one job of a slot class may add to the disk. SetAside keeps that much out of
// every other class's reach while no job of this class runs, so a phone build can always start.
type Class struct {
	ReserveMB int  `toml:"reserve_mb"`
	SetAside  bool `toml:"set_aside"`
}

// Scratch is a volume that holds output wk can make again. Once it is set, a job that would write
// there stops when the volume is not mounted; it never goes to the internal disk instead.
type Scratch struct {
	Path       string `toml:"path"`
	VolumeUUID string `toml:"volume_uuid"`
}

// GoCache bounds each private GOCACHE a job names, and apart from that the one Go uses when no
// job names one. Zero leaves a cache alone.
type GoCache struct {
	MaxMB        int `toml:"max_mb"`
	DefaultMaxMB int `toml:"default_max_mb"`
}

const defaultQuietMin = 60

// Load reads <home>/disk.toml. found is false, with no error, when there is no file: wk then
// admits by slots alone, as it did before.
func Load(home string) (c Config, found bool, err error) {
	path := filepath.Join(home, configFile)
	md, err := toml.DecodeFile(path, &c)
	if errors.Is(err, fs.ErrNotExist) {
		return Config{}, false, nil
	}
	if err == nil {
		err = unknownKeys(md)
	}
	if err == nil {
		c.Dir = filepath.Join(home, "disk")
		if c.Path == "" {
			c.Path = home
		}
		if c.QuietMin == 0 {
			c.QuietMin = defaultQuietMin
		}
		err = c.validate()
	}
	if err != nil {
		return Config{}, true, fmt.Errorf("%s: %w", path, err)
	}
	return c, true, nil
}

func unknownKeys(md toml.MetaData) error {
	var keys []string
	for _, k := range md.Undecoded() {
		keys = append(keys, k.String())
	}
	if len(keys) == 0 {
		return nil
	}
	sort.Strings(keys)
	return fmt.Errorf("unknown keys: %s", strings.Join(keys, ", "))
}

// validate still refuses a low resume_mb, which has no effect here: wk 0.8.0 and older refuse such a
// file and then run without any claim, and one of them may share this folder.
func (c Config) validate() error {
	for name, mb := range map[string]int{"floor_mb": c.FloorMB, "outside_mb": c.OutsideMB, "default_mb": c.DefaultMB,
		"quiet_minutes": c.QuietMin, "go_cache.max_mb": c.GoCache.MaxMB, "go_cache.default_max_mb": c.GoCache.DefaultMaxMB} {
		if mb < 0 {
			return fmt.Errorf("%s %d must be 0 or more", name, mb)
		}
	}
	if !filepath.IsAbs(c.Path) {
		return fmt.Errorf("path %q must be absolute", c.Path)
	}
	for name, cl := range c.Classes {
		if cl.ReserveMB < 0 || (cl.SetAside && cl.ReserveMB == 0) {
			return fmt.Errorf("classes.%s.reserve_mb %d is not a usable size", name, cl.ReserveMB)
		}
	}
	largest := c.DefaultMB
	for _, cl := range c.Classes {
		if !cl.SetAside {
			largest = max(largest, cl.ReserveMB)
		}
	}
	if c.ResumeMB < c.FloorMB+largest {
		return fmt.Errorf("resume_mb %d must be at least floor_mb %d plus the largest class reserve %d", c.ResumeMB, c.FloorMB, largest)
	}
	for _, p := range c.Protect {
		if !filepath.IsAbs(p) {
			return fmt.Errorf("protect path %q must be absolute", p)
		}
	}
	if (c.Scratch.Path == "") != (c.Scratch.VolumeUUID == "") {
		return errors.New("scratch needs both path and volume_uuid")
	}
	return nil
}

func (c Config) largest() int {
	mb := c.DefaultMB
	for _, cl := range c.Classes {
		mb = max(mb, cl.ReserveMB)
	}
	return mb
}

// Need is what a job of class claims; override wins when it is above zero.
func (c Config) Need(class string, override int) int {
	if override > 0 {
		return override
	}
	if cl, ok := c.Classes[class]; ok {
		return cl.ReserveMB
	}
	return c.DefaultMB
}
