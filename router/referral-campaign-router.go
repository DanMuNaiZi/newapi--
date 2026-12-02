package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

func registerReferralCampaignRoutes(apiRouter *gin.RouterGroup) {
	userRoute := apiRouter.Group("/referral-campaign")
	userRoute.Use(middleware.UserAuth())
	{
		handlePersonalScopeRoute(userRoute, http.MethodGet, "/self", authz.Permission{Resource: "wallet", Action: authz.ActionRead}, controller.GetReferralCampaignForSelf)
	}

	adminRoute := apiRouter.Group("/referral-campaign/admin")
	adminRoute.Use(middleware.ManagedAdminAuth())
	{
		handlePermissionRoute(adminRoute, http.MethodGet, "/reward-plans", authz.ReferralCampaignWrite, controller.AdminListRewardSubscriptionPlans)
		handlePermissionRoute(adminRoute, http.MethodGet, "/campaigns", authz.ReferralCampaignRead, controller.AdminListReferralCampaigns)
		handlePermissionRoute(adminRoute, http.MethodPost, "/campaigns", authz.ReferralCampaignWrite, controller.AdminCreateReferralCampaign)
		handlePermissionRoute(adminRoute, http.MethodPut, "/campaigns/:id", authz.ReferralCampaignWrite, controller.AdminUpdateReferralCampaign)
		handlePermissionRoute(adminRoute, http.MethodGet, "/campaigns/:id/events", authz.ReferralCampaignRead, controller.AdminListReferralCampaignEvents)
		handlePermissionRoute(adminRoute, http.MethodPost, "/events/:id/retry-reward", authz.ReferralCampaignOperate, controller.AdminRetryReferralCampaignReward)
		handlePermissionRoute(adminRoute, http.MethodGet, "/events/:id/review", authz.ReferralCampaignRead, controller.AdminGetReferralEventReview)
		handlePermissionRoute(adminRoute, http.MethodPost, "/events/:id/review", authz.ReferralCampaignOperate, controller.AdminReviewReferralEvent)
	}
}
