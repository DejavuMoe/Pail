//go:build !windows

package safepath

import (
	"os"
	"time"
)

func setTimes(f *os.File, t time.Time) error { return os.Chtimes(f.Name(), t, t) }
