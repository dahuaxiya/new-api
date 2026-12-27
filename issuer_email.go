package main

import (
	"context"
	"errors"
	"log"
	"net/http"
	"os/signal"
	"syscall"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/model"
	"github.com/gin-gonic/gin"
)

// serveIssuerEmail 只供尚不能无损升级主进程的 SQLite 托管站使用。仅在本机反代后暴露邮箱后通道。
func serveIssuerEmail() error {
	if err := common.InitSessionCookieSettings(); err != nil {
		return err
	}
	if err := common.ValidateSiteSSO(); err != nil {
		return err
	}
	if common.SiteMode() != "hosting" || common.SiteSSO() == nil {
		return errors.New("issuer configuration required")
	}
	if err := model.OpenIssuerEmailIndex("/data/claims.db", "file:/issuer/new-api.db?mode=ro"); err != nil {
		return err
	}
	gin.SetMode(gin.ReleaseMode)
	router := gin.New()
	// 精确注册一个操作，不接管换码、登出或任何普通用户请求。禁用请求日志以免保存邮箱。
	router.POST("/api/site-sso/email", func(c *gin.Context) {
		c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 1024)
		c.Params = gin.Params{{Key: "action", Value: "email"}}
		controller.SiteSSOBackchannel(c)
	})
	server := &http.Server{Addr: ":3000", Handler: router, ReadTimeout: 3 * time.Second, WriteTimeout: 4 * time.Second, IdleTimeout: 15 * time.Second}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	done := make(chan error, 1)
	go func() { done <- server.ListenAndServe() }()
	// 旧主进程不会建立新索引，定期补齐已成功换码的账号。数据库短暂忙时保留已有索引再试。
	ticker := time.NewTicker(10 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return server.Shutdown(context.Background())
		case err := <-done:
			return err
		case <-ticker.C:
			if model.RefreshIssuerEmailIndex() != nil {
				log.Print("issuer index refresh failed")
			}
		}
	}
}
