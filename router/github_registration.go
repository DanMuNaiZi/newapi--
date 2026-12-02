package router

import (
	"net/http"

	"github.com/QuantumNous/new-api/controller"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

func registerGitHubRegistrationRoutes(apiRouter *gin.RouterGroup) {
	route := apiRouter.Group("/github-registration")
	route.Use(middleware.ManagedAdminAuth())
	{
		handlePermissionRoute(route, http.MethodGet, "/whitelist", authz.OAuthRead, controller.ListGitHubRegistrationWhitelist)
		handlePermissionRoute(route, http.MethodPost, "/resolve", authz.OAuthWrite, controller.ResolveGitHubRegistrationIdentity)
		handlePermissionRoute(route, http.MethodPost, "/whitelist", authz.OAuthWrite, controller.CreateGitHubRegistrationWhitelist)
		handlePermissionRoute(route, http.MethodPatch, "/whitelist/:id", authz.OAuthWrite, controller.UpdateGitHubRegistrationWhitelist)
		handlePermissionRoute(route, http.MethodDelete, "/whitelist/:id", authz.OAuthWrite, controller.DeleteGitHubRegistrationWhitelist)
	}
}
