package config

import (
	"bytes"
	"reflect"
	"strings"
	"testing"
)

const kept = "[workspace]\nbase = \"trunk\"\n\n[new]\nmax_parallel = 3\n"

const allRetired = "max_seconds_cold = 10.0\nmax_mb_per_workspace = 120\nburst_size = 10\nburst_max_seconds = 60.0\n"

func TestRetiredKeysChangeNothing(t *testing.T) {
	want, _, none, err := LoadRetired(write(t, kept))
	if err != nil || len(none) != 0 {
		t.Fatalf("retired = %q, err = %v", none, err)
	}
	got, found, retired, err := LoadRetired(write(t, kept+allRetired))
	if err != nil || !found {
		t.Fatalf("an old config does not load: found = %v, err = %v", found, err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("effective config = %+v\nwant %+v", got, want)
	}
	if list := strings.Join(retired, " "); list != "new.burst_max_seconds new.burst_size new.max_mb_per_workspace new.max_seconds_cold" {
		t.Fatalf("retired = %q", list)
	}
	if plain, _, err := Load(write(t, kept+allRetired)); err != nil || !reflect.DeepEqual(plain, want) {
		t.Fatalf("Load = %+v, err = %v", plain, err)
	}
}

func TestEachRetiredKeyLoadsAlone(t *testing.T) {
	for name, body := range map[string]string{
		"max_seconds_cold":     "[new]\nmax_seconds_cold = 10\n",
		"max_mb_per_workspace": "[new]\nmax_mb_per_workspace = 120\n",
		"burst_size":           "[new]\nburst_size = 10\n",
		"burst_max_seconds":    "[new]\nburst_max_seconds = 60\n",
		"another case":         "[New]\nBurst_Size = 10\n",
		"dotted":               "new.burst_size = 10\n",
		"inline table":         "new = { burst_size = 10 }\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, _, retired, err := LoadRetired(write(t, body)); err != nil || len(retired) != 1 {
				t.Fatalf("retired = %q, err = %v", retired, err)
			}
		})
	}
}

func TestUnknownKeysAreStillRefusedBesideRetiredOnes(t *testing.T) {
	for name, tc := range map[string]struct{ body, want string }{
		"in new":                    {"[new]\nburst_sizes = 10\n", "unknown keys: new.burst_sizes"},
		"beside a retired key":      {"[new]\nburst_size = 10\nmax_paralel = 2\n", "unknown keys: new.max_paralel"},
		"retired name, other table": {"[gc]\nburst_size = 10\n", "unknown keys: gc.burst_size"},
		"retired name, top level":   {"burst_size = 10\n", "unknown keys: burst_size"},
		"under a retired name":      {"[new.burst_size]\nx = 1\n", "unknown keys: new.burst_size.x"},
	} {
		t.Run(name, func(t *testing.T) {
			_, _, err := Load(write(t, tc.body))
			if err == nil || !strings.HasSuffix(err.Error(), tc.want) {
				t.Fatalf("err = %v, want it to end with %q", err, tc.want)
			}
		})
	}
}

func TestShowPrintsNoRetiredKey(t *testing.T) {
	p := write(t, kept+allRetired)
	cfg, found, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err := Show(&out, cfg, p, found); err != nil {
		t.Fatal(err)
	}
	for _, key := range retiredKeys {
		if _, name, _ := strings.Cut(key, "."); strings.Contains(out.String(), name) {
			t.Errorf("show prints %s:\n%s", name, out.String())
		}
	}
}
