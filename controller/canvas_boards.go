package controller

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/constant"
	hostdto "github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/middleware"
	"github.com/QuantumNous/new-api/model"
	pluginruntime "github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay/helper"
	"github.com/QuantumNous/new-api/relaykit/dto"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/QuantumNous/new-api/service"
	"github.com/QuantumNous/new-api/service/authz"
	"github.com/QuantumNous/new-api/setting/model_setting"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

func trustedCanvasCredential(c *gin.Context) string {
	secret := os.Getenv("CANVAS_INTERNAL_SECRET")
	supplied := c.Request.Header.Values("X-Canvas-Internal-Secret")
	if len(secret) < 32 || len(supplied) != 1 || subtle.ConstantTimeCompare([]byte(secret), []byte(supplied[0])) != 1 {
		return ""
	}
	values := c.Request.Header.Values("Authorization")
	if len(values) != 1 {
		return ""
	}
	value, ok := strings.CutPrefix(values[0], "Bearer ")
	if !ok || len(value) > 8192 || !service.IsCanvasGrant(value) {
		return ""
	}
	return value
}

func CanvasBoardMetadata(c *gin.Context) {
	raw := trustedCanvasCredential(c)
	if raw == "" {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	actor, err := service.IntrospectCanvasGrant(raw)
	if err != nil {
		writeCanvasAuthError(c, err)
		return
	}
	input := model.CanvasBoardAction{}
	if err := common.DecodeJson(http.MaxBytesReader(c.Writer, c.Request.Body, 8192), &input); err != nil {
		writeCanvasBoardError(c, model.ErrCanvasBoardInput)
		return
	}
	user, err := model.CanvasBoardActor(model.DB, actor.UserID)
	if err != nil {
		writeCanvasBoardError(c, err)
		return
	}
	canManageSharing := authz.Can(user.Id, user.Role, authz.CanvasOperate)
	canConfigureBilling := canManageSharing && authz.Can(user.Id, user.Role, authz.SubscriptionOperate)
	if strings.HasPrefix(input.Action, "admin.") {
		if user.Role < common.RoleAdminUser || !canManageSharing {
			model.RecordAuditLog(c, model.AuditLog{
				UserId: user.Id, ActorRole: user.Role, Category: model.AuditCategorySecurity,
				Action: "canvas.board." + input.Action + ".denied", Status: http.StatusForbidden,
			})
			const code = "CANVAS_SHARING_FORBIDDEN"
			c.JSON(http.StatusForbidden, gin.H{"success": false, "code": code, "error": gin.H{"code": code, "message": code}})
			return
		}
		result, err := model.ApplyCanvasBoardAdminAction(actor.UserID, canConfigureBilling, input)
		if err != nil {
			writeCanvasBoardError(c, err)
			return
		}
		model.RecordAuditLog(c, model.AuditLog{
			UserId: actor.UserID, ActorRole: user.Role, Category: model.AuditCategoryOperation,
			Action: "canvas.board." + input.Action, Success: true, Status: http.StatusOK,
			Other: model.AuditOther{Op: &model.AuditOperation{
				Action: "canvas.board." + input.Action,
				Params: canvasBoardAuditFields(input),
			}},
		})
		c.JSON(http.StatusOK, gin.H{
			"success": true, "message": "", "data": result, "canManageSharing": true, "siteAdmin": true,
		})
		return
	}
	switch input.Action {
	case "list", "resolve", "grant.self", "patch":
		// Existing members can read their own access and edit content under the board ACL.
	default:
		if !canManageSharing {
			model.RecordAuditLog(c, model.AuditLog{
				UserId: user.Id, ActorRole: user.Role, Category: model.AuditCategorySecurity,
				Action: "canvas.board.sharing.denied", Status: http.StatusForbidden,
			})
			const code = "CANVAS_SHARING_FORBIDDEN"
			c.JSON(http.StatusForbidden, gin.H{"success": false, "code": code, "error": gin.H{"code": code, "message": code}})
			return
		}
	}
	result, err := model.ApplyCanvasBoardAction(actor.UserID, canConfigureBilling, input)
	if err != nil {
		writeCanvasBoardError(c, err)
		return
	}
	switch input.Action {
	case "create", "activate", "delete", "patch", "billing.set", "member.put", "member.delete", "grant.put", "grant.delete":
		model.RecordAuditLog(c, model.AuditLog{UserId: actor.UserID, ActorRole: user.Role, Category: model.AuditCategoryOperation, Action: "canvas.board." + input.Action, Success: true, Status: 200})
	case "generation.resolve":
		action := "canvas.board.generation." + input.Resolution
		model.RecordAuditLog(c, model.AuditLog{UserId: actor.UserID, ActorRole: user.Role, Category: model.AuditCategoryOperation, Action: action, Success: true, Status: 200,
			Other: model.AuditOther{Op: &model.AuditOperation{Action: action, Params: model.AuditFields{"board_id": input.Id, "request_id": input.RequestId, "actor_id": input.UserId}}}})
	}
	c.JSON(http.StatusOK, gin.H{
		"success": true, "message": "", "data": result, "canManageSharing": canManageSharing,
	})
}

func writeCanvasBoardError(c *gin.Context, err error) {
	status, code := http.StatusServiceUnavailable, "CANVAS_UNAVAILABLE"
	switch {
	case errors.Is(err, model.ErrCanvasBoardInput):
		status, code = http.StatusBadRequest, "CANVAS_INVALID_INPUT"
	case errors.Is(err, model.ErrCanvasBoardState), errors.Is(err, model.ErrCanvasGenerationChanged):
		status, code = http.StatusConflict, "CANVAS_CONFLICT"
	case errors.Is(err, model.ErrCanvasBoardDenied), errors.Is(err, gorm.ErrRecordNotFound):
		status, code = http.StatusNotFound, "CANVAS_NOT_FOUND"
	}
	c.JSON(status, gin.H{"success": false, "code": code, "error": gin.H{"code": code, "message": code}})
}

func canvasBoardAuditFields(input model.CanvasBoardAction) model.AuditFields {
	fields := model.AuditFields{"board_id": input.Id}
	if input.SubjectKind != "" {
		fields["subject_kind"] = input.SubjectKind
	}
	if input.Subject != "" {
		fields["subject"] = input.Subject
	}
	if input.UserId > 0 {
		fields["user_id"] = input.UserId
	}
	return fields
}

func CanvasBoardGenerationStatus(c *gin.Context) {
	raw := trustedCanvasCredential(c)
	if raw == "" {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	actor, err := service.IntrospectCanvasGrant(raw)
	if err != nil {
		writeCanvasAuthError(c, err)
		return
	}
	key := model.CanvasGeneration{BoardId: c.Param("id"), ActorId: actor.UserID, RequestId: c.Param("requestId")}
	var data any
	err = model.DB.Transaction(func(tx *gorm.DB) error {
		_, _, role, err := model.CanvasGenerationAccess(tx, key, false)
		if err != nil {
			return err
		}
		if key.RequestId == "" {
			items := []model.CanvasGeneration{}
			query := tx.Select("actor_id", "request_id", "model", "status", "source", "quota", "reserved", "created_at", "updated_at").Where("board_id = ?", key.BoardId)
			canViewAll := false
			if model.CanvasCanManage(role) {
				user, err := model.CanvasBoardActor(tx, key.ActorId)
				if err != nil {
					return err
				}
				canViewAll = authz.Can(user.Id, user.Role, authz.CanvasOperate)
			}
			if canViewAll {
				query = query.Order("reserved DESC")
			} else {
				query = query.Where("actor_id = ?", key.ActorId)
			}
			if err := query.Order("created_at DESC, request_id DESC").Limit(100).Find(&items).Error; err != nil {
				return err
			}
			type generationSummary struct {
				model.CanvasGeneration
				CanCharge     bool  `json:"canCharge"`
				ReservedQuota int64 `json:"reservedQuota,omitempty"`
			}
			summaries := make([]generationSummary, 0, len(items))
			for _, row := range items {
				status := publicCanvasGenerationStatus(row)
				canCharge := status == model.CanvasGenerationReview && row.Status != model.CanvasGenerationReserved
				row.Status = status
				summaries = append(summaries, generationSummary{CanvasGeneration: row, CanCharge: canCharge, ReservedQuota: row.Reserved})
			}
			data = summaries
			return nil
		}
		row, err := model.CanvasGenerationByKey(tx, key, false)
		if err != nil {
			return err
		}
		item := gin.H{"requestId": row.RequestId, "actorId": row.ActorId, "status": publicCanvasGenerationStatus(row), "source": row.Source, "quota": row.Quota, "model": row.Model}
		if row.Status == model.CanvasGenerationSettled && len(row.Result) != 0 {
			item["result"] = common.RawMessage(row.Result)
			if row.Target != "" {
				item["target"] = common.RawMessage(row.Target)
			}
			item["targetRevision"] = row.TargetRevision
		}
		data = item
		return nil
	})
	if err != nil {
		writeCanvasBoardError(c, err)
		return
	}
	common.ApiSuccess(c, data)
}

func publicCanvasGenerationStatus(row model.CanvasGeneration) string {
	if row.Status == model.CanvasGenerationReady {
		return "confirmation_required"
	}
	if row.NeedsReconciliation(common.GetTimestamp()) {
		return model.CanvasGenerationReview
	}
	if row.Status == model.CanvasGenerationReserved || row.Status == model.CanvasGenerationSubmitted {
		return model.CanvasGenerationSubmitted
	}
	return row.Status
}

// AuthorizeCanvasBoardModel establishes the caller's ordinary token restrictions
// for board-scoped model discovery and execution.
func AuthorizeCanvasBoardModel(c *gin.Context) {
	raw := trustedCanvasCredential(c)
	if raw == "" {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	grant, token, err := service.CanvasBoardModelToken(raw)
	if err != nil {
		if errors.Is(err, service.ErrAuthTokenInvalid) || errors.Is(err, service.ErrAuthTokenExpired) || errors.Is(err, service.ErrLoginSessionRevoked) || errors.Is(err, service.ErrCanvasUnavailable) {
			c.Abort()
			writeCanvasAuthError(c, err)
			return
		}
		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": gin.H{"code": "CANVAS_MODEL_TOKEN_REQUIRED", "message": "An active personal model credential is required"}})
		return
	}
	actor, err := model.CanvasBoardActorForRelay(grant.UserID)
	if err != nil {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	if actor.Group == constant.PublicPoolGroup && !service.GetPublicPoolStatus().Available {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	if limits := token.GetIpLimits(); len(limits) > 0 && !common.IsIpInCIDRList(net.ParseIP(c.ClientIP()), limits) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	group := actor.Group
	if token.Group != "" {
		if _, ok := service.GetUserUsableGroups(actor.Group)[token.Group]; !ok || (token.Group != "auto" && !ratio_setting.ContainsGroupRatio(token.Group)) {
			c.AbortWithStatus(http.StatusForbidden)
			return
		}
		group = token.Group
	}
	actor.WriteContext(c)
	common.SetContextKey(c, constant.ContextKeyUsingGroup, group)
	if err := middleware.SetupContextForToken(c, token); err != nil {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	common.SetContextKey(c, canvasBoardModelGrant, grant)
}

const canvasBoardModelGrant constant.ContextKey = "canvas_board_model_grant"

func ListCanvasBoardModels(c *gin.Context) {
	grant, _ := common.GetContextKeyType[service.CanvasGrant](c, canvasBoardModelGrant)
	key := model.CanvasGeneration{BoardId: c.Param("id"), ActorId: grant.UserID}
	if !canonicalCanvasID(key.BoardId) || c.Request.URL.RawQuery != "" {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	if err := model.DB.Transaction(func(tx *gorm.DB) error {
		_, _, _, err := model.CanvasGenerationAccess(tx, key, false)
		return err
	}); err != nil {
		writeCanvasBoardError(c, err)
		return
	}
	groups, err := getModelListGroups(c)
	if err != nil {
		writeCanvasBoardError(c, err)
		return
	}
	names, err := canvasBoardImageModels(groups.ownerGroups)
	if err != nil {
		writeCanvasBoardError(c, err)
		return
	}
	limitEnabled := common.GetContextKeyBool(c, constant.ContextKeyTokenModelLimitEnabled)
	limits, _ := common.GetContextKeyType[map[string]bool](c, constant.ContextKeyTokenModelLimit)
	models := make([]dto.OpenAIModels, 0, len(names))
	for _, name := range names {
		if limitEnabled && !middleware.TokenModelLimitAllows(limits, name) {
			continue
		}
		item := buildOpenAIModel(name, nil)
		item.SupportedEndpointTypes = []types.EndpointType{constant.EndpointTypeImageGeneration}
		models = append(models, item)
	}
	c.JSON(http.StatusOK, gin.H{"object": "list", "data": models})
}

func canvasBoardImageModels(groups []string) ([]string, error) {
	if model_setting.GetGlobalSettings().PassThroughRequestEnabled {
		return nil, nil
	}
	names, err := model.CanvasImageModelNames(groups)
	if err != nil {
		return nil, err
	}
	taskPluginCandidates := make([]string, 0, len(names))
	ordinaryCandidates := make([]string, 0, len(names))
	for _, name := range names {
		if canvasImageTaskPluginPriceConfigured(name) {
			taskPluginCandidates = append(taskPluginCandidates, name)
		} else if helper.HasFixedImageBilling(name) {
			ordinaryCandidates = append(ordinaryCandidates, name)
		}
	}
	ordinaryCandidates, err = model.FilterImageGenerationModels(ordinaryCandidates)
	if err != nil {
		return nil, err
	}
	candidates := append(taskPluginCandidates, ordinaryCandidates...)
	slices.Sort(candidates)
	return candidates, nil
}

// canvasImageTaskPluginPriceConfigured keeps task-plugin image models in the
// shared canvas catalog when their plugin usage expression can price the
// request. Task usage expressions are resolved by plugin and cannot be
// represented by the legacy model price table used by HasFixedImageBilling.
func canvasImageTaskPluginPriceConfigured(modelName string) bool {
	for _, plugin := range pluginruntime.DefaultRegistry.Generation().PluginsByModel(modelName) {
		if catalogPluginHasProtocol(plugin, "openai_image", modelName) && taskPluginPriceConfigured(plugin, modelName) {
			return true
		}
	}
	return false
}

// PrepareCanvasBoardImage stages a single idempotent request before routing.
func PrepareCanvasBoardImage(c *gin.Context) {
	grant, _ := common.GetContextKeyType[service.CanvasGrant](c, canvasBoardModelGrant)
	idValues := c.Request.Header.Values("Idempotency-Key")
	if len(idValues) != 1 || !canonicalCanvasID(idValues[0]) || !canonicalCanvasID(c.Param("id")) || c.Request.URL.RawQuery != "" {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	key := model.CanvasGeneration{BoardId: c.Param("id"), ActorId: grant.UserID, RequestId: idValues[0]}
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		_, _, _, err := model.CanvasGenerationAccess(tx, key, false)
		return err
	})
	if err != nil {
		c.Abort()
		writeCanvasBoardError(c, err)
		return
	}
	key.Target, key.TargetRevision = c.GetHeader("X-Canvas-Image-Target"), c.GetHeader("X-Canvas-Target-Revision")
	if !validCanvasGenerationTarget(key) {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	storage, err := common.GetBodyStorage(c)
	if err != nil {
		status := http.StatusBadRequest
		if common.IsRequestBodyTooLargeError(err) {
			status = http.StatusRequestEntityTooLarge
		}
		c.AbortWithStatus(status)
		return
	}
	reader, err := storage.NewReader()
	if err != nil {
		c.AbortWithStatus(http.StatusServiceUnavailable)
		return
	}
	hash := sha256.New()
	fmt.Fprintln(hash, c.Request.URL.Path, c.GetHeader("Content-Type"), key.Target, key.TargetRevision)
	_, err = io.Copy(hash, reader)
	_ = reader.Close()
	if err != nil {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	key.Digest = fmt.Sprintf("%x", hash.Sum(nil))
	row, err := model.CanvasGenerationByKey(model.DB, key, false)
	if err == nil && row.Digest != key.Digest {
		err = model.ErrCanvasGenerationChanged
	}
	if errors.Is(err, gorm.ErrRecordNotFound) || err == nil && row.Status == model.CanvasGenerationReady {
		err = model.DB.Transaction(func(tx *gorm.DB) error {
			if _, _, _, err := model.CanvasGenerationAccess(tx, key, true); err != nil {
				return err
			}
			var err error
			row, err = model.CreateCanvasGeneration(tx, key)
			return err
		})
	}
	if err != nil {
		c.Abort()
		writeCanvasBoardError(c, err)
		return
	}
	c.Header("X-Canvas-Request-ID", key.RequestId)
	if row.Status != model.CanvasGenerationReady {
		c.Abort()
		if row.Status == model.CanvasGenerationSettled && len(row.Result) != 0 {
			c.Data(http.StatusOK, "application/json", row.Result)
			return
		}
		c.JSON(http.StatusConflict, gin.H{"error": gin.H{"code": "CANVAS_GENERATION_EXISTS", "status": publicCanvasGenerationStatus(row)}})
		return
	}
	// Only these fixed internal paths can enter the ordinary channel selector.
	operation := "generations"
	if strings.HasSuffix(c.FullPath(), "/images/edits") {
		operation = "edits"
	}
	c.Request.URL.Path = "/v1/images/" + operation
	c.Request.URL.RawPath = ""
	c.Request.RequestURI = c.Request.URL.Path
	confirmation := c.GetHeader("X-Canvas-Payment-Confirmation")
	if confirmation != "" && !canonicalCanvasID(confirmation) {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	for _, h := range []string{"Authorization", "Cookie", "X-Canvas-Internal-Secret", "X-Canvas-Grant", "X-Api-Key", "X-Goog-Api-Key", "X-Canvas-Payment-Confirmation", "Idempotency-Key", "X-Canvas-Image-Target", "X-Canvas-Target-Revision"} {
		c.Request.Header.Del(h)
	}
	service.GetChannelConstraints(c).AddFilter(hostdto.ChannelFilter{Kind: hostdto.FilterCanvasImage})
	c.Set(service.CanvasImageContextKey, &service.CanvasImageBilling{Key: row, SessionID: grant.SessionID, Confirmation: confirmation})
}

func canonicalCanvasID(value string) bool {
	id, err := uuid.Parse(value)
	return err == nil && id.String() == value && id != uuid.Nil
}

func validCanvasGenerationTarget(key model.CanvasGeneration) bool {
	if len(key.TargetRevision) > 128 || len(key.Target) > 400 {
		return false
	}
	if key.Target == "" {
		return key.TargetRevision == ""
	}
	var fields []string
	if common.UnmarshalJsonStr(key.Target, &fields) != nil || len(fields) != 3 || fields[0] != key.BoardId {
		return false
	}
	for _, value := range fields[1:] {
		if value == "" || len(value) > 128 || strings.ContainsAny(value, "\x00\r\n") {
			return false
		}
	}
	return true
}

// canvasImageWriter holds the upstream response until the billing ledger and
// image result are committed. Streaming output is unavailable on this route.
type canvasImageWriter struct {
	gin.ResponseWriter
	header   http.Header
	body     bytes.Buffer
	status   int
	written  bool
	overflow bool
}

func (w *canvasImageWriter) Header() http.Header { return w.header }
func (w *canvasImageWriter) Status() int         { return w.status }
func (w *canvasImageWriter) Size() int {
	if !w.written {
		return -1
	}
	return w.body.Len()
}
func (w *canvasImageWriter) Written() bool   { return w.written }
func (w *canvasImageWriter) WriteHeaderNow() { w.written = true }
func (w *canvasImageWriter) Flush()          {}
func (w *canvasImageWriter) WriteHeader(code int) {
	if !w.written {
		w.status = code
	}
}
func (w *canvasImageWriter) Write(b []byte) (int, error) {
	w.written = true
	if len(b) > service.CanvasImageMaxResponse-w.body.Len() {
		w.overflow = true
		return 0, errors.New("canvas image response is too large")
	}
	return w.body.Write(b)
}
func (w *canvasImageWriter) WriteString(value string) (int, error) { return w.Write([]byte(value)) }

func RunCanvasBoardImage(c *gin.Context) {
	// End the upstream request before its reservation can be treated as stale.
	ctx, cancel := context.WithTimeout(c.Request.Context(), 15*time.Minute)
	defer cancel()
	c.Request = c.Request.WithContext(ctx)
	state, _ := c.Get(service.CanvasImageContextKey)
	billing := state.(*service.CanvasImageBilling)
	original := c.Writer
	buffered := &canvasImageWriter{ResponseWriter: original, header: make(http.Header), status: http.StatusOK}
	billing.Result = func() []byte {
		data := buffered.body.Bytes()
		if buffered.status == http.StatusOK && !buffered.overflow && strings.HasPrefix(buffered.header.Get("Content-Type"), "application/json") && common.ValidJson(data) {
			return data
		}
		return nil
	}
	c.Writer = buffered
	defer func() {
		c.Writer = original
		if !billing.Committed() {
			if err := billing.Finish(false); err != nil {
				common.SysError(fmt.Sprintf("canvas generation %s could not finalize: %v", billing.Key.RequestId, err))
			}
		}
	}()
	if _, exists := c.Get(pluginruntime.ContextKeyPinnedEndpoint); exists {
		RelayTaskPluginEndpoint(c, func(c *gin.Context) {
			Relay(c, types.RelayFormatOpenAIImage)
		})
	} else {
		Relay(c, types.RelayFormatOpenAIImage)
	}
	c.Writer = original
	if billing.Quote != nil {
		c.JSON(http.StatusPaymentRequired, gin.H{"error": billing.Quote})
		return
	}
	data := buffered.body.Bytes()
	if !billing.Committed() {
		if err := billing.Finish(false); err != nil || buffered.status < 400 || !common.ValidJson(data) {
			writeCanvasBoardError(c, service.ErrCanvasPriceBound)
			return
		}
		c.Data(buffered.status, "application/json", data)
		return
	}
	c.Data(buffered.status, "application/json", data)
}
