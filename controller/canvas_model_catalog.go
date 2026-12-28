package controller

import (
	"net/http"
	"slices"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/setting/billing_setting"
	"github.com/gin-gonic/gin"
)

type canvasModelCatalogPlugin struct {
	Key         string                               `json:"key"`
	Name        string                               `json:"name"`
	UsageSchema map[string]jsplugin.UsageFieldSchema `json:"usage_schema,omitempty"`
	Configured  bool                                 `json:"configured"`
}

type canvasModelCatalogItem struct {
	ID                     string                    `json:"id"`
	Object                 string                    `json:"object"`
	OwnedBy                string                    `json:"owned_by"`
	Capability             string                    `json:"capability"`
	SupportedEndpointTypes []constant.EndpointType   `json:"supported_endpoint_types"`
	TaskPlugin             *canvasModelCatalogPlugin `json:"task_plugin,omitempty"`
	Available              bool                      `json:"available"`
	PriceConfigured        bool                      `json:"price_configured"`
	AvailabilityReason     string                    `json:"availability_reason,omitempty"`
}

func ListCanvasModelCatalog(c *gin.Context) {
	if !middleware.CanvasRelayAuthorized(c) {
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "CANVAS_CATALOG_REQUIRED", "message": "Canvas Grant is required"}})
		return
	}
	groups, err := getModelListGroups(c)
	if err != nil {
		c.JSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": gin.H{"code": "MODEL_GROUP_UNAVAILABLE", "message": "Unable to resolve model groups"}})
		return
	}
	limitEnabled := common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled)
	limits, _ := common.GetContextKeyType[map[string]bool](c, constant.ContextKeyTokenModelLimit)
	models := service.GetGroupsEnabledModels(groups.ownerGroups)
	generation := jsplugin.DefaultRegistry.Generation()
	ownerByModel := getPreferredModelOwners(models, groups.ownerGroups)
	result := make([]canvasModelCatalogItem, 0, len(models))
	for _, name := range models {
		if limitEnabled && !service.TokenAllowsModelName(name, limits) {
			continue
		}
		endpoints := append([]constant.EndpointType(nil), model.GetModelSupportEndpointTypes(name)...)
		plugins := generation.PluginsByModel(name)
		plugin := firstCatalogPlugin(plugins, name)
		if plugin != nil {
			if catalogPluginHasProtocol(plugin, "openai_video", name) && !slices.Contains(endpoints, constant.EndpointTypeOpenAIVideo) {
				endpoints = append(endpoints, constant.EndpointTypeOpenAIVideo)
			}
			if catalogPluginHasProtocol(plugin, "openai_image", name) && !slices.Contains(endpoints, constant.EndpointTypeImageGeneration) {
				endpoints = append(endpoints, constant.EndpointTypeImageGeneration)
			}
		}
		capability := catalogCapability(endpoints, plugins, name)
		available, reason, priceConfigured := catalogAvailability(groups.ownerGroups, name, plugin)
		item := canvasModelCatalogItem{ID: name, Object: "model", OwnedBy: ownerByModel[name], Capability: capability, SupportedEndpointTypes: endpoints, Available: available, PriceConfigured: priceConfigured, AvailabilityReason: reason}
		if item.OwnedBy == "" {
			item.OwnedBy = "custom"
		}
		if plugin != nil {
			schema, _ := plugin.Meta.UsageForModel(name)
			item.TaskPlugin = &canvasModelCatalogPlugin{Key: plugin.Meta.Key, Name: plugin.Meta.Name, UsageSchema: schema, Configured: taskPluginPriceConfigured(plugin, name)}
		}
		result = append(result, item)
	}
	slices.SortFunc(result, func(a, b canvasModelCatalogItem) int { return strings.Compare(a.ID, b.ID) })
	c.JSON(http.StatusOK, gin.H{"object": "list", "success": true, "data": result})
}

func catalogPluginHasProtocol(plugin *jsplugin.LoadedPlugin, protocol string, modelName string) bool {
	if plugin == nil {
		return false
	}
	for _, claim := range plugin.Meta.Protocols {
		if claim.Name != protocol {
			continue
		}
		if len(claim.Models) == 0 || slices.Contains(claim.Models, modelName) {
			return true
		}
	}
	return false
}

func firstCatalogPlugin(plugins []*jsplugin.LoadedPlugin, modelName string) *jsplugin.LoadedPlugin {
	for _, plugin := range plugins {
		if plugin != nil && (catalogPluginHasProtocol(plugin, "openai_video", modelName) || catalogPluginHasProtocol(plugin, "openai_image", modelName)) {
			return plugin
		}
	}
	return nil
}

func catalogCapability(endpoints []constant.EndpointType, plugins []*jsplugin.LoadedPlugin, modelName string) string {
	for _, plugin := range plugins {
		if catalogPluginHasProtocol(plugin, "openai_video", modelName) {
			return "video"
		}
	}
	for _, plugin := range plugins {
		if catalogPluginHasProtocol(plugin, "openai_image", modelName) {
			return "image"
		}
	}
	if slices.Contains(endpoints, constant.EndpointTypeOpenAIVideo) {
		return "video"
	}
	if slices.Contains(endpoints, constant.EndpointTypeImageGeneration) {
		return "image"
	}
	return "text"
}

func catalogAvailability(groups []string, modelName string, plugin *jsplugin.LoadedPlugin) (bool, string, bool) {
	if plugin == nil {
		return catalogOrdinaryAvailability(groups, modelName)
	}
	configured := taskPluginPriceConfigured(plugin, modelName)
	if !configured {
		return false, "missing_plugin_price", false
	}
	filter := dto.ChannelFilter{Kind: dto.FilterTaskPluginIdentity, TaskPluginKey: plugin.Meta.Key}
	for _, group := range groups {
		channel, err := model.GetChannel(group, modelName, 0, []dto.ChannelFilter{filter})
		if err == nil && channel != nil {
			return true, "", true
		}
	}
	return false, "missing_task_plugin_channel", true
}

func modelHasBillingConfig(modelName string) bool {
	if helper.HasModelBillingConfig(modelName) {
		return true
	}
	for _, plugin := range jsplugin.DefaultRegistry.Generation().PluginsByModel(modelName) {
		if taskPluginPriceConfigured(plugin, modelName) {
			return true
		}
	}
	return false
}

func catalogOrdinaryAvailability(groups []string, modelName string) (bool, string, bool) {
	configured := modelHasBillingConfig(modelName)
	if !configured {
		return false, "missing_model_price", false
	}
	for _, group := range groups {
		channel, err := model.GetChannel(group, modelName, 0, nil)
		if err == nil && channel != nil {
			return true, "", true
		}
	}
	return false, "missing_channel", true
}

func taskPluginPriceConfigured(plugin *jsplugin.LoadedPlugin, modelName string) bool {
	if plugin == nil {
		return false
	}
	schema, _ := plugin.Meta.UsageForModel(modelName)
	expression, overridden, ok := billing_setting.ResolveTaskBillingExpr(plugin.Meta.Key, modelName, "")
	return ok && billing_setting.TaskExprCompatible(expression, schema) && billing_setting.TaskPriceExpr(expression, overridden, plugin.Meta.RelaysModel(modelName))
}
