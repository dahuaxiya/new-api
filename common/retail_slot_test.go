package common

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// TestRetailSlotOwner 验证槽位重用、旧版本指针和取消等待都不能触发错误接管。
func TestRetailSlotOwner(t *testing.T) {
	path := filepath.Join(t.TempDir(), "owner")
	for _, text := range []string{"blue new\n", "green old\n", "green new\n"} {
		if err := os.WriteFile(path, []byte(text), 0600); err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
		got := waitForOwner(ctx, path, "green new\n", time.Millisecond)
		cancel()
		if got != (text == "green new\n") || waitForOwner(ctx, path, text, time.Millisecond) {
			t.Fatalf("unexpected ownership for %q", text)
		}
	}
}

// TestRetailSlotStartup 普通主节点不受影响，禁止候选沿用会执行迁移的主节点启动方式。
func TestRetailSlotStartup(t *testing.T) {
	original := IsMasterNode
	t.Cleanup(func() { IsMasterNode = original })
	IsMasterNode = true
	t.Setenv("SITE_MODE", "retail")
	t.Setenv("VERSION", "new")
	t.Setenv("RETAIL_SLOT", "")
	if ValidateRetailSlot() != nil || !OwnsScheduledTasks() {
		t.Fatal("ordinary master must still run scheduled tasks")
	}
	t.Setenv("RETAIL_SLOT", "green")
	if ValidateRetailSlot() == nil {
		t.Fatal("candidate allowed to migrate shared database")
	}
	IsMasterNode = false
	if OwnsScheduledTasks() {
		t.Fatal("unpromoted replica owns scheduled tasks")
	}
}
