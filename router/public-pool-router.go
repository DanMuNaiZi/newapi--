package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

func registerPublicPoolRoutes(apiRouter *gin.RouterGroup) {
	userRoute := apiRouter.Group("/public-pool")
	userRoute.Use(middleware.UserAuth())
	{
		handleBrowserOnlyRoute(userRoute, http.MethodGet, "/sites", controller.ListPublicPoolSitesForSelf)
		handleBrowserOnlyRoute(userRoute, http.MethodGet, "/contributions/self", controller.ListPublicPoolContributionsForSelf)
		handleBrowserOnlyRoute(userRoute, http.MethodPost, "/contributions", controller.CreatePublicPoolContributionForSelf)
		handleBrowserOnlyRoute(userRoute, http.MethodGet, "/status", controller.GetPublicPoolStatus)
	}

	adminRoute := apiRouter.Group("/public-pool/admin")
	adminRoute.Use(middleware.ManagedAdminAuth())
	{
		handlePermissionRoute(adminRoute, http.MethodGet, "/reward-plans", authz.PublicPoolWrite, controller.AdminListRewardSubscriptionPlans)
		handlePermissionRoute(adminRoute, http.MethodGet, "/sites", authz.PublicPoolRead, controller.AdminListPublicPoolSites)
		handlePermissionRoute(adminRoute, http.MethodPost, "/sites", authz.PublicPoolWrite, controller.AdminCreatePublicPoolSite)
		handlePermissionRoute(adminRoute, http.MethodPut, "/sites/:id", authz.PublicPoolWrite, controller.AdminUpdatePublicPoolSite)
		handlePermissionRoute(adminRoute, http.MethodDelete, "/sites/:id", authz.PublicPoolWrite, controller.AdminDeletePublicPoolSite)
		handlePermissionRoute(adminRoute, http.MethodGet, "/contributions", authz.PublicPoolRead, controller.AdminListPublicPoolContributions)
		handlePermissionRoute(adminRoute, http.MethodPost, "/contributions/:id/review", authz.PublicPoolOperate, controller.AdminReviewPublicPoolContribution)
		handlePermissionRoute(adminRoute, http.MethodPost, "/contributions/:id/retry-reward", authz.PublicPoolOperate, controller.AdminRetryPublicPoolContributionReward)
		handlePermissionRoute(adminRoute, http.MethodGet, "/status", authz.PublicPoolRead, controller.GetPublicPoolStatus)
	}
}
