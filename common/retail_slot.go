package common

import (
	"context"
	"errors"
	"os"
	"sync/atomic"
	"time"
)

const retailOwnerFile = "/run/new-api/retail-task-owner"

var retailTaskOwner atomic.Bool

// ValidateRetailSlot 只允许在已初始化的零售库上以从节点路径启动，防止候选实例迁移旧版仍在使用的表。
func ValidateRetailSlot() error {
	slot := os.Getenv("RETAIL_SLOT")
	if slot == "" {
		return nil
	}
	if !IsRetailSite() || (slot != "blue" && slot != "green") || IsMasterNode ||
		os.Getenv("VERSION") == "" || os.Getenv("FRONTEND_BASE_URL") != "" {
		return errors.New("invalid retail blue-green node configuration")
	}
	if _, err := os.ReadFile(retailOwnerFile); err != nil {
		return err
	}
	return nil
}

// OwnsScheduledTasks 区分启动迁移权限与定时任务职责。普通从节点不能通过等待自动升为主节点。
func OwnsScheduledTasks() bool {
	return IsMasterNode || retailTaskOwner.Load()
}

// WaitRetailTaskOwner 在 HTTP 服务之外等待交接。只读挂载由持锁发布器在旧容器正常退出后原子更新。
func WaitRetailTaskOwner(ctx context.Context) bool {
	slot := os.Getenv("RETAIL_SLOT")
	if slot == "" {
		return true
	}
	if !waitForOwner(ctx, retailOwnerFile, slot+" "+Version+"\n", time.Second) {
		return false
	}
	// 现有部分任务只有进程级生命周期，不能通过切回文件撤销；下一次交接必须等本进程退出。
	retailTaskOwner.Store(true)
	return true
}

// waitForOwner 同时核对槽位和版本，文件暂时不可读或仍指向前一次使用该槽位的版本时不得自行接管。
func waitForOwner(ctx context.Context, path, expected string, interval time.Duration) bool {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for ctx.Err() == nil {
		if owner, err := os.ReadFile(path); err == nil && string(owner) == expected {
			return ctx.Err() == nil
		}
		select {
		case <-ctx.Done():
			return false
		case <-ticker.C:
		}
	}
	return false
}
