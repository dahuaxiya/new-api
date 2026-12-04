package logger

import (
	"context"
	"errors"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/QuantumNous/new-api/common"
)

var managedLogName = regexp.MustCompile(`^oneapi-[0-9]{14}\.log$`)

// RunFileRetention rotates retail logs hourly and expires closed files seven days after their last write.
func RunFileRetention(ctx context.Context) {
	if *common.LogDir == "" {
		return
	}
	ticker := time.NewTicker(time.Hour)
	defer ticker.Stop()
	for {
		n, err := expireFiles(*common.LogDir, GetCurrentLogPath(), time.Now().Add(-7*24*time.Hour))
		log.Printf("retail file log retention: days=7 removed=%d error=%v", n, err)
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			// Rotate even on quiet instances so old entries do not accumulate in a single active file.
			if err := rotateFile(); err != nil {
				log.Print(err)
			}
		}
	}
}

// expireFiles removes only closed, regular application log files. A failed removal is retried on the next pass.
func expireFiles(dir, active string, cutoff time.Time) (int, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return 0, err
	}
	var failures error
	removed := 0
	for _, entry := range entries {
		path := filepath.Join(dir, entry.Name())
		if path == active || !managedLogName.MatchString(entry.Name()) || !entry.Type().IsRegular() {
			continue
		}
		info, err := entry.Info()
		if err == nil && info.Mode().IsRegular() && !info.ModTime().After(cutoff) {
			err = os.Remove(path)
			if err == nil {
				removed++
			}
		}
		// The manual cleanup endpoint can remove the same closed file concurrently.
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			failures = errors.Join(failures, err)
		}
	}
	return removed, failures
}
