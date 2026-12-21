package controller

import (
	"context"
	"errors"
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/retailprice"
	"github.com/gin-gonic/gin"
	"io"
	"net/http"
	"os"
	"slices"
	"time"
)

type xingVariant struct {
	Plugin string `json:"plugin_key"`
	Mode   string `json:"billing_mode"`
	Expr   string `json:"billing_expr"`
}

type xingRow struct {
	Variants []xingVariant `json:"billing_plugin_variants"`
	Name     string        `json:"model_name"`
	Groups   []string      `json:"enable_groups"`
	Mode     string        `json:"billing_mode"`
	Expr     string        `json:"billing_expr"`
}

// readXingCatalog reads the fixed public feed without credentials; oversized, redirected or incomplete responses cannot authorize prices.
func readXingCatalog(ctx context.Context) ([]xingRow, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, retailprice.XingPricingURL, nil)
	if err != nil {
		return nil, err
	}
	client := http.Client{Timeout: 8 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	r, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer r.Body.Close()
	if r.StatusCode != 200 {
		return nil, retailprice.ErrExpired
	}
	const limit = 4 << 20
	raw, err := io.ReadAll(io.LimitReader(r.Body, limit+1))
	if err != nil || len(raw) > limit {
		return nil, retailprice.ErrExpired
	}
	var data struct {
		Success bool      `json:"success"`
		Rows    []xingRow `json:"data"`
	}
	if common.Unmarshal(raw, &data) != nil || !data.Success || len(data.Rows) == 0 {
		return nil, retailprice.ErrExpired
	}
	return data.Rows, nil
}

// matchXingRule 只接受组内唯一的模型合同。视频由 xAI 插件报价，不能回退到文本倍率。
func matchXingRule(rows []xingRow, ch int, group, name string, now int64) (retailprice.XingTariff, error) {
	var out retailprice.XingTariff
	found := false
	for _, r := range rows {
		if r.Name != name || !slices.Contains(r.Groups, group) {
			continue
		}
		if found {
			return out, retailprice.ErrConfig
		}
		var s retailprice.XingTariff
		var e error
		if retailprice.IsXingVideo(name) {
			// 同时存在多份合同无法确定实际计费路径，暂停该项，等待上游规则明确。
			if group != "Grok-Ultra" || r.Mode != "" || r.Expr != "" || len(r.Variants) != 1 || r.Variants[0].Plugin != "xai" || r.Variants[0].Mode != "tiered_expr" {
				return out, retailprice.ErrConfig
			}
			s, e = retailprice.ParseXingVideoTariff(r.Variants[0].Expr)
		} else if r.Mode == "tiered_expr" {
			s, e = retailprice.ParseXingTariff(r.Expr)
		} else {
			return out, retailprice.ErrConfig
		}
		if e != nil {
			return out, e
		}
		s.Channel, s.Group, s.Model, s.Checked = ch, group, name, now
		out = s
		found = true
	}
	if !found {
		return out, retailprice.ErrExpired
	}
	return out, nil
}

// PutRetailXingTariff accepts selection only. Initial enrollment requires a fresh matching contract and a currently authorized route.
func PutRetailXingTariff(c *gin.Context) {
	var in struct {
		Product string `json:"product"`
		Model   string `json:"model"`
		Enabled *bool  `json:"enabled"`
		Version *int64 `json:"expected_version"`
	}
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 4096)
	if !common.IsRetailSite() || c.ShouldBindJSON(&in) != nil || in.Enabled == nil || in.Version == nil || in.Product == "" || in.Model == "" {
		retailPricingManagementError(c, retailprice.ErrConfig)
		return
	}
	// 旧版任务会按旧结构重写价格快照，必须等旧实例退出才能写入视频秒价字段。
	if retailprice.IsXingVideo(in.Model) && os.Getenv("RETAIL_SLOT") != "" && !common.OwnsScheduledTasks() {
		common.ApiErrorStatus(c, http.StatusServiceUnavailable, common.NewMessage("Please try again later."))
		return
	}
	ctx := c.Request.Context()
	b, v, err := model.GetQuotableRetailPriceBook()
	if err == nil && v != *in.Version {
		err = model.ErrRetailPriceConflict
	}
	if err == nil {
		if !*in.Enabled {
			v, err = model.WriteXingTariffs(ctx, v, c.GetInt("id"), nil, in.Product, in.Model)
		} else {
			idx := slices.IndexFunc(b.Products, func(p retailprice.Product) bool { return p.ID == in.Product })
			mi := slices.IndexFunc(b.Models, func(m retailprice.Model) bool {
				return m.ID == in.Model && m.SupportsXingTariff()
			})
			if idx < 0 || mi < 0 {
				err = retailprice.ErrConfig
			} else {
				ch, g, name, ok := b.XingTarget(b.Products[idx], in.Model)
				if !ok {
					err = retailprice.ErrConfig
				} else {
					var rows []xingRow
					rows, err = readXingCatalog(ctx)
					if err == nil {
						var s retailprice.XingTariff
						s, err = matchXingRule(rows, ch, g, name, time.Now().Unix())
						if err == nil {
							v, err = model.WriteXingTariffs(ctx, v, c.GetInt("id"), map[string]map[string]retailprice.XingTariff{in.Product: {in.Model: s}}, "", "")
						}
					}
				}
			}
		}
	}
	if err != nil {
		retailPricingManagementError(c, err)
		return
	}
	c.JSON(200, gin.H{"success": true, "data": gin.H{"version": v}})
}

type retailXingHandler struct{}

// Type identifies the job in the shared database scheduler.
func (retailXingHandler) Type() string { return "retail_xing_model_tariffs" }

// Interval bounds the time before a changed supplier price is observed.
func (retailXingHandler) Interval() time.Duration { return time.Minute }

// NewPayload leaves external sources and credentials outside scheduler input.
func (retailXingHandler) NewPayload() any { return nil }

// Enabled avoids network access until at least one model is enrolled.
func (retailXingHandler) Enabled() bool {
	b, _, e := model.GetRetailPriceBook()
	return common.IsRetailSite() && e == nil && b.Enabled && len(b.XingTariffs) > 0
}

// Run pauses individual malformed/missing contracts; transport failures keep the last snapshot only until its short expiry.
func (retailXingHandler) Run(ctx context.Context, task *model.SystemTask, runner string) {
	b, v, err := model.GetRetailPriceBook()
	if err == nil && b.Enabled && len(b.XingTariffs) > 0 {
		var rows []xingRow
		rows, err = readXingCatalog(ctx)
		if err == nil {
			now := time.Now().Unix()
			var parseErr error
			for _, models := range b.XingTariffs {
				for k, old := range models {
					s, e := matchXingRule(rows, old.Channel, old.Group, old.Model, now)
					if e != nil {
						old.Checked = 0
						models[k] = old
						parseErr = e
					} else {
						models[k] = s
					}
				}
			}
			_, err = model.WriteXingTariffs(ctx, v, 0, b.XingTariffs, "", "")
			err = errors.Join(err, parseErr)
		}
	}
	status := model.SystemTaskStatusSucceeded
	if err != nil {
		status = model.SystemTaskStatusFailed
	}
	finishSystemTaskHandler(task, runner, status, nil, err)
}
