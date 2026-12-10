package controller

import (
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
)

// RecordWelcomeVisit records a retail browser visit against its authenticated account only.
func RecordWelcomeVisit(c *gin.Context) {
	if !common.IsRetailSite() {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	identity, ok := requireBrowserSession(c)
	if !ok {
		return
	}
	// Personal API tokens can carry a synthetic session identity, but cannot represent a browser visit.
	if c.GetBool("use_access_token") || strings.HasPrefix(identity.SessionID, "pat:") {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	var input struct {
		Visit string `json:"visit_id"`
	}
	// A visit contains only one UUID. Bound decoding independently of the larger relay body limit.
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
	if c.ShouldBindJSON(&input) != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	id, err := uuid.Parse(input.Visit)
	if err != nil || id.String() != input.Visit || id == uuid.Nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	visible, err := model.RecordWelcomeVisit(model.DB.WithContext(c.Request.Context()), identity.UserID, input.Visit, common.GetTimestamp())
	if err != nil {
		c.AbortWithStatus(http.StatusInternalServerError)
		return
	}
	common.ApiSuccess(c, gin.H{"visible": visible})
}
