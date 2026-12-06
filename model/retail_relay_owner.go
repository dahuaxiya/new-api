package model

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"

	"github.com/QuantumNous/new-api/common"
	"github.com/google/uuid"
)

var retailOwnerOnce sync.Once
var retailOwnerID string
var retailLiveRelays sync.Map
var retailOwnerHandle atomic.Pointer[os.File]

// TryRetailExecutionLock 试取磁盘上的执行锁。调用方必须保持文件句柄打开，且在持锁时保留该文件。
func TryRetailExecutionLock(f *os.File) bool { return tryRetailOwnerLock(f) }

// retailOwnerMarker 只接受服务生成的 UUID。不同节点没挂载同一目录时看不到对方凭据，必须保留预留。
func retailOwnerMarker(owner string) string {
	id, err := uuid.Parse(owner)
	if err != nil || id.String() != owner || common.LogDir == nil || *common.LogDir == "" {
		return ""
	}
	return filepath.Join(*common.LogDir, ".retail-relay-owners", owner)
}

// TrackRetailRelay 在同步请求预留前登记。进程持有唯一文件锁直至退出；单个请求结束仅移除本进程的活跃项。
func TrackRetailRelay(id string) (string, func()) {
	retailOwnerOnce.Do(func() {
		owner := uuid.NewString()
		path := retailOwnerMarker(owner)
		if path == "" || os.MkdirAll(filepath.Dir(path), 0700) != nil {
			return
		}
		f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
		if err != nil {
			return
		}
		if !tryRetailOwnerLock(f) {
			_ = f.Close()
			return
		}
		retailOwnerID = owner
		retailOwnerHandle.Store(f)
	})
	if retailOwnerID == "" {
		return "", func() {}
	}
	retailLiveRelays.Store(id, true)
	return retailOwnerID, func() { retailLiveRelays.Delete(id) }
}

// retailRelayStopped 只采信同一请求已退出或历史进程锁已由内核释放。不存在文件、权限错误和时间差都不是退出凭据。
func retailRelayStopped(owner, id string) bool {
	path := retailOwnerMarker(owner)
	if path == "" {
		return false
	}
	if _, active := retailLiveRelays.Load(id); active {
		return false
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	if retailOwnerHandle.Load() != nil && retailOwnerID == owner {
		return true
	}
	return tryRetailOwnerLock(f)
}
