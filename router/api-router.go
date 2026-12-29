package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"

	// Import oauth package to register providers via init()
	_ "github.com/QuantumNous/new-api/oauth"

	"github.com/gin-contrib/gzip"
	"github.com/gin-gonic/gin"
)

// SetApiRouter registers management APIs with their required authentication.
// Personal quota reads share dashboard session revocation and rate limits.
// @param router 注册 API 路由的 Gin 引擎。
func SetApiRouter(router *gin.Engine) {
	apiRouter := router.Group("/api")
	apiRouter.Use(middleware.SiteBoundary())
	apiRouter.Use(middleware.SiteIdentityBoundary())
	apiRouter.Use(middleware.RouteTag("api"))
	apiRouter.Use(gzip.Gzip(gzip.DefaultCompression))
	apiRouter.Use(middleware.AccessTokenAudit())
	apiRouter.Use(middleware.BodyStorageCleanup()) // 清理请求体存储
	apiRouter.Use(middleware.GlobalAPIRateLimit())
	anonymousRequestBodyLimit := middleware.AnonymousRequestBodyLimit()
	{
		retailAdmin := apiRouter.Group("/retail/admin", middleware.RootAuth(), middleware.DisableCache())
		retailAdmin.GET("/key-library", controller.GetRetailKeyLibrary)
		retailAdmin.PUT("/key-library", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-supply-groups"), controller.PutRetailKeyLibrary)
		retailAdmin.GET("/credentials", controller.GetRetailCredentials)
		retailAdmin.PUT("/credentials", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-supply-groups"), controller.PutRetailCredential)
		retailAdmin.GET("/accounting", controller.RetailAccounting)
		// 经营汇总允许管理员只读查询，其余采购、改价和退款接口仍要求 root。
		apiRouter.GET("/retail/admin/usage-costs", middleware.AdminAuth(), middleware.DisableCache(), controller.RetailUsageCosts)
		retailAdmin.GET("/supplies", controller.RetailSupplies)
		retailAdmin.POST("/supplies/groups", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-supply-groups"), controller.CreateRetailSupplyGroup)
		retailAdmin.PUT("/pricing/model-tariff", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-pricing"), controller.PutRetailXingTariff)
		retailAdmin.GET("/pricing", controller.GetRetailPricingAdmin)
		retailAdmin.GET("/model-token-limits", controller.GetRetailModelTokenLimits)
		retailAdmin.PUT("/model-token-limits", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-pricing"), controller.PutRetailModelTokenLimits)
		retailAdmin.PUT("/pricing/group-order", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-pricing"), controller.PutRetailGroupOrder)
		retailAdmin.PUT("/pricing/probe-concurrency", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-pricing"), controller.PutRetailProbeConcurrency)
		retailAdmin.PUT("/pricing/model-listing", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-pricing"), controller.PutRetailModelListing)
		retailAdmin.GET("/pricing/public-rates", middleware.UserCriticalRateLimit("retail-public-rates"), controller.GetRetailPublicRates)
		retailAdmin.PUT("/pricing/site-rates", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-pricing"), controller.PutRetailSiteRates)
		retailAdmin.GET("/pricing/group-bindings", controller.GetRetailGroupBindings)
		retailAdmin.PUT("/pricing/group-bindings", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-pricing"), controller.PutRetailGroupBindings)
		retailAdmin.POST("/pricing/group-bindings/sync", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-pricing"), controller.SyncRetailGroupBindings)
		retailAdmin.POST("/pricing/preview", middleware.SessionCookieOriginGuard(), controller.PreviewRetailPricing)
		retailAdmin.POST("/pricing/official-draft", middleware.SessionCookieOriginGuard(), controller.GenerateRetailOfficialDraft)
		retailAdmin.POST("/pricing/official-sync", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-pricing"), controller.SyncRetailOfficialPrices)
		retailAdmin.PUT("/pricing/official-threshold", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-pricing"), controller.SetRetailOfficialPriceReviewThreshold)
		retailAdmin.PUT("/pricing/model-price", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-pricing"), controller.SetRetailModelPrice)
		retailAdmin.POST("/pricing/group-launch", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-pricing"), controller.LaunchRetailGroup)
		retailAdmin.PUT("/pricing/group-factor", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-pricing"), controller.SetRetailGroupFactor)
		retailAdmin.PUT("/pricing/group-name", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-pricing"), controller.RenameRetailGroup)
		retailAdmin.POST("/pricing/group-listing", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-pricing"), controller.RetailGroupListing)
		retailAdmin.POST("/pricing/group-deletion", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-pricing"), controller.DeleteRetailGroup)
		retailAdmin.PUT("/pricing", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-pricing"), controller.PutRetailPricingAdmin)
		retailAdmin.POST("/pricing/rates", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-pricing"), controller.ImportRetailRates)
		retailUser := apiRouter.Group("/retail", middleware.UserAuth(), middleware.DisableCache())
		apiRouter.GET("/retail/availability", middleware.DisableCache(), controller.GetRetailAvailability)
		// The model square is public, but its price view is fixed to the default
		// group in the handler so anonymous callers cannot inspect other groups.
		apiRouter.GET("/retail/public/catalog", middleware.DisableCache(), controller.GetPublicRetailCatalog)
		retailUser.GET("/catalog", controller.GetRetailCatalog)
		retailUser.GET("/usage-costs", controller.RetailSelfUsageCosts)
		retailUser.GET("/studio", controller.GetRetailStudio)
		retailUser.POST("/studio/runs/:id", middleware.SessionCookieOriginGuard(), controller.StartStudioRun(router))
		retailUser.GET("/studio/runs/:id", controller.GetStudioRun)
		retailUser.DELETE("/studio/runs/:id", middleware.SessionCookieOriginGuard(), controller.StopStudioRun)
		retailUser.GET("/studio/media/:id/:role", controller.ReadStudioMedia)
		retailUser.GET("/studio/history", controller.ListStudioHistory)
		retailUser.GET("/studio/history/:id", controller.ReadStudioHistory)
		retailUser.PUT("/studio/history/:id", middleware.SessionCookieOriginGuard(), controller.PutStudioHistory)
		retailUser.DELETE("/studio/history/:id", middleware.SessionCookieOriginGuard(), controller.DeleteStudioHistory)
		retailUser.GET("/keys/:id/pricing", controller.GetRetailKeyPricing)
		retailUser.PUT("/keys/:id/pricing", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-key-pricing"), controller.PutRetailKeyPricing)
		retailAdmin.POST("/charges/:id/refund", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-review"), controller.RefundRetailReservation)
		retailAdmin.POST("/costs", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("retail-cost"), controller.PutRetailCost)
		apiRouter.POST("/wallet/alipay/notify", anonymousRequestBodyLimit, controller.WalletAlipayNotify)
		apiRouter.GET("/setup", controller.GetSetup)
		apiRouter.POST("/setup", anonymousRequestBodyLimit, controller.PostSetup)
		apiRouter.GET("/status", controller.GetStatus)
		apiRouter.POST("/site-sso/authorize", middleware.UserAuth(), middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("site-sso"), middleware.DisableCache(), controller.SiteSSOAuthorize)
		apiRouter.POST("/site-sso/:action", anonymousRequestBodyLimit, middleware.DisableCache(), controller.SiteSSOBackchannel)
		apiRouter.GET("/uptime/status", controller.GetUptimeKumaStatus)
		apiRouter.GET("/models", middleware.UserAuth(), controller.DashboardListModels)
		// The existing dashboard auth chain checks session revocation before reading quota.
		apiRouter.GET("/gpt-quota/self/history", middleware.DisableCache(), middleware.UserAuth(), controller.GetGPTQuotaHistorySelf)
		apiRouter.GET("/gpt-quota/self", middleware.DisableCache(), middleware.UserAuth(), controller.GetGPTQuotaSelf)
		apiRouter.POST("/gpt-hosting/wallet", middleware.AdminAuth(), middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("gpt-hosting-wallet"), controller.AdjustUserWallet)
		apiRouter.GET("/gpt-hosting/users", middleware.DisableCache(), middleware.AdminAuth(), controller.GetGPTHostingUsers)
		apiRouter.POST("/gpt-quota/users/:id/refresh", middleware.AdminAuth(), middleware.DisableCache(), middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("gpt-quota-admin"), controller.RefreshGPTQuotaUser)
		apiRouter.GET("/gpt-quota/users/:id", middleware.DisableCache(), middleware.AdminAuth(), controller.GetGPTQuotaUser)
		// Cross-system onboarding requires the live root session and same-origin
		// writes before accepting customer passwords or OAuth callback codes.
		hosting := apiRouter.Group("/gpt-hosting", middleware.UserAuth(), middleware.DisableCache())
		hosting.GET("/self", controller.GetGPTHostingSelf)
		hosting.POST("/reset-credits/query", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("hosting-reset-query"), controller.QueryHostingResetCredits)
		hosting.POST("/reset-credits/use", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("hosting-reset-use"), controller.UseHostingResetCredit)
		hosting.GET("/store", controller.GetHostingStore)
		hosting.GET("/orders", controller.GetHostingOrders)
		hosting.POST("/payment", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("hosting-payment"), controller.RequestHostingPayment)
		hosting.POST("/payment/query", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("hosting-payment-query"), controller.QueryHostingAlipayPayment)
		apiRouter.POST("/gpt-hosting/payment/alipay/notify", anonymousRequestBodyLimit, controller.HostingAlipayNotify)
		// 网关通知独立验签，不能套登录或浏览器 Origin 校验。
		apiRouter.POST("/gpt-hosting/payment/notify", anonymousRequestBodyLimit, controller.HostingPaymentNotify)
		apiRouter.GET("/gpt-hosting/payment/notify", controller.HostingPaymentNotify)
		hosting.POST("/login", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("gpt-hosting"), controller.StartGPTHostingLogin)
		hosting.POST("/finish", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("gpt-hosting"), controller.FinishGPTHostingLogin)
		hosting.POST("/retry", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("gpt-hosting"), controller.RetryGPTHostingLogin)
		hosting.POST("/pause", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("gpt-hosting"), controller.SetGPTHostingPaused)
		hosting.POST("/unbind", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("gpt-hosting"), controller.UnbindGPTHosting)
		hostingAdmin := apiRouter.Group("/gpt-hosting/admin", middleware.RootAuth(), middleware.DisableCache())
		hostingAdmin.GET("", controller.GetGPTHostingAdmin)
		hostingAdmin.GET("/store", controller.GetHostingStoreAdmin)
		hostingAdmin.POST("/store/plans", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("hosting-store-admin"), controller.PutHostingStorePlan)
		hostingAdmin.POST("/takeover/check", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("gpt-hosting-admin"), controller.CheckGPTHostingTakeover)
		hostingAdmin.POST("/takeover", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("gpt-hosting-admin"), controller.TakeoverGPTHosting)
		hostingAdmin.POST("/migrate/check", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("gpt-hosting-admin"), controller.CheckGPTHostingMigration)
		hostingAdmin.POST("/migrate/start", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("gpt-hosting-admin"), controller.StartGPTHostingMigration)
		hostingAdmin.POST("/migrate/finish", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("gpt-hosting-admin"), controller.FinishGPTHostingMigration)
		hostingAdmin.POST("/migrate/cancel", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("gpt-hosting-admin"), controller.CancelGPTHostingMigration)
		hostingAdmin.POST("/grants", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("gpt-hosting-admin"), controller.PutGPTHostingGrant)
		hostingAdmin.POST("/inventory", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("gpt-hosting-admin"), controller.PutGPTHostingInventory)
		onboarding := apiRouter.Group("/vm2api/onboarding", middleware.RootAuth(), middleware.DisableCache())
		onboarding.GET("/options", controller.GetVM2APIOnboardingOptions)
		onboarding.GET("/:request_id", controller.GetVM2APIAccount)
		onboarding.POST("", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("vm2api-onboarding"), controller.CreateVM2APIAccount)
		onboarding.POST("/:request_id/retry", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("vm2api-onboarding"), controller.RetryVM2APIAccount)
		onboarding.POST("/slots", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("vm2api-onboarding"), controller.CreateVM2APIOnboardingSlot)
		onboarding.POST("/oauth/start", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("vm2api-onboarding"), controller.VM2APIOnboardingOAuth)
		onboarding.POST("/oauth/finish", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("vm2api-onboarding"), controller.VM2APIOnboardingOAuth)
		apiRouter.POST("/gpt-quota/self/refresh", middleware.DisableCache(), middleware.UserAuth(), controller.RefreshGPTQuotaSelf)
		apiRouter.GET("/status/test", middleware.AdminAuth(), controller.TestStatus)
		apiRouter.GET("/notice", controller.GetNotice)
		apiRouter.GET("/user-agreement", controller.GetUserAgreement)
		apiRouter.GET("/privacy-policy", controller.GetPrivacyPolicy)
		apiRouter.GET("/about", controller.GetAbout)
		//apiRouter.GET("/midjourney", controller.GetMidjourney)
		apiRouter.GET("/home_page_content", controller.GetHomePageContent)
		apiRouter.GET("/pricing", middleware.DisableCache(), middleware.HeaderNavModuleAuth("pricing"), controller.GetPricing)
		perfMetricsRoute := apiRouter.Group("/perf-metrics")
		perfMetricsRoute.Use(middleware.DisableCache(), middleware.HeaderNavModulePublicOrUserAuth("pricing"))
		{
			perfMetricsRoute.GET("/summary", controller.GetPerfMetricsSummary)
			perfMetricsRoute.GET("", controller.GetPerfMetrics)
		}
		apiRouter.GET("/rankings", middleware.HeaderNavModuleAuth("rankings"), controller.GetRankings)
		apiRouter.GET("/verification", middleware.DisableCache(), middleware.EmailVerificationRateLimit(), middleware.TurnstileCheck(), controller.SendEmailVerification)
		apiRouter.GET("/reset_password", middleware.DisableCache(), middleware.CriticalRateLimit(), middleware.EmailVerificationRateLimit(), middleware.TurnstileCheck(), controller.SendPasswordResetEmail)
		apiRouter.POST("/user/reset", middleware.DisableCache(), middleware.CriticalRateLimit(), anonymousRequestBodyLimit, controller.ResetPassword)
		// OAuth routes - specific routes must come before :provider wildcard
		apiRouter.POST("/oauth/state", middleware.DisableCache(), anonymousRequestBodyLimit, controller.OAuthStateRateLimit(), middleware.TryUserAuth(), controller.GenerateOAuthCode)
		apiRouter.POST("/oauth/email/bind/start", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("account-security"), middleware.EmailVerificationRateLimit(), middleware.DisableCache(), controller.EmailBindStart)
		apiRouter.POST("/oauth/email/bind/resend", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("account-security"), middleware.EmailVerificationRateLimit(), middleware.DisableCache(), controller.EmailBindResend)
		apiRouter.POST("/oauth/email/bind", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("account-security"), middleware.DisableCache(), controller.EmailBind)
		// WeChat uses its existing authorization-code service.
		apiRouter.GET("/oauth/wechat", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.WeChatAuth)
		apiRouter.POST("/oauth/wechat/bind", middleware.UserAuth(), middleware.CriticalRateLimit(), controller.WeChatBind)
		apiRouter.GET("/oauth/telegram/login", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.TelegramLegacyAuth)
		apiRouter.POST("/oauth/telegram/bind/start", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.DisableCache(), controller.TelegramLegacyAuth)
		apiRouter.GET("/oauth/telegram/bind/:flow_token", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.TelegramLegacyAuth)
		// Standard OAuth providers (GitHub, Discord, OIDC, LinuxDO, Telegram) - unified route
		apiRouter.GET("/oauth/:provider", middleware.CriticalRateLimit(), middleware.DisableCache(), middleware.TryUserAuth(), controller.HandleOAuth)
		apiRouter.GET("/ratio_config", middleware.CriticalRateLimit(), controller.GetRatioConfig)

		apiRouter.POST("/stripe/webhook", anonymousRequestBodyLimit, controller.StripeWebhook)
		apiRouter.POST("/creem/webhook", anonymousRequestBodyLimit, controller.CreemWebhook)
		apiRouter.POST("/waffo/webhook", anonymousRequestBodyLimit, controller.WaffoWebhook)
		// :env separates test vs prod URLs so the operator can register each
		// in Pancake's matching webhook slot; handler enforces env match.
		apiRouter.POST("/waffo-pancake/webhook/:env", anonymousRequestBodyLimit, controller.WaffoPancakeWebhook)

		// Universal secure verification routes
		apiRouter.GET("/verify/methods", middleware.UserAuth(), middleware.DisableCache(), controller.GetVerificationMethods)
		apiRouter.POST("/verify", middleware.UserAuth(), middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.UniversalVerify)

		userRoute := apiRouter.Group("/user")
		{
			// 刷新与主动退出不是口令尝试。退出仍受全局 API 限制、同源及会话所有权校验。
			userRoute.POST("/auth/refresh", middleware.SessionCookieOriginGuard(), middleware.SessionRefreshRateLimit(), middleware.DisableCache(), controller.RefreshAuth)
			userRoute.POST("/auth/logout", middleware.SessionCookieOriginGuard(), middleware.DisableCache(), controller.AuthLogout)
			userRoute.POST("/register", middleware.CriticalRateLimit(), anonymousRequestBodyLimit, middleware.TurnstileCheck(), controller.Register)
			userRoute.GET("/login/encryption-key", middleware.DisableCache(), controller.GetPasswordEncryptionKey)
			userRoute.POST("/login", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, middleware.TurnstileCheck(), controller.Login)
			userRoute.POST("/login/2fa", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.Verify2FALogin)
			userRoute.POST("/login/verify", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.VerifyLogin)
			userRoute.POST("/login/passkey/begin", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.LoginPasskeyBegin)
			userRoute.POST("/login/passkey/finish", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.LoginPasskeyFinish)
			userRoute.POST("/passkey/login/begin", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.PasskeyLoginBegin)
			userRoute.POST("/passkey/login/finish", middleware.CriticalRateLimit(), middleware.DisableCache(), anonymousRequestBodyLimit, controller.PasskeyLoginFinish)
			//userRoute.POST("/tokenlog", middleware.CriticalRateLimit(), controller.TokenLog)
			userRoute.POST("/epay/notify", anonymousRequestBodyLimit, controller.EpayNotify)
			userRoute.GET("/epay/notify", controller.EpayNotify)
			userRoute.GET("/groups", controller.GetUserGroups)

			selfRoute := userRoute.Group("/")
			selfRoute.Use(middleware.DisableCache(), middleware.UserAuth())
			{
				selfRoute.GET("/sessions", middleware.DisableCache(), controller.GetLoginSessions)
				selfRoute.DELETE("/sessions/:sid", middleware.DisableCache(), controller.DeleteLoginSession)
				selfRoute.POST("/sessions/revoke-others", middleware.DisableCache(), controller.RevokeOtherLoginSessions)
				selfRoute.GET("/self/groups", controller.GetUserGroups)
				selfRoute.GET("/self", controller.GetSelf)
				selfRoute.POST("/self/welcome-visit", middleware.SessionCookieOriginGuard(), controller.RecordWelcomeVisit)
				selfRoute.GET("/self/wallet-history", controller.GetRetailWalletHistory)
				selfRoute.GET("/models", controller.GetUserModels)
				selfRoute.PUT("/self", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.UpdateSelf)
				selfRoute.DELETE("/self", middleware.DisableCache(), controller.DeleteSelf)
				accessTokenRoute := selfRoute.Group("/access_tokens")
				accessTokenRoute.Use(middleware.DisableCache())
				{
					accessTokenRoute.GET("", controller.ListAccessTokens)
					accessTokenRoute.GET("/catalog", controller.GetAccessTokenCatalog)
					accessTokenRoute.GET("/scopes", controller.GetAccessTokenScopes)
					accessTokenRoute.POST("", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("access-token"), controller.CreateAccessToken)
					accessTokenRoute.PATCH("/:id", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("access-token"), controller.UpdateAccessToken)
					accessTokenRoute.DELETE("/:id", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("access-token"), controller.DeleteAccessToken)
					accessTokenRoute.DELETE("/legacy", middleware.CriticalRateLimit(), middleware.UserCriticalRateLimit("access-token"), controller.RevokeLegacyAccessToken)
				}
				selfRoute.GET("/passkey", controller.PasskeyStatus)
				selfRoute.POST("/passkey/register/begin", middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.PasskeyRegisterBegin)
				selfRoute.POST("/passkey/register/finish", middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.PasskeyRegisterFinish)
				selfRoute.POST("/passkey/verify/begin", middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.PasskeyVerifyBegin)
				selfRoute.POST("/passkey/verify/finish", middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.PasskeyVerifyFinish)
				selfRoute.DELETE("/passkey", middleware.DisableCache(), controller.PasskeyDelete)
				selfRoute.GET("/aff", controller.GetAffCode)
				selfRoute.GET("/topup/info", controller.GetTopUpInfo)
				selfRoute.GET("/wallet/vibe-points", middleware.DisableCache(), middleware.UserCriticalRateLimit("wallet-vibe-read"), controller.VibePointWallet)
				selfRoute.POST("/wallet/vibe-points", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("wallet-vibe-read"), middleware.DisableCache(), controller.VibePointWallet)
				selfRoute.GET("/wallet/vibe-points/credit", middleware.DisableCache(), controller.VibePointCreditStatus)
				selfRoute.POST("/wallet/vibe-points/purchase", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("wallet-vibe-purchase"), controller.VibePointPurchase)
				selfRoute.POST("/wallet/vibe-points/redeem", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("wallet-vibe-redeem"), controller.VibePointRedeem)
				selfRoute.GET("/topup/self", controller.GetUserTopUps)
				selfRoute.POST("/topup", middleware.CriticalRateLimit(), controller.TopUp)
				selfRoute.POST("/pay", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), controller.RequestEpay)
				selfRoute.POST("/alipay/query", middleware.SessionCookieOriginGuard(), middleware.CriticalRateLimit(), controller.QueryWalletAlipay)
				selfRoute.POST("/amount", controller.RequestAmount)
				selfRoute.POST("/stripe/pay", middleware.CriticalRateLimit(), controller.RequestStripePay)
				selfRoute.POST("/stripe/amount", controller.RequestStripeAmount)
				selfRoute.POST("/creem/pay", middleware.CriticalRateLimit(), controller.RequestCreemPay)
				selfRoute.POST("/waffo/amount", controller.RequestWaffoAmount)
				selfRoute.POST("/waffo/pay", middleware.CriticalRateLimit(), controller.RequestWaffoPay)
				selfRoute.POST("/waffo-pancake/amount", controller.RequestWaffoPancakeAmount)
				selfRoute.POST("/waffo-pancake/pay", middleware.CriticalRateLimit(), controller.RequestWaffoPancakePay)
				selfRoute.POST("/aff_transfer", middleware.UserCriticalRateLimit("aff-transfer"), controller.TransferAffQuota)
				selfRoute.PUT("/setting", controller.UpdateUserSetting)

				// 2FA routes
				selfRoute.GET("/2fa/status", controller.Get2FAStatus)
				selfRoute.POST("/2fa/setup", middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.Setup2FA)
				selfRoute.POST("/2fa/enable", middleware.UserCriticalRateLimit("security-verification"), middleware.DisableCache(), controller.Enable2FA)
				selfRoute.POST("/2fa/disable", middleware.DisableCache(), controller.Disable2FA)
				selfRoute.POST("/2fa/backup_codes", middleware.DisableCache(), controller.RegenerateBackupCodes)

				// Check-in routes
				selfRoute.GET("/checkin", controller.GetCheckinStatus)
				selfRoute.POST("/checkin", middleware.TurnstileCheck(), controller.DoCheckin)

				// Custom OAuth bindings
				selfRoute.GET("/oauth/bindings", controller.GetUserOAuthBindings)
				selfRoute.DELETE("/oauth/bindings/:provider_id", controller.UnbindCustomOAuth)
			}

			adminRoute := userRoute.Group("/")
			adminRoute.Use(middleware.AdminAuth())
			{
				adminRoute.GET("/", controller.GetAllUsers)
				adminRoute.GET("/topup", controller.GetAllTopUps)
				adminRoute.POST("/topup/complete", controller.AdminCompleteTopUp)
				adminRoute.GET("/search", controller.SearchUsers)
				adminRoute.GET("/token_counts", middleware.DisableCache(), controller.GetAdminUserTokenCounts)
				adminRoute.GET("/recharge-overview", middleware.DisableCache(), controller.GetAdminRechargeOverview)
				adminRoute.GET("/recharge-stream", middleware.DisableCache(), controller.GetAdminRechargeStream)
				adminRoute.GET("/:id/wallet-history", middleware.DisableCache(), controller.GetAdminRetailWalletDetails)
				adminRoute.GET("/:id/tokens", middleware.DisableCache(), controller.GetAdminUserTokens)
				adminRoute.POST("/:id/tokens/:token_id/key", middleware.DisableCache(), middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("admin-user-token"), controller.ManageAdminUserToken)
				adminRoute.PATCH("/:id/tokens/:token_id/status", middleware.DisableCache(), middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("admin-user-token"), controller.ManageAdminUserToken)
				adminRoute.GET("/:id/oauth/bindings", controller.GetUserOAuthBindingsByAdmin)
				adminRoute.DELETE("/:id/oauth/bindings/:provider_id", controller.UnbindCustomOAuthByAdmin)
				adminRoute.DELETE("/:id/bindings/:binding_type", controller.AdminClearUserBinding)
				adminRoute.GET("/:id", controller.GetUser)
				adminRoute.POST("/", controller.CreateUser)
				adminRoute.POST("/batch-delete", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("admin-user-batch-delete"), controller.BatchDeleteUsers)
				adminRoute.POST("/manage", controller.ManageUser)
				// 两站共享余额管理，但仍要求同源会话和一次性二次验证。
				adminRoute.POST("/wallet", middleware.SessionCookieOriginGuard(), middleware.UserCriticalRateLimit("user-wallet"), controller.AdjustUserWallet)
				adminRoute.PUT("/", controller.UpdateUser)
				adminRoute.DELETE("/:id", controller.DeleteUser)
				adminRoute.DELETE("/:id/reset_passkey", controller.AdminResetPasskey)

				// Admin 2FA routes
				adminRoute.GET("/2fa/stats", controller.Admin2FAStats)
				adminRoute.DELETE("/:id/2fa", controller.AdminDisable2FA)
			}
		}

		// Subscription billing (plans, purchase, admin management)
		subscriptionRoute := apiRouter.Group("/subscription")
		subscriptionRoute.Use(middleware.UserAuth())
		{
			subscriptionRoute.GET("/plans", controller.GetSubscriptionPlans)
			subscriptionRoute.GET("/self", controller.GetSubscriptionSelf)
			subscriptionRoute.PUT("/self/preference", controller.UpdateSubscriptionPreference)
			subscriptionRoute.POST("/balance/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestBalancePay)
			subscriptionRoute.POST("/epay/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestEpay)
			subscriptionRoute.POST("/stripe/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestStripePay)
			subscriptionRoute.POST("/creem/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestCreemPay)
			subscriptionRoute.POST("/waffo-pancake/pay", middleware.CriticalRateLimit(), controller.SubscriptionRequestWaffoPancakePay)
		}
		subscriptionAdminRoute := apiRouter.Group("/subscription/admin")
		subscriptionAdminRoute.Use(middleware.AdminAuth())
		{
			subscriptionAdminRoute.GET("/plans", controller.AdminListSubscriptionPlans)
			subscriptionAdminRoute.POST("/plans", controller.AdminCreateSubscriptionPlan)
			subscriptionAdminRoute.PUT("/plans/:id", controller.AdminUpdateSubscriptionPlan)
			subscriptionAdminRoute.PATCH("/plans/:id", controller.AdminUpdateSubscriptionPlanStatus)
			subscriptionAdminRoute.POST("/bind", controller.AdminBindSubscription)
			subscriptionAdminRoute.POST("/plans/:id/subscriptions/reset", controller.AdminResetPlanSubscriptions)

			// User subscription management (admin)
			subscriptionAdminRoute.GET("/users/:id/subscriptions", controller.AdminListUserSubscriptions)
			subscriptionAdminRoute.POST("/users/:id/subscriptions", controller.AdminCreateUserSubscription)
			subscriptionAdminRoute.POST("/users/:id/subscriptions/reset", controller.AdminResetUserSubscriptionsByPlan)
			subscriptionAdminRoute.POST("/user_subscriptions/:id/invalidate", controller.AdminInvalidateUserSubscription)
			subscriptionAdminRoute.DELETE("/user_subscriptions/:id", controller.AdminDeleteUserSubscription)
		}

		// Subscription payment callbacks (no auth)
		apiRouter.POST("/subscription/epay/notify", anonymousRequestBodyLimit, controller.SubscriptionEpayNotify)
		apiRouter.GET("/subscription/epay/notify", controller.SubscriptionEpayNotify)
		apiRouter.GET("/subscription/epay/return", controller.SubscriptionEpayReturn)
		apiRouter.POST("/subscription/epay/return", anonymousRequestBodyLimit, controller.SubscriptionEpayReturn)
		optionRoute := apiRouter.Group("/option")
		optionRoute.Use(middleware.RootAuth())
		{
			optionRoute.GET("/", controller.GetOptions)
			optionRoute.GET("/request_policy", controller.GetRequestPolicy)
			optionRoute.PATCH("/request_policy", controller.UpdateRequestPolicy)
			optionRoute.PUT("/", controller.UpdateOption)
			optionRoute.PUT("/passkey/domains", controller.UpdatePasskeyDomains)
			optionRoute.GET("/model_pricing", controller.GetModelPricingConfig)
			optionRoute.GET("/model_pricing/issues", controller.GetModelPricingIssues)
			optionRoute.PATCH("/model_pricing", controller.UpdateModelPricingConfig)
			optionRoute.POST("/model_pricing/convert", controller.PreviewModelPricingConversion)
			optionRoute.POST("/model_pricing/preview", controller.PreviewModelPricing)
			optionRoute.POST("/payment_compliance", controller.ConfirmPaymentCompliance)
			optionRoute.GET("/channel_affinity_cache", controller.GetChannelAffinityCacheStats)
			optionRoute.DELETE("/channel_affinity_cache", controller.ClearChannelAffinityCache)
			optionRoute.POST("/rest_model_ratio", controller.ResetModelRatio)
			optionRoute.GET("/waffo-pancake/catalog", controller.ListWaffoPancakeCatalog)
			optionRoute.POST("/waffo-pancake/pair", controller.CreateWaffoPancakePair)
			optionRoute.POST("/waffo-pancake/save", controller.SaveWaffoPancake)
			optionRoute.POST("/waffo-pancake/subscription-product", controller.CreateWaffoPancakeSubscriptionProduct)
			optionRoute.GET("/waffo-pancake/subscription-product-options", controller.ListWaffoPancakeSubscriptionProductOptions)
		}

		// Custom OAuth provider management (root only)
		customOAuthRoute := apiRouter.Group("/custom-oauth-provider")
		customOAuthRoute.Use(middleware.RootAuth())
		{
			customOAuthRoute.POST("/discovery", controller.FetchCustomOAuthDiscovery)
			customOAuthRoute.GET("/", controller.GetCustomOAuthProviders)
			customOAuthRoute.GET("/:id", controller.GetCustomOAuthProvider)
			customOAuthRoute.POST("/", controller.CreateCustomOAuthProvider)
			customOAuthRoute.PUT("/:id", controller.UpdateCustomOAuthProvider)
			customOAuthRoute.DELETE("/:id", controller.DeleteCustomOAuthProvider)
		}
		performanceRoute := apiRouter.Group("/performance")
		performanceRoute.Use(middleware.RootAuth())
		{
			performanceRoute.GET("/stats", controller.GetPerformanceStats)
			performanceRoute.DELETE("/disk_cache", controller.ClearDiskCache)
			performanceRoute.POST("/reset_stats", controller.ResetPerformanceStats)
			performanceRoute.POST("/gc", controller.ForceGC)
			performanceRoute.GET("/logs", controller.GetLogFiles)
			performanceRoute.DELETE("/logs", controller.CleanupLogFiles)
		}
		ratioSyncRoute := apiRouter.Group("/ratio_sync")
		ratioSyncRoute.Use(middleware.RootAuth())
		{
			ratioSyncRoute.GET("/channels", controller.GetSyncableChannels)
			ratioSyncRoute.POST("/fetch", controller.FetchUpstreamRatios)
		}
		taskPluginRoute := apiRouter.Group("/plugin/task")
		taskPluginRoute.Use(middleware.RootAuth())
		{
			taskPluginRoute.GET("", controller.ListTaskPlugins)
			taskPluginRoute.POST("", controller.UploadTaskPlugin)
			taskPluginRoute.PUT("", controller.UploadTaskPlugin)
			taskPluginRoute.GET("/runtime/status", controller.GetTaskPluginRuntime)
			taskPluginRoute.GET("/marketplace/sources", controller.GetTaskPluginMarketplaceSources)
			taskPluginRoute.PUT("/marketplace/sources", controller.UpdateTaskPluginMarketplaceSources)
			taskPluginRoute.GET("/:key", controller.GetTaskPlugin)
			taskPluginRoute.GET("/:key/icon", controller.GetTaskPluginIcon)
			taskPluginRoute.GET("/:key/versions", controller.GetTaskPluginVersions)
			taskPluginRoute.POST("/:key/activate", controller.ActivateTaskPlugin)
			taskPluginRoute.POST("/:key/status", controller.SetTaskPluginStatus)
			taskPluginRoute.POST("/:key/dryrun", controller.DryRunTaskPlugin)
			taskPluginRoute.DELETE("/:key/versions/:version", controller.DeleteTaskPluginVersion)
		}
		handlePermissionRoute(apiRouter.Group("", middleware.AdminAuth()), http.MethodGet, "/task_plugin_options", authz.TaskPluginBind, controller.GetTaskPluginOptions)
		// Channel editors read the instances to bind them; changing them is
		// plugin management, as installing a plugin is.
		handlePermissionRoute(apiRouter.Group("", middleware.AdminAuth()), http.MethodGet, "/request_plugin/instances", authz.TaskPluginBind, controller.GetRequestPluginInstances)
		requestPluginRoute := apiRouter.Group("/request_plugin")
		requestPluginRoute.Use(middleware.RootAuth())
		{
			requestPluginRoute.PUT("/instances", controller.UpdateRequestPluginInstances)
			requestPluginRoute.POST("/dry_run", controller.DryRunRequestPlugins)
		}
		registerChannelRoutes(apiRouter)
		registerAuthzRoutes(apiRouter)
		tokenRoute := apiRouter.Group("/token")
		tokenRoute.Use(middleware.UserAuth())
		tokenRoute.Use(middleware.TokenOperationAudit())
		{
			tokenRoute.GET("/", controller.GetAllTokens)
			tokenRoute.GET("/search", middleware.SearchRateLimit(), controller.SearchTokens)
			tokenRoute.GET("/auto-groups", controller.GetTokenAutoGroups)
			tokenRoute.GET("/service-modes", controller.GetTokenServiceModes)
			tokenRoute.GET("/:id", controller.GetToken)
			tokenRoute.POST("/:id/key", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.GetTokenKey)
			tokenRoute.POST("/", controller.AddToken)
			tokenRoute.PUT("/", controller.UpdateToken)
			tokenRoute.DELETE("/:id", controller.DeleteToken)
			tokenRoute.POST("/batch", controller.DeleteTokenBatch)
			tokenRoute.POST("/batch/keys", middleware.CriticalRateLimit(), middleware.DisableCache(), controller.GetTokenKeysBatch)
		}

		usageRoute := apiRouter.Group("/usage")
		usageRoute.Use(middleware.CORS(), middleware.CriticalRateLimit())
		{
			tokenUsageRoute := usageRoute.Group("/token")
			tokenUsageRoute.Use(middleware.TokenAuthReadOnly())
			{
				tokenUsageRoute.GET("/", controller.GetTokenUsage)
			}
		}

		redemptionRoute := apiRouter.Group("/redemption")
		redemptionRoute.Use(middleware.AdminAuth())
		{
			redemptionRoute.GET("/", controller.GetAllRedemptions)
			redemptionRoute.GET("/search", controller.SearchRedemptions)
			redemptionRoute.GET("/:id", controller.GetRedemption)
			redemptionRoute.POST("/", controller.AddRedemption)
			redemptionRoute.POST("/batch", controller.DeleteRedemptionBatch)
			redemptionRoute.PUT("/", controller.UpdateRedemption)
			redemptionRoute.DELETE("/invalid", controller.DeleteInvalidRedemption)
			redemptionRoute.DELETE("/:id", controller.DeleteRedemption)
		}
		handlePermissionRoute(apiRouter.Group("", middleware.DisableCache(), middleware.AdminAuth()), http.MethodGet, "/audit", authz.AuditRead, controller.GetAuditLogs)
		apiRouter.GET("/audit/self", middleware.DisableCache(), middleware.UserAuth(), controller.GetAuditLogs)
		logRoute := apiRouter.Group("/log")
		logRoute.GET("/", middleware.AdminAuth(), controller.GetAllLogs)
		// Captured bodies are available only to authenticated administrators and must never be cached.
		captureRoute := logRoute.Group("/capture", middleware.DisableCache(), middleware.AdminAuth())
		captureRoute.GET("", controller.CapturePolicy)
		captureRoute.PUT("", controller.CapturePolicy)
		captureRoute.GET("/:group", controller.CaptureSamples)
		captureRoute.GET("/:group/:id", controller.CaptureSamples)
		captureRoute.GET("/:group/:id/preview", controller.CapturePreview)
		captureRoute.GET("/:group/:id/images/:index", controller.CapturePreview)
		logRoute.GET("/stat", middleware.AdminAuth(), controller.GetLogsStat)
		logRoute.GET("/self/stat", middleware.UserAuth(), controller.GetLogsSelfStat)
		logRoute.GET("/channel_affinity_usage_cache", middleware.AdminAuth(), controller.GetChannelAffinityUsageCacheStats)
		logRoute.GET("/search", middleware.AdminAuth(), controller.SearchAllLogs)
		logRoute.GET("/self", middleware.UserAuth(), controller.GetUserLogs)
		logRoute.GET("/export", middleware.AdminAuth(), controller.ExportAllLogs)
		logRoute.GET("/self/export", middleware.UserAuth(), controller.ExportUserLogs)
		logRoute.GET("/self/search", middleware.UserAuth(), middleware.SearchRateLimit(), controller.SearchUserLogs)

		systemTaskRoute := apiRouter.Group("/system-task")
		systemTaskRoute.Use(middleware.RootAuth())
		{
			systemTaskRoute.POST("/log-cleanup", controller.CreateLogCleanupSystemTask)
			systemTaskRoute.GET("/list", controller.ListSystemTasks)
			systemTaskRoute.DELETE("/history", controller.DeleteSystemTaskHistory)
			systemTaskRoute.GET("/current", controller.GetCurrentSystemTask)
			systemTaskRoute.GET("/:task_id", controller.GetSystemTask)
		}
		systemInfoRoute := apiRouter.Group("/system-info")
		systemInfoRoute.Use(middleware.RootAuth())
		{
			systemInfoRoute.GET("/instances", controller.ListSystemInstances)
			systemInfoRoute.GET("/sync", controller.GetNodeSync)
			systemInfoRoute.DELETE("/stale-instances", controller.DeleteStaleSystemInstances)
			systemInfoRoute.DELETE("/instances/:node_name", controller.DeleteStaleSystemInstance)
		}

		dataRoute := apiRouter.Group("/data")
		dataRoute.GET("/perf-metrics/summary", middleware.DisableCache(), middleware.AdminAuth(), controller.GetDashboardPerfMetricsSummary)
		dataRoute.GET("/", middleware.AdminAuth(), controller.GetAllQuotaDates)
		dataRoute.GET("/users", middleware.AdminAuth(), controller.GetQuotaDatesByUser)
		dataRoute.GET("/self", middleware.UserAuth(), controller.GetUserQuotaDates)
		dataRoute.GET("/flow", middleware.AdminAuth(), controller.GetAllFlowQuotaDates)
		dataRoute.GET("/flow/self", middleware.UserAuth(), controller.GetUserFlowQuotaDates)

		logRoute.Use(middleware.CORS(), middleware.CriticalRateLimit())
		{
			logRoute.GET("/token", middleware.TokenAuthReadOnly(), controller.GetLogByKey)
		}
		groupRoute := apiRouter.Group("/group")
		groupRoute.Use(middleware.AdminAuth())
		{
			groupRoute.GET("/", controller.GetGroups)
		}

		prefillGroupRoute := apiRouter.Group("/prefill_group")
		prefillGroupRoute.Use(middleware.AdminAuth())
		{
			prefillGroupRoute.GET("/", controller.GetPrefillGroups)
			prefillGroupRoute.POST("/", controller.CreatePrefillGroup)
			prefillGroupRoute.PUT("/", controller.UpdatePrefillGroup)
			prefillGroupRoute.DELETE("/:id", controller.DeletePrefillGroup)
		}

		mjRoute := apiRouter.Group("/mj")
		mjRoute.GET("/self", middleware.UserAuth(), controller.GetUserMidjourney)
		mjRoute.GET("/", middleware.AdminAuth(), controller.GetAllMidjourney)

		taskRoute := apiRouter.Group("/task")
		{
			taskRoute.GET("/self", middleware.UserAuth(), controller.GetUserTask)
			taskRoute.GET("", middleware.AdminAuth(), controller.GetAllTask)
			taskRoute.GET("/:task_id/artifacts", middleware.UserAuth(), controller.GetDashboardTaskArtifacts)
		}

		vendorRoute := apiRouter.Group("/vendors")
		vendorRoute.Use(middleware.AdminAuth())
		{
			vendorRoute.POST("/operations/preview", controller.PreviewVendorOperation)
			vendorRoute.POST("/operations", controller.ApplyVendorOperation)
			vendorRoute.GET("/", controller.GetAllVendors)
			vendorRoute.GET("/search", controller.SearchVendors)
			vendorRoute.GET("/:id", controller.GetVendorMeta)
			vendorRoute.POST("/", controller.CreateVendorMeta)
			vendorRoute.PUT("/", controller.UpdateVendorMeta)
			vendorRoute.DELETE("/:id", controller.DeleteVendorMeta)
		}

		modelsRoute := apiRouter.Group("/models")
		modelsRoute.Use(middleware.AdminAuth())
		{
			modelsRoute.GET("/sync_upstream/preview", controller.SyncUpstreamPreview)
			modelsRoute.POST("/sync_upstream", controller.SyncUpstreamModels)
			modelsRoute.POST("/delete", controller.BatchDeleteModelMeta)
			modelsRoute.GET("/missing", controller.GetMissingModels)
			modelsRoute.GET("/capabilities", middleware.DisableCache(), controller.GetModelCapabilities)
			modelsRoute.GET("/square_usage", controller.GetModelSquareUsage)
			modelsRoute.GET("/", controller.GetAllModelsMeta)
			modelsRoute.GET("/search", controller.SearchModelsMeta)
			modelsRoute.GET("/:id", controller.GetModelMeta)
			modelsRoute.POST("/", controller.CreateModelMeta)
			modelsRoute.PUT("/", controller.UpdateModelMeta)
			modelsRoute.DELETE("/:id", controller.DeleteModelMeta)
		}

		// Deployments (model deployment management)
		deploymentsRoute := apiRouter.Group("/deployments")
		deploymentsRoute.Use(middleware.AdminAuth())
		{
			deploymentsRoute.GET("/settings", controller.GetModelDeploymentSettings)
			deploymentsRoute.POST("/settings/test-connection", controller.TestIoNetConnection)
			deploymentsRoute.GET("/", controller.GetAllDeployments)
			deploymentsRoute.GET("/search", controller.SearchDeployments)
			deploymentsRoute.POST("/test-connection", controller.TestIoNetConnection)
			deploymentsRoute.GET("/hardware-types", controller.GetHardwareTypes)
			deploymentsRoute.GET("/locations", controller.GetLocations)
			deploymentsRoute.GET("/available-replicas", controller.GetAvailableReplicas)
			deploymentsRoute.POST("/price-estimation", controller.GetPriceEstimation)
			deploymentsRoute.GET("/check-name", controller.CheckClusterNameAvailability)
			deploymentsRoute.POST("/", controller.CreateDeployment)

			deploymentsRoute.GET("/:id", controller.GetDeployment)
			deploymentsRoute.GET("/:id/logs", controller.GetDeploymentLogs)
			deploymentsRoute.GET("/:id/containers", controller.ListDeploymentContainers)
			deploymentsRoute.GET("/:id/containers/:container_id", controller.GetContainerDetails)
			deploymentsRoute.PUT("/:id", controller.UpdateDeployment)
			deploymentsRoute.PUT("/:id/name", controller.UpdateDeploymentName)
			deploymentsRoute.POST("/:id/extend", controller.ExtendDeployment)
			deploymentsRoute.DELETE("/:id", controller.DeleteDeployment)
		}
	}
}
