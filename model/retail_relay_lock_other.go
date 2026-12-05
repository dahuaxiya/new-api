//go:build !linux && !darwin

package model

import "os"

// tryRetailOwnerLock 在没有进程锁凭据的平台禁用孤单释放；已结束且有结算凭据的请求仍可恢复。
func tryRetailOwnerLock(f *os.File) bool { return false }
