package controller

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/retailprice"
)

// retailOfficialPricesHandler fetches public tariffs without supply credentials or administrator URLs.
type retailOfficialPricesHandler struct{}

// Type gives the worker a separate lease and an operator-visible run history.
func (retailOfficialPricesHandler) Type() string { return "retail_official_prices" }

// Interval 正常每六小时核价；上轮失败且官网价临期或已因来源异常过期时，每小时重试，防止故障恢复后错过续期窗口。
func (h retailOfficialPricesHandler) Interval() time.Duration {
	const normal = 6 * time.Hour
	// 常规轮询只读最近一条任务；失败后尚未到最早重试时间时不重复解析整张价表。
	latest, err := model.GetLatestSystemTask(h.Type())
	now := time.Now().Unix()
	if err != nil || latest == nil || latest.Status != model.SystemTaskStatusFailed || now-latest.UpdatedAt < 3600 {
		return normal
	}
	book, _, err := model.GetRetailPriceBook()
	if err != nil {
		return normal
	}
	for _, m := range book.Models {
		// 只重试临期或已过期且来源异常的模型；过期促销、待复核价格不能触发重试。
		reason := book.OfficialPriceChecks[m.ID].Reason
		if m.PriceMode == "official" && m.ValidUntil <= now+48*3600 &&
			(reason == retailprice.OfficialPriceReasonUnavailable || reason == retailprice.OfficialPriceReasonParse) {
			return time.Hour
		}
	}
	return normal
}

// NewPayload takes no client input. The two supported sources are compile-time constants.
func (retailOfficialPricesHandler) NewPayload() any { return nil }

// Enabled avoids changing an unconfigured or paused retail book.
func (retailOfficialPricesHandler) Enabled() bool {
	if !common.IsRetailSite() {
		return false
	}
	book, _, err := model.GetRetailPriceBook()
	return err == nil && book.Enabled
}

// fetchOfficialPrices rejects redirects and unexpectedly large or unrecognized documents.
// External I/O completes before taking the price-book lock.
func fetchOfficialPrices(ctx context.Context, url string) (retailprice.OfficialFeed, error) {
	if url != retailprice.OpenAIPriceURL && url != retailprice.ClaudePriceURL {
		return retailprice.OfficialFeed{}, retailprice.ErrConfig
	}
	client := http.Client{Timeout: 12 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return retailprice.OfficialFeed{}, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return retailprice.OfficialFeed{}, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return retailprice.OfficialFeed{}, fmt.Errorf("official pricing %s: HTTP %d", url, resp.StatusCode)
	}
	const limit = 1 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil {
		return retailprice.OfficialFeed{}, err
	}
	if len(raw) > limit {
		return retailprice.OfficialFeed{}, retailprice.ErrConfig
	}
	prices := retailprice.ParseOfficialFeed(url, string(raw))
	if prices.TextFailed || prices.ImageFailed || len(prices.Prices) == 0 {
		// 仍提交独立核验成功的分区，另一个分区标记解析失败。
		return prices, fmt.Errorf("incomplete standard pricing tables at %s", url)
	}
	return prices, nil
}

// Run records verified, manual and unmatched IDs. A partial failure can update the
// successful vendor and stays visible as a failed run for the missing source.
func (retailOfficialPricesHandler) Run(ctx context.Context, task *model.SystemTask, runnerID string) {
	var result map[string][]string
	err := model.UpdateSystemTaskState(task.TaskID, runnerID, nil)
	if err == nil && common.IsRetailSite() {
		feeds := map[string]retailprice.OfficialFeed{}
		var parseFailures, fetchFailures []string
		for _, url := range []string{retailprice.OpenAIPriceURL, retailprice.ClaudePriceURL} {
			prices, readErr := fetchOfficialPrices(ctx, url)
			err = errors.Join(err, readErr)
			if prices.Prices != nil {
				if readErr != nil {
					parseFailures = append(parseFailures, url)
				}
				feeds[url] = prices
			} else {
				fetchFailures = append(fetchFailures, url)
			}
		}
		_, version, readErr := model.GetRetailPriceBook()
		if readErr == nil {
			// 两家均失败时也要撤销旧候选的确认资格，不续期、不改现价。
			result, readErr = model.SyncOfficialRetailPrices(ctx, version, feeds, time.Now().Unix())
			if readErr == nil {
				result[retailprice.OfficialPriceReasonParse] = parseFailures
				result[retailprice.OfficialPriceReasonUnavailable] = fetchFailures
			}
		}
		err = errors.Join(err, readErr)
	}
	status := model.SystemTaskStatusSucceeded
	if err != nil {
		status = model.SystemTaskStatusFailed
	}
	finishSystemTaskHandler(task, runnerID, status, result, err)
}
