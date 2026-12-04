package logger

import (
	"github.com/stretchr/testify/require"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestFileRetentionBoundary covers expiry at exactly seven days, repeat cleanup, and protected paths.
func TestFileRetentionBoundary(t *testing.T) {
	dir := t.TempDir()
	cutoff := time.Unix(1800000000, 0)
	active := "oneapi-20261201000000.log"
	expired := "oneapi-20261127000000.log"
	recent := "oneapi-20261128000000.log"
	for _, name := range []string{active, expired, recent, "unknown.log", "new-api.db"} {
		path := filepath.Join(dir, name)
		require.NoError(t, os.WriteFile(path, nil, 0600))
		stamp := cutoff
		if name == recent {
			stamp = stamp.Add(time.Second)
		}
		require.NoError(t, os.Chtimes(path, stamp, stamp))
	}
	link := filepath.Join(dir, "oneapi-20261125000000.log")
	require.NoError(t, os.Symlink(filepath.Join(dir, "new-api.db"), link))
	require.NoError(t, os.Mkdir(filepath.Join(dir, "oneapi-20261124000000.log"), 0700))
	for _, want := range []int{1, 0} {
		n, err := expireFiles(dir, filepath.Join(dir, active), cutoff)
		require.NoError(t, err)
		require.Equal(t, want, n)
	}
	require.NoFileExists(t, filepath.Join(dir, expired))
	entries, err := os.ReadDir(dir)
	require.NoError(t, err)
	require.Len(t, entries, 6)
}
