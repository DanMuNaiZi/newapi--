package controller

import (
	"errors"
	"fmt"
	"net"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/logger"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func IssueCanvasGrant(c *gin.Context) {
	identity, ok := middleware.GetAuthIdentity(c)
	if !ok || identity.SessionID == "" || c.GetBool("use_access_token") || c.GetBool("user_preview") ||
		len(c.Request.Header.Values("Authorization")) != 1 || len(c.Request.Header.Values("X-Canvas-Grant")) != 0 {
		writeCanvasAuthError(c, service.ErrAuthTokenInvalid)
		return
	}
	var selectedID int
	if c.Request.ContentLength != 0 {
		var input map[string]int
		err := common.DecodeJsonBody(http.MaxBytesReader(c.Writer, c.Request.Body, 8192), &input)
		selectedID = input["model_token_id"]
		if err != nil || input == nil || len(input) > 1 || (len(input) == 1 && selectedID <= 0) {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid canvas API key selection"))
			return
		}
	}
	grant, err := service.IssueCanvasGrant(identity, net.ParseIP(c.ClientIP()), selectedID, modelHasBillingConfig, func(group string) ([]string, error) {
		return canvasBoardImageModels([]string{group})
	})
	if err != nil {
		writeCanvasAuthError(c, err)
		return
	}
	logger.LogInfo(c, fmt.Sprintf("Canvas grant issued for user %d", identity.UserID))
	common.ApiSuccess(c, grant)
}

func IntrospectCanvasGrant(c *gin.Context) {
	headers := c.Request.Header.Values("Authorization")
	if len(headers) != 1 || len(c.Request.Header.Values("X-Canvas-Grant")) != 0 {
		writeCanvasAuthError(c, service.ErrAuthTokenInvalid)
		return
	}
	fields := strings.Fields(headers[0])
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		writeCanvasAuthError(c, service.ErrAuthTokenInvalid)
		return
	}
	grant, err := service.IntrospectCanvasGrant(fields[1])
	if err != nil {
		writeCanvasAuthError(c, err)
		return
	}
	common.ApiSuccess(c, grant)
}

func writeCanvasAuthError(c *gin.Context, err error) {
	switch {
	case errors.Is(err, service.ErrCanvasUnavailable):
		c.JSON(http.StatusNotFound, gin.H{"success": false, "code": "CANVAS_UNAVAILABLE", "message": "Canvas integration is unavailable"})
	case errors.Is(err, service.ErrCanvasModelTokenUnavailable):
		common.ApiErrorStatus(c, http.StatusForbidden, common.NewMessage("This API key is unavailable for the canvas. Choose another key."), gin.H{"code": "CANVAS_MODEL_TOKEN_UNAVAILABLE"})
	case errors.Is(err, service.ErrAuthTokenInvalid), errors.Is(err, service.ErrAuthTokenExpired),
		errors.Is(err, service.ErrLoginSessionRevoked), errors.Is(err, gorm.ErrRecordNotFound):
		c.JSON(http.StatusUnauthorized, gin.H{"success": false, "code": "CANVAS_UNAUTHORIZED", "message": "Canvas authorization is invalid or expired"})
	default:
		logger.LogError(c, "Canvas authorization could not be verified")
		c.JSON(http.StatusInternalServerError, gin.H{"success": false, "code": "CANVAS_INTERNAL_ERROR", "message": "Canvas authorization is unavailable"})
	}
}
