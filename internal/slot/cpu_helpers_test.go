package slot

import (
	"os"
	"strconv"
	"strings"
)

func readsLoad(path string) func() (float64, error) {
	return func() (float64, error) {
		data, err := os.ReadFile(path)
		if err != nil {
			return 0, err
		}
		return strconv.ParseFloat(strings.TrimSpace(string(data)), 64)
	}
}
