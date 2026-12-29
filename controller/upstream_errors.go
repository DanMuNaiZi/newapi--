package controller

import (
	"math"
	"net/http"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
)

func GetUpstreamErrors(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	page := common.GetPageQuery(c)
	filter := c.DefaultQuery("filter", "all")
	if page.Page < 1 || page.PageSize < 1 || page.Page > math.MaxInt/page.PageSize ||
		(filter != "all" && filter != "enabled" && filter != "inherit") {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid request"))
		return
	}
	items, total, err := service.UpstreamErrorCatalog(service.UpstreamErrorQuery{
		Keyword: c.Query("keyword"), Filter: filter, Offset: page.GetStartIdx(), Size: page.GetPageSize(),
	})
	if err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Database error, please contact the administrator"))
		return
	}
	page.SetItems(items)
	page.SetTotal(total)
	common.ApiSuccess(c, page)
}

func UpdateUpstreamErrorRule(c *gin.Context) {
	c.Header("Cache-Control", "no-store")
	key := c.Param("group_key")
	var rule model.UpstreamErrorRule
	c.Request.Body = http.MaxBytesReader(c.Writer, c.Request.Body, 16<<10)
	if !model.ValidUpstreamErrorKey(key) || common.DecodeJsonBody(c.Request.Body, &rule) != nil ||
		(rule.Mode != "inherit" && !rule.Valid()) {
		common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid request"))
		return
	}
	rule.Message = strings.TrimSpace(rule.Message)
	if rule.Mode != "inherit" {
		groups, _, err := service.UpstreamErrorCatalog(service.UpstreamErrorQuery{GroupKey: key, Size: 1})
		if err != nil {
			common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Database error, please contact the administrator"))
			return
		}
		if len(groups) == 0 || !groups[0].Configurable {
			common.ApiErrorStatus(c, http.StatusBadRequest, common.NewMessage("Invalid request"))
			return
		}
		// Approval publishes the exact reviewed text, never the next live sample.
		if rule.Mode == "sample" && rule.Message != groups[0].SampleMessage {
			common.ApiErrorStatus(c, http.StatusConflict, common.NewMessage("The error sample has changed. Refresh and review it again."))
			return
		}
	}
	if err := model.SaveUpstreamErrorRule(key, rule); err != nil {
		common.ApiErrorStatus(c, http.StatusInternalServerError, common.NewMessage("Database error, please contact the administrator"))
		return
	}
	recordManageAudit(c, "upstream_error.display.update", map[string]any{
		"group_key": key, "mode": rule.Mode, "status_code": rule.StatusCode,
	})
	common.ApiSuccess(c, nil)
}
