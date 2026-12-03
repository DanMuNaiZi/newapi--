package middleware

import (
	"errors"
	"net/url"
	"strings"

	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const canvasGrantHeader = "X-Canvas-Grant"
const canvasRelayContextKey = "canvas_relay_authorized"

func CanvasRelayAuthorized(c *gin.Context) bool {
	return c.GetBool(canvasRelayContextKey)
}

func authenticateCanvasRelay(c *gin.Context, grants []string) (*model.Token, error) {
	headers := c.Request.Header
	headers.Del(canvasGrantHeader)
	path := c.FullPath()
	if len(grants) != 1 || !(strings.HasPrefix(path, "/v1/") || strings.HasPrefix(path, "/v1beta/")) {
		return nil, model.ErrTokenInvalid
	}
	for _, name := range []string{"Authorization", "X-Api-Key", "X-Goog-Api-Key", "Mj-Api-Secret", "Sec-WebSocket-Protocol", "Upgrade"} {
		if len(headers.Values(name)) != 0 {
			return nil, model.ErrTokenInvalid
		}
	}
	query, err := url.ParseQuery(c.Request.URL.RawQuery)
	if err != nil || query.Has("key") {
		return nil, model.ErrTokenInvalid
	}
	token, err := service.ResolveCanvasRelayToken(grants[0])
	switch {
	case err == nil:
		c.Set(canvasRelayContextKey, true)
		return token, nil
	case errors.Is(err, service.ErrCanvasUnavailable), errors.Is(err, service.ErrAuthTokenInvalid),
		errors.Is(err, service.ErrAuthTokenExpired), errors.Is(err, service.ErrLoginSessionRevoked),
		errors.Is(err, model.ErrTokenNotProvided), errors.Is(err, model.ErrTokenInvalid),
		errors.Is(err, gorm.ErrRecordNotFound):
		return nil, model.ErrTokenInvalid
	default:
		return nil, model.ErrDatabase
	}
}
