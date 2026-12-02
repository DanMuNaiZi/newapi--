package router

import (
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/gin-gonic/gin"
)

// Authentication middleware enforces this rule for both scoped and legacy tokens.
func handleBrowserOnlyRoute(group *gin.RouterGroup, method, relativePath string, handler gin.HandlerFunc) {
	middleware.DeclareAccessTokenSessionRoute(method, joinPaths(group.BasePath(), relativePath))
	group.Handle(method, relativePath, handler)
}

// The enclosing UserAuth checks the owner. This scope constrains only their PAT.
func handlePersonalScopeRoute(group *gin.RouterGroup, method, relativePath string, scope authz.Permission, handlers ...gin.HandlerFunc) {
	middleware.DeclareAccessTokenPermissionRoute(method, joinPaths(group.BasePath(), relativePath), scope)
	group.Handle(method, relativePath, handlers...)
}
