//go:build !linux

package local

import (
	"os"
	"time"
)

// changeTime: not read here, so size and date decide alone.
func changeTime(os.FileInfo) time.Time { return time.Time{} }

func linked(os.FileInfo) bool { return false }
