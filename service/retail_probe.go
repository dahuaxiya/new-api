package service

import (
	"context"
	"errors"
	"sync"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/gin-gonic/gin"
)

type probeKey struct {
	userID  int
	product string
}

// 同一进程的不同标签页共用名额。这里不代替数据库钱包锁，也不限制正常 Studio 对话。
var studioProbes = struct {
	sync.Mutex
	groups map[probeKey]*probeGroup
}{groups: make(map[probeKey]*probeGroup)}

type probeGroup struct {
	active   int // 由 studioProbes 的锁保护，包括尚未进入预扣的请求。
	mu       sync.Mutex
	held     int
	released chan struct{}
}

type probeSlot struct {
	group *probeGroup
	held  bool
}

const probeSlotKey = "retail_studio_probe_slot"

// BeginStudioProbe 在已授权的商品内申请一个探测名额，每个请求只能调用一次。
// @param c 已经校验过用户和商品归属的工作台请求。
// @param product 服务端读取的当前分组，普通对话不走本入口。
// @return 超出并发时返回 nil；成功时调用方必须 defer 一次释放函数。
func BeginStudioProbe(c *gin.Context, product retailprice.Product) func() {
	key := probeKey{userID: c.GetInt("id"), product: product.ID}
	studioProbes.Lock()
	defer studioProbes.Unlock()
	group := studioProbes.groups[key]
	if group == nil {
		group = &probeGroup{released: make(chan struct{})}
		studioProbes.groups[key] = group
	}
	if group.active >= product.ProbeLimit() {
		return nil
	}
	group.active++
	slot := &probeSlot{group: group}
	c.Set(probeSlotKey, slot)
	return func() {
		// 只有真正预扣成功的请求结束才可能释放余额。等待者自己退出不能唤醒彼此。
		if slot.held {
			group.mu.Lock()
			group.held--
			close(group.released)
			group.released = make(chan struct{})
			group.mu.Unlock()
		}
		studioProbes.Lock()
		group.active--
		if group.active == 0 {
			delete(studioProbes.groups, key)
		}
		studioProbes.Unlock()
	}
}

// reserve 只在同组有预扣未结算时等待余额。预扣事务失败会整体回滚，此时还没有发出上游调用。
// @param ctx 浏览器请求的取消信号，取消后不再尝试入账。
// @param reserveCharge 单次钱包预扣事务，每次执行都重新校验报价、授权和预算。
// @return 首次成功的预扣额度或最终拒绝原因；绝不重放已成功的预扣或上游调用。
func (slot *probeSlot) reserve(ctx context.Context, reserveCharge func() (int, error)) (int, error) {
	for {
		quota, released, err := slot.tryReserve(ctx, reserveCharge)
		if released == nil {
			return quota, err
		}
		// 等待期间不持有事务或锁；余额确实不足时，最后一笔已预扣请求结束后直接返回拒绝。
		select {
		case <-released:
		case <-ctx.Done():
			return 0, ctx.Err()
		}
	}
}

// tryReserve 在同一把锁下做一次短预扣并决定是否等待，以免在检查余额和订阅通知之间错过结算。
// @param ctx 请求取消后不再启动新的钱包事务。
// @param reserveCharge 仅执行本地预扣，不能包含上游推理。
// @return 预扣额度、可等待的结算通知和事务结果。没有通知时必须直接结束。
func (slot *probeSlot) tryReserve(ctx context.Context, reserveCharge func() (int, error)) (int, <-chan struct{}, error) {
	group := slot.group
	group.mu.Lock()
	// 数据库回调异常退出也必须解锁，否则同组已预扣的请求会卡在释放名额的步骤。
	defer group.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return 0, nil, err
	}
	quota, err := reserveCharge()
	if err == nil {
		slot.held = true
		group.held++
	} else if group.held > 0 && (errors.Is(err, model.ErrRetailQuota) || errors.Is(err, retailprice.DailyBudget)) {
		// 单笔限额不会因为其他探测结束而改变，只有余额和当日可用额度可能恢复。
		return 0, group.released, err
	}
	return quota, nil, err
}
