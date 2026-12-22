package slot

import (
	"os"
	"path/filepath"
	"strings"
	"time"
)

const (
	runsLog   = "runs.log"
	errorsLog = "errors.log"
)

const logTimeLayout = time.RFC3339

func appendLog(dir, name, line string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	_, err = f.WriteString(time.Now().Format(logTimeLayout) + "\t" + oneLine(line) + "\n")
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

func oneLine(s string) string {
	return strings.NewReplacer("\r", " ", "\n", " ").Replace(s)
}
