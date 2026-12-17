package model

import (
	"errors"

	"github.com/QuantumNous/new-api/common"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	CanvasGenerationReady              = "ready"
	CanvasGenerationReserved           = "reserved"
	CanvasGenerationSubmitted          = "submitted"
	CanvasGenerationSettled            = "settled"
	CanvasGenerationReleased           = "released"
	CanvasGenerationReview             = "reconcile_required"
	CanvasGenerationWalletSource       = "wallet"
	CanvasGenerationSubscriptionSource = "subscription"
	CanvasGenerationPackageSource      = SubscriptionTypeCanvas
)

var (
	ErrCanvasGenerationChanged      = errors.New("canvas generation request has changed")
	ErrCanvasWalletInsufficient     = errors.New("wallet quota insufficient for canvas generation")
	ErrCanvasWalletCacheUnavailable = errors.New("canvas wallet quota is temporarily unavailable")
)

type CanvasGeneration struct {
	BoardId           string `json:"-" gorm:"primaryKey;size:36;index:idx_canvas_generation_board_created,priority:1"`
	ActorId           int    `json:"actorId" gorm:"primaryKey;autoIncrement:false"`
	RequestId         string `json:"requestId" gorm:"primaryKey;size:36"`
	Digest            string `json:"-" gorm:"size:64;not null"`
	Status            string `json:"status" gorm:"size:24;not null"`
	Source            string `json:"source,omitempty" gorm:"size:24;not null"`
	Model             string `json:"model,omitempty" gorm:"size:255;not null"`
	Quota             int64  `json:"quota" gorm:"not null"`
	Reserved          int64  `json:"-" gorm:"not null"`
	SubscriptionId    int    `json:"-" gorm:"not null"`
	QuotaRevision     int64  `json:"-" gorm:"not null"`
	ConfirmationHash  string `json:"-" gorm:"size:64;not null"`
	ConfirmationUntil int64  `json:"-" gorm:"not null"`
	ConfirmsSession   string `json:"-" gorm:"size:64;not null"`
	Quote             int64  `json:"-" gorm:"not null"`
	Target            string `json:"-" gorm:"size:400;not null"`
	TargetRevision    string `json:"targetRevision,omitempty" gorm:"size:128;not null"`
	Result            []byte `json:"-"`
	CreatedAt         int64  `json:"createdAt" gorm:"index:idx_canvas_generation_board_created,priority:2"`
	UpdatedAt         int64  `json:"-"`
}

func CanvasGenerationByKey(tx *gorm.DB, key CanvasGeneration, lock bool) (CanvasGeneration, error) {
	query := tx.Where("board_id = ? AND actor_id = ? AND request_id = ?", key.BoardId, key.ActorId, key.RequestId)
	if lock {
		query = lockForUpdate(query)
	}
	var row CanvasGeneration
	err := query.First(&row).Error
	return row, err
}

func CreateCanvasGeneration(tx *gorm.DB, key CanvasGeneration) (CanvasGeneration, error) {
	key.Status = CanvasGenerationReady
	if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "board_id"}, {Name: "actor_id"}, {Name: "request_id"}}, DoNothing: true}).Create(&key).Error; err != nil {
		return CanvasGeneration{}, err
	}
	row, err := CanvasGenerationByKey(tx, key, false)
	if err == nil && row.Digest != key.Digest {
		return row, ErrCanvasGenerationChanged
	}
	return row, err
}

func CanvasGenerationAccess(tx *gorm.DB, key CanvasGeneration, requireGrant bool) (CanvasBoard, CanvasBoardGrant, string, error) {
	board, err := CanvasBoardForUpdate(tx, key.BoardId)
	if err != nil {
		return board, CanvasBoardGrant{}, "", err
	}
	actor, err := CanvasBoardActor(tx, key.ActorId)
	if err != nil {
		return board, CanvasBoardGrant{}, "", err
	}
	role, err := ResolveCanvasBoardRole(tx, board, actor)
	if err != nil {
		return board, CanvasBoardGrant{}, "", err
	}
	if board.State != CanvasBoardActive || role == "" {
		return board, CanvasBoardGrant{}, "", ErrCanvasBoardDenied
	}
	if !requireGrant {
		return board, CanvasBoardGrant{}, role, nil
	}
	if !CanvasCanEdit(role) {
		return board, CanvasBoardGrant{}, role, ErrCanvasBoardDenied
	}
	var grant CanvasBoardGrant
	err = lockForUpdate(tx).Where("board_id = ? AND user_id = ?", board.Id, key.ActorId).First(&grant).Error
	if err == nil {
		if !grant.Enabled || grant.ExpiresAt <= common.GetTimestamp() {
			return board, grant, role, ErrCanvasBoardDenied
		}
		return board, grant, role, nil
	}
	// Without board package billing an editor may generate at their own
	// wallet or subscription expense, so an explicit grant row is optional.
	if errors.Is(err, gorm.ErrRecordNotFound) && !board.BillingEnabled {
		return board, CanvasBoardGrant{}, role, nil
	}
	return board, grant, role, err
}

func (row CanvasGeneration) NeedsReconciliation(now int64) bool {
	return row.Status == CanvasGenerationReview ||
		((row.Status == CanvasGenerationReserved || row.Status == CanvasGenerationSubmitted) && now-row.UpdatedAt >= 1800)
}

// CanvasBoardSessionApprovedTx reports whether the actor already confirmed
// ordinary billing for this board, grant session, and source with a quota at
// least as large as the pending charge.
func CanvasBoardSessionApprovedTx(tx *gorm.DB, boardId string, actorId int, source, sessionHash string, quota, now int64) bool {
	if tx == nil || boardId == "" || actorId <= 0 || source == "" || sessionHash == "" || quota <= 0 {
		return false
	}
	var approval CanvasBoardSessionApproval
	if err := tx.Where("board_id = ? AND actor_id = ? AND source = ?", boardId, actorId, source).First(&approval).Error; err != nil {
		return false
	}
	return approval.SessionHash == sessionHash && approval.ApprovedUntil > now && approval.ApprovedQuota >= quota
}

// UpsertCanvasBoardSessionApprovalTx records or extends the session-level
// payment approval, never lowering an already-approved quota ceiling.
func UpsertCanvasBoardSessionApprovalTx(tx *gorm.DB, boardId string, actorId int, source, sessionHash string, quota, until int64) error {
	if tx == nil || boardId == "" || actorId <= 0 || source == "" || sessionHash == "" || quota <= 0 || until <= 0 {
		return nil
	}
	var approval CanvasBoardSessionApproval
	err := tx.Where("board_id = ? AND actor_id = ? AND source = ?", boardId, actorId, source).First(&approval).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		approval = CanvasBoardSessionApproval{BoardId: boardId, ActorId: actorId, Source: source}
	} else if err != nil {
		return err
	}
	approval.SessionHash = sessionHash
	approval.ApprovedUntil = until
	if quota > approval.ApprovedQuota {
		approval.ApprovedQuota = quota
	}
	return tx.Save(&approval).Error
}

// ReserveCanvasWalletTx uses the same cache availability check as ordinary
// wallet debits, and persists the debit with the generation row.
func ReserveCanvasWalletTx(tx *gorm.DB, actorID, amount int) (cached bool, err error) {
	if tx == nil || actorID <= 0 || amount <= 0 || amount > common.MaxWalletQuota {
		return false, errors.New("invalid canvas wallet reservation")
	}
	if common.RedisEnabled {
		cacheResult, cacheErr := cacheTryReserveUserQuota(actorID, int64(amount))
		switch {
		case cacheErr != nil:
			if common.BatchUpdateEnabled {
				return false, ErrCanvasWalletCacheUnavailable
			}
			common.SysLog(common.LogText("canvas user quota cache reserve unavailable, falling back to database: %s", cacheErr.Error()))
		case cacheResult == cacheQuotaMiss:
			// The quote warms the cache before entering the SQL transaction.
			if common.BatchUpdateEnabled {
				return false, ErrCanvasWalletCacheUnavailable
			}
		case cacheResult == cacheQuotaInsufficient:
			return false, ErrCanvasWalletInsufficient
		case cacheResult == cacheQuotaOK:
			cached = true
		}
	}
	// The wallet debit and the generation row must survive a restart together.
	// A batched credit must reach the wallet table before it can fund a canvas request.
	result := tx.Model(&User{}).Where("id = ? AND quota >= ?", actorID, amount).
		Update("quota", gorm.Expr("quota - ?", amount))
	if result.Error != nil {
		return cached, result.Error
	}
	if result.RowsAffected != 1 {
		return cached, ErrCanvasWalletInsufficient
	}
	return cached, nil
}

func SyncCanvasWalletCredit(actorID, amount int) {
	syncCreditUserQuotaCache(actorID, amount, "canvas generation")
}

// FinalizeCanvasGenerationTx runs with the generation and board write locks.
// The reservation, its final charge, and any image result commit together.
func FinalizeCanvasGenerationTx(tx *gorm.DB, row *CanvasGeneration, status string, charge int64, result []byte) (int, error) {
	if row.Reserved <= 0 || charge < 0 || charge > row.Reserved {
		return 0, ErrCanvasGenerationChanged
	}
	row.Status, row.Result = status, result
	if status == CanvasGenerationReview {
		return 0, tx.Save(row).Error
	}
	refund := row.Reserved - charge
	var walletCredit int
	switch row.Source {
	case CanvasGenerationPackageSource:
		var grant CanvasBoardGrant
		if err := lockForUpdate(tx).Where("board_id = ? AND user_id = ?", row.BoardId, row.ActorId).First(&grant).Error; err != nil {
			return 0, err
		}
		if grant.Reserved < row.Reserved {
			return 0, ErrCanvasGenerationChanged
		}
		grant.Reserved -= row.Reserved
		grant.Used += charge
		if err := AdjustCanvasSubscriptionTx(tx, row.ActorId, row.SubscriptionId, row.QuotaRevision, -refund); err != nil {
			return 0, err
		}
		if err := tx.Save(&grant).Error; err != nil {
			return 0, err
		}
	case CanvasGenerationSubscriptionSource:
		if err := adjustCanvasGenerationSubscriptionTx(tx, row.ActorId, row.SubscriptionId, SubscriptionTypeStandard, row.QuotaRevision, -refund); err != nil {
			return 0, err
		}
	case CanvasGenerationWalletSource:
		if refund > 0 {
			walletCredit = int(refund)
			if err := increaseUserQuotaTx(tx, row.ActorId, walletCredit); err != nil {
				return 0, err
			}
		}
	default:
		return 0, ErrCanvasGenerationChanged
	}
	row.Quota, row.Reserved = charge, 0
	return walletCredit, tx.Save(row).Error
}
