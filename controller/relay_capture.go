package controller

import (
	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/pkg/relaycapture"
	"github.com/gin-gonic/gin"
	"net/http"
	"strconv"
)

// CapturePolicy updates the local retail instance synchronously; the next request reads the new policy.
func CapturePolicy(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !common.IsRetailSite() {
		c.Status(404)
		return
	}
	if c.Request.Method == http.MethodPut {
		var p relaycapture.Policy
		if err := c.ShouldBindJSON(&p); err != nil {
			c.JSON(400, gin.H{"error": "invalid policy"})
			return
		}
		if err := relaycapture.Default.Configure(p); err != nil {
			c.JSON(400, gin.H{"error": err.Error()})
			return
		}
	}
	c.JSON(200, gin.H{"policy": relaycapture.Default.Config(), "skipped": relaycapture.Default.Skipped()})
}

// CaptureSamples serves only ring members, never a caller-supplied filesystem path.
func CaptureSamples(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	if !common.IsRetailSite() {
		c.Status(404)
		return
	}
	if id := c.Param("id"); id != "" {
		r, err := relaycapture.Default.OpenDetail(c.Param("group"), id)
		if err != nil {
			c.Status(404)
			return
		}
		defer r.Close()
		c.DataFromReader(200, -1, "application/json", r, nil)
		return
	}
	data, err := relaycapture.Default.Records(c.Param("group"), c.Param("id"))
	if err != nil {
		c.Status(404)
		return
	}
	c.JSON(200, data)
}

// CapturePreview 复用原始样本的站点、管理员和保留期限制；预览出错不降级为整包传输。
func CapturePreview(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	c.Header("X-Content-Type-Options", "nosniff")
	if !common.IsRetailSite() {
		c.Status(404)
		return
	}
	d, err := relaycapture.Default.OpenDetail(c.Param("group"), c.Param("id"))
	if err != nil {
		c.Status(404)
		return
	}
	defer d.Close()
	if raw := c.Param("index"); raw != "" {
		index, err := strconv.Atoi(raw)
		if err != nil {
			c.Status(404)
			return
		}
		image, mime, err := d.Image(c.Request.Context(), index)
		if err != nil {
			c.Status(404)
			return
		}
		c.DataFromReader(200, -1, mime, image, nil)
		return
	}
	preview, err := d.Preview(c.Request.Context())
	if err != nil {
		c.Status(422)
		return
	}
	c.JSON(200, preview)
}
