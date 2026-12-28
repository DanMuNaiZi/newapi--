package service

import (
	"crypto/sha256"
	"crypto/subtle"
	"errors"
	"fmt"
	"net/http"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/model"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	"github.com/QuantumNous/new-api/relaykit/types"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"gorm.io/gorm"
)

const (
	CanvasImageContextKey = "canvas_image_billing"
	// CanvasImageTaskPluginBridgeKey marks an openai_image task-plugin request
	// whose CanvasImageBilling settlement is completed after the plugin result
	// has been rendered.
	CanvasImageTaskPluginBridgeKey = "canvas_image_task_plugin_bridge"
	CanvasImageMaxResponse         = 32 << 20
	// How long a board-scoped payment confirmation keeps covering later
	// requests in the same canvas grant session for the same funding source.
	canvasBoardSessionApprovalTTL = 8 * 60 * 60
)

var (
	ErrCanvasGenerationBusy = errors.New("canvas generation already submitted")
	ErrCanvasPriceBound     = errors.New("the image model must have a bounded, fixed image price")
)

type CanvasPaymentQuote struct {
	Code         string `json:"code"`
	Message      string `json:"message"`
	Source       string `json:"source"`
	MaxQuota     int64  `json:"max_quota"`
	Confirmation string `json:"confirmation"`
}

// CanvasImageBilling pins each request to one decision and one generation row.
// Ordinary funding is reserved only after confirmation is consumed.
type CanvasImageBilling struct {
	Key              model.CanvasGeneration
	SessionID        string
	Confirmation     string
	Quote            *CanvasPaymentQuote
	Info             *relaycommon.RelayInfo
	Result           func() []byte
	bound            int
	charge           int
	reserved         int
	submitted        bool
	providerDeclined bool
	committed        bool
}

func IsCanvasImageTaskPluginBridge(c *gin.Context) bool {
	return c != nil && c.GetBool(CanvasImageTaskPluginBridgeKey)
}

func canvasConfirmationFingerprint(value string) string {
	return fmt.Sprintf("%x", sha256.Sum256([]byte(value)))
}

func canvasPlainFunding(tx *gorm.DB, info *relaycommon.RelayInfo, amount int64, walletQuota int) (string, error) {
	preference := common.NormalizeBillingPreference(info.UserSetting.BillingPreference)
	walletAvailable := int64(walletQuota) >= amount
	if preference == "wallet_only" {
		if walletAvailable {
			return BillingSourceWallet, nil
		}
		return "", ErrInsufficientWalletQuota
	}
	if preference == "wallet_first" && walletAvailable {
		return BillingSourceWallet, nil
	}
	available, err := model.StandardSubscriptionCanReserveTx(tx, info.UserId, amount)
	if err != nil {
		return "", err
	}
	if available {
		return BillingSourceSubscription, nil
	}
	if preference == "subscription_first" {
		var blocked int64
		err := tx.Model(&model.UserSubscription{}).Where("user_id = ? AND status = ? AND end_time > ? AND usage_type = ? AND allow_wallet_overflow = ?", info.UserId, "active", model.GetDBTimestampTx(tx), model.SubscriptionTypeStandard, false).Count(&blocked).Error
		if err != nil {
			return "", err
		}
		if blocked == 0 {
			if walletAvailable {
				return BillingSourceWallet, nil
			}
			return "", ErrInsufficientWalletQuota
		}
	}
	return "", model.ErrCanvasSubscriptionInsufficient
}

// Begin is called after request conversion and channel selection. The bound is
// based on the actual outbound route and quota math, before any provider sees it.
func (s *CanvasImageBilling) Begin(amount int) *types.NewAPIError {
	if amount <= 0 {
		return canvasBillingError(ErrCanvasPriceBound, http.StatusBadRequest)
	}
	walletQuota, walletErr := model.GetUserQuota(s.Info.UserId, false)
	var row model.CanvasGeneration
	var subscription *model.UserSubscription
	var walletCacheReserved bool
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		board, grant, _, err := model.CanvasGenerationAccess(tx, s.Key, true)
		if err != nil {
			return err
		}
		row, err = model.CanvasGenerationByKey(tx, s.Key, true)
		if err != nil {
			return err
		}
		if row.Status != model.CanvasGenerationReady {
			return ErrCanvasGenerationBusy
		}
		row.Model = s.Info.GetOriginModelName()
		quota := int64(amount)
		if board.BillingEnabled && grant.Limit-grant.Used-grant.Reserved >= quota {
			sub, err := model.ReserveCanvasSubscriptionTx(tx, row.ActorId, quota)
			if err == nil {
				subscription = sub
				row.Source, row.SubscriptionId, row.QuotaRevision = model.CanvasGenerationPackageSource, sub.Id, sub.QuotaRevision
				row.Reserved, row.Status = quota, model.CanvasGenerationReserved
				row.ConfirmationHash, row.ConfirmsSession, row.ConfirmationUntil = "", "", 0
				grant.Reserved += quota
				if err := tx.Save(&grant).Error; err != nil {
					return err
				}
				return tx.Save(&row).Error
			}
			if !errors.Is(err, model.ErrCanvasSubscriptionInsufficient) {
				return err
			}
		}
		if walletErr != nil && common.NormalizeBillingPreference(s.Info.UserSetting.BillingPreference) != "subscription_only" {
			return walletErr
		}
		source, err := canvasPlainFunding(tx, s.Info, quota, walletQuota)
		if err != nil {
			return err
		}
		now := model.GetDBTimestampTx(tx)
		sessionHash := canvasConfirmationFingerprint(s.SessionID)
		// A prior confirmation on this board already covered the same funding
		// source for this grant session, so no fresh 402 round-trip is needed.
		sessionApproved := model.CanvasBoardSessionApprovedTx(tx, s.Key.BoardId, s.Key.ActorId, source, sessionHash, quota, now)
		if !sessionApproved && (s.Confirmation == "" || row.ConfirmationUntil <= now || row.ConfirmsSession != sessionHash ||
			row.Source != source || row.Quote < quota || subtle.ConstantTimeCompare([]byte(row.ConfirmationHash), []byte(canvasConfirmationFingerprint(s.Confirmation))) != 1) {
			confirmation := uuid.NewString()
			row.ConfirmationHash, row.ConfirmsSession = canvasConfirmationFingerprint(confirmation), sessionHash
			row.ConfirmationUntil, row.Quote, row.Source = now+120, quota, source
			s.Quote = &CanvasPaymentQuote{Code: "CANVAS_PAYMENT_CONFIRMATION_REQUIRED", Message: "Confirm the ordinary image charge before generating", Source: source, MaxQuota: quota, Confirmation: confirmation}
			return tx.Save(&row).Error
		}
		if source == BillingSourceWallet {
			walletCacheReserved, err = model.ReserveCanvasWalletTx(tx, row.ActorId, amount)
			if err != nil {
				return err
			}
		} else {
			subscription, err = model.ReserveCanvasGenerationSubscriptionTx(tx, row.ActorId, model.SubscriptionTypeStandard, quota)
			if err != nil {
				return err
			}
			row.SubscriptionId, row.QuotaRevision = subscription.Id, subscription.QuotaRevision
		}
		row.Source, row.Status, row.Reserved = source, model.CanvasGenerationReserved, quota
		row.ConfirmationHash, row.ConfirmsSession, row.ConfirmationUntil = "", "", 0
		// Remember the session-scoped consent so the next request on this board
		// settles without another confirmation exchange.
		if err := model.UpsertCanvasBoardSessionApprovalTx(tx, s.Key.BoardId, s.Key.ActorId, source, sessionHash, quota, now+canvasBoardSessionApprovalTTL); err != nil {
			return err
		}
		return tx.Save(&row).Error
	})
	if err != nil {
		if walletCacheReserved {
			model.SyncCanvasWalletCredit(s.Key.ActorId, amount)
		}
		s.Quote = nil
		status := http.StatusServiceUnavailable
		switch {
		case errors.Is(err, model.ErrCanvasBoardDenied), errors.Is(err, model.ErrCanvasSubscriptionInsufficient),
			errors.Is(err, model.ErrCanvasWalletInsufficient), errors.Is(err, ErrInsufficientWalletQuota), errors.Is(err, gorm.ErrRecordNotFound):
			status = http.StatusForbidden
		case errors.Is(err, ErrCanvasGenerationBusy):
			status = http.StatusConflict
		}
		return canvasBillingError(err, status)
	}
	if s.Quote != nil {
		return canvasBillingError(errors.New(s.Quote.Code), http.StatusPaymentRequired)
	}
	s.Key, s.bound, s.reserved = row, amount, amount
	s.Info.BillingSource = BillingSourceWallet
	s.Info.UserQuota = walletQuota
	if subscription != nil {
		s.Info.BillingSource = BillingSourceSubscription
		s.Info.SubscriptionId = subscription.Id
		s.Info.SubscriptionPreConsumed = int64(amount)
		s.Info.SubscriptionAmountTotal = subscription.AmountTotal
		s.Info.SubscriptionAmountUsedAfterPreConsume = subscription.AmountUsed
		s.Info.SubscriptionPlanId = subscription.PlanId
		if plan, err := model.GetSubscriptionPlanInfoByUserSubscriptionId(subscription.Id); err == nil {
			s.Info.SubscriptionPlanTitle = plan.PlanTitle
		}
	}
	s.Info.FinalPreConsumedQuota = amount
	return nil
}

func (s *CanvasImageBilling) MarkSubmitted() error {
	if err := model.DB.Transaction(func(tx *gorm.DB) error {
		if _, _, _, err := model.CanvasGenerationAccess(tx, s.Key, true); err != nil {
			return err
		}
		row, err := model.CanvasGenerationByKey(tx, s.Key, true)
		if err != nil {
			return err
		}
		if row.Status == model.CanvasGenerationSubmitted {
			return nil
		}
		if row.Status != model.CanvasGenerationReserved {
			return ErrCanvasGenerationBusy
		}
		row.Status = model.CanvasGenerationSubmitted
		return tx.Save(&row).Error
	}); err != nil {
		return err
	}
	s.submitted = true
	s.providerDeclined = false
	return nil
}

func (s *CanvasImageBilling) MarkProviderDeclined() { s.providerDeclined = true }

func (s *CanvasImageBilling) Reserve(quota int) error {
	if quota < 0 || s.bound != 0 && quota > s.bound {
		return ErrCanvasPriceBound
	}
	return nil
}

func (s *CanvasImageBilling) ReserveBeforeSubmit(quota int) error { return s.Reserve(quota) }
func (s *CanvasImageBilling) GetPreConsumedQuota() int            { return s.reserved }
func (s *CanvasImageBilling) NeedsRefund() bool                   { return s.reserved > 0 }
func (s *CanvasImageBilling) Refund(_ *gin.Context)               { _ = s.Finish(false) }

func (s *CanvasImageBilling) Settle(actual int) error {
	if !s.submitted || actual < 0 || actual > s.bound || s.Info.QuotaClamp != nil {
		return ErrCanvasPriceBound
	}
	if s.committed {
		return nil
	}
	s.charge = actual
	if err := s.Finish(true); err != nil {
		return err
	}
	s.committed = true
	return nil
}

func (s *CanvasImageBilling) Committed() bool { return s.committed }

// Finish saves the result and settles the dedicated subscription and board
// grant together. Once submitted an uncertain operation stays held for review.
func (s *CanvasImageBilling) Finish(settle bool) error {
	if s.reserved == 0 {
		return nil
	}
	status := model.CanvasGenerationReleased
	if s.submitted && !s.providerDeclined {
		status = model.CanvasGenerationReview
	}
	var raw []byte
	var charge int64
	if settle {
		raw = s.Result()
		if raw == nil {
			return ErrCanvasPriceBound
		}
		status = model.CanvasGenerationSettled
		charge = int64(s.charge)
	}
	var walletCredit int
	err := model.DB.Transaction(func(tx *gorm.DB) error {
		if _, err := model.CanvasBoardForUpdate(tx, s.Key.BoardId); err != nil {
			return err
		}
		row, err := model.CanvasGenerationByKey(tx, s.Key, true)
		if err != nil {
			return err
		}
		if row.Status != model.CanvasGenerationSubmitted && row.Status != model.CanvasGenerationReserved {
			if settle {
				return ErrCanvasGenerationBusy
			}
			return nil
		}
		walletCredit, err = model.FinalizeCanvasGenerationTx(tx, &row, status, charge, raw)
		return err
	})
	if err == nil {
		if walletCredit > 0 {
			model.SyncCanvasWalletCredit(s.Key.ActorId, walletCredit)
		}
		if settle && s.Info.BillingSource == BillingSourceSubscription {
			s.Info.SubscriptionPostDelta = charge - int64(s.reserved)
		}
		s.reserved = 0
	}
	return err
}

func canvasBillingError(err error, status int) *types.NewAPIError {
	return types.NewErrorWithStatusCode(err, types.ErrorCodeInsufficientUserQuota, status, types.ErrOptionWithSkipRetry())
}
