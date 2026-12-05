//go:build linux || darwin

package model

import (
	"os"

	"golang.org/x/sys/unix"
)

// tryRetailOwnerLock 使用非阻塞排他锁。文件绝不替换，进程退出或关闭句柄才释放这把锁。
func tryRetailOwnerLock(f *os.File) bool {
	return unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB) == nil
}
