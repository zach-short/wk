package slot

import (
	"errors"
	"fmt"
	"io/fs"
	"maps"
	"os"
	"path/filepath"

	"github.com/BurntSushi/toml"
)

// checkoutLimitsFile must not be a key of machine.toml or a *.toml name: an older wk rejects an
// unknown key there and runs every command unslotted, and reads *.toml as repository configs.
const checkoutLimitsFile = "checkout-limits.conf"

type checkoutLimit struct {
	Capacity       int  `toml:"capacity"`
	OnePerCheckout bool `toml:"one_per_checkout"`
}

func checkoutLimitsPath(home string) string { return filepath.Join(home, checkoutLimitsFile) }

// applyCheckoutLimits changes no class unless the whole file is valid.
func applyCheckoutLimits(home string, m *Machine) error {
	path := checkoutLimitsPath(home)
	limits, err := readCheckoutLimits(path)
	if err == nil {
		err = m.checkLimits(limits)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	for name, limit := range limits {
		class := m.Classes[name]
		class.Capacity, class.OnePerCheckout = limit.Capacity, true
		m.Classes[name] = class
	}
	return nil
}

func readCheckoutLimits(path string) (map[string]checkoutLimit, error) {
	var raw struct {
		Slots map[string]checkoutLimit `toml:"slots"`
	}
	md, err := toml.DecodeFile(path, &raw)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, danglingLink(path)
	}
	if err != nil {
		return nil, err
	}
	return raw.Slots, unknownKeys(&md)
}

func danglingLink(path string) error {
	if _, err := os.Lstat(path); err == nil {
		return errors.New("a symlink to a missing file")
	}
	return nil
}

// withCheckoutLimits leaves m as it is, so a waiting run can apply a changed file to it again.
func (m Machine) withCheckoutLimits(home string) Machine {
	m.Classes = maps.Clone(m.Classes)
	m.LimitsErr = applyCheckoutLimits(home, &m)
	return m
}

func (m Machine) checkLimits(limits map[string]checkoutLimit) error {
	for name, limit := range limits {
		class, ok := m.Classes[name]
		switch {
		case !ok:
			return fmt.Errorf("slots.%s: no such class in %s", name, machineFile)
		case limit.Capacity < class.Capacity:
			return fmt.Errorf("slots.%s.capacity %d must be %d, its %s capacity, or more", name, limit.Capacity, class.Capacity, machineFile)
		case !limit.OnePerCheckout:
			return fmt.Errorf("slots.%s.one_per_checkout must be true", name)
		}
	}
	return nil
}
