package model

import (
	"errors"
	"slices"
	"strconv"
	"strings"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/setting/ratio_setting"
	"github.com/google/uuid"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

const (
	CanvasRoleOwner    = "owner"
	CanvasRoleManager  = "manager"
	CanvasRoleEditor   = "editor"
	CanvasRoleViewer   = "viewer"
	CanvasBoardPending = "pending"
	CanvasBoardActive  = "active"
	CanvasBoardDeleted = "deleted"
)

var (
	ErrCanvasBoardDenied = errors.New("canvas board access denied")
	ErrCanvasBoardInput  = errors.New("invalid canvas board request")
	ErrCanvasBoardState  = errors.New("canvas board is unavailable")
)

type CanvasBoard struct {
	Id              string `json:"id" gorm:"primaryKey;size:36"`
	OwnerId         int    `json:"ownerId" gorm:"not null;uniqueIndex:idx_canvas_board_source"`
	SourceProjectId string `json:"sourceProjectId" gorm:"size:128;not null;uniqueIndex:idx_canvas_board_source"`
	Title           string `json:"title" gorm:"size:240;not null"`
	State           string `json:"state" gorm:"size:16;not null"`
	BillingEnabled  bool   `json:"billingEnabled" gorm:"not null"`
}

type CanvasBoardMember struct {
	BoardId     string `json:"-" gorm:"primaryKey;size:36;index:idx_canvas_board_subject,priority:3"`
	SubjectKind string `json:"subjectKind" gorm:"primaryKey;size:8;index:idx_canvas_board_subject,priority:1"`
	Subject     string `json:"subject" gorm:"primaryKey;size:64;index:idx_canvas_board_subject,priority:2"`
	Role        string `json:"role" gorm:"size:16;not null"`
}

type CanvasBoardGrant struct {
	BoardId   string `json:"-" gorm:"primaryKey;size:36"`
	UserId    int    `json:"userId" gorm:"primaryKey;autoIncrement:false"`
	Limit     int64  `json:"limit" gorm:"not null"`
	Used      int64  `json:"used" gorm:"not null"`
	Reserved  int64  `json:"reserved" gorm:"not null"`
	ExpiresAt int64  `json:"expiresAt" gorm:"not null"`
	Enabled   bool   `json:"enabled" gorm:"not null"`
}

// CanvasBoardSessionApproval records per-(board, actor, source) consent for
// ordinary wallet or subscription billing within a single canvas grant session.
// Once an actor confirms a charge on a board, subsequent requests in the same
// session use this record to bypass the per-request 402 confirmation round-trip.
type CanvasBoardSessionApproval struct {
	BoardId       string `json:"-" gorm:"primaryKey;size:36"`
	ActorId       int    `json:"-" gorm:"primaryKey;autoIncrement:false"`
	Source        string `json:"-" gorm:"primaryKey;size:24"`
	SessionHash   string `json:"-" gorm:"size:64;not null"`
	ApprovedUntil int64  `json:"-" gorm:"not null"`
	ApprovedQuota int64  `json:"-" gorm:"not null"`
}

type CanvasBoardView struct {
	CanvasBoard
	Role                string `json:"role"`
	Active              bool   `json:"active"`
	CanConfigureBilling bool   `json:"canConfigureBilling"`
	CanManageSharing    bool   `json:"canManageSharing,omitempty"`
}

type CanvasBoardAction struct {
	Action          string `json:"action"`
	Id              string `json:"id"`
	SourceProjectId string `json:"sourceProjectId"`
	Title           string `json:"title"`
	SubjectKind     string `json:"subjectKind"`
	Subject         string `json:"subject"`
	Role            string `json:"role"`
	UserId          int    `json:"userId"`
	RequestId       string `json:"requestId"`
	Resolution      string `json:"resolution"`
	Limit           int64  `json:"limit"`
	ExpiresAt       int64  `json:"expiresAt"`
	Enabled         *bool  `json:"enabled"`
}

type CanvasBoardMembers struct {
	Members          []CanvasBoardMember `json:"members"`
	Grants           []CanvasBoardGrant  `json:"grants"`
	PackageRemaining *int64              `json:"packageRemaining,omitempty"`
}

type CanvasBoardAdminResolution struct {
	Board   CanvasBoardView     `json:"board"`
	Members []CanvasBoardMember `json:"members"`
	Grants  []CanvasBoardGrant  `json:"grants"`
}

func CanvasEffectiveRole(ownerID, actorID int, personal, group string) string {
	if ownerID == actorID {
		return CanvasRoleOwner
	}
	if personal != "" {
		return personal
	}
	return group
}

func CanvasCanEdit(role string) bool {
	return role == CanvasRoleEditor || CanvasCanManage(role)
}

func CanvasCanManage(role string) bool {
	return role == CanvasRoleOwner || role == CanvasRoleManager
}

func ResolveCanvasBoardRole(tx *gorm.DB, board CanvasBoard, actor User) (string, error) {
	if board.OwnerId == actor.Id {
		return CanvasRoleOwner, nil
	}
	var members []CanvasBoardMember
	if err := tx.Where("board_id = ? AND ((subject_kind = ? AND subject = ?) OR (subject_kind = ? AND subject = ?))",
		board.Id, "user", strconv.Itoa(actor.Id), "group", actor.Group).Find(&members).Error; err != nil {
		return "", err
	}
	var personal, group string
	for _, member := range members {
		if member.SubjectKind == "user" && member.Subject == strconv.Itoa(actor.Id) {
			personal = member.Role
		} else if member.SubjectKind == "group" && member.Subject == actor.Group {
			group = member.Role
		}
	}
	return CanvasEffectiveRole(board.OwnerId, actor.Id, personal, group), nil
}

func CanvasBoardActor(tx *gorm.DB, actorID int) (User, error) {
	var actor User
	err := tx.Select("id", commonGroupCol, "role", "status").Where("id = ? AND status = ?", actorID, common.UserStatusEnabled).First(&actor).Error
	return actor, err
}

func CanvasBoardActorForRelay(actorID int) (*UserBase, error) {
	var actor User
	err := DB.Select("id", commonGroupCol, "quota", "role", "status", "username", "setting", "auth_version").Where("id = ? AND status = ?", actorID, common.UserStatusEnabled).First(&actor).Error
	if err != nil {
		return nil, err
	}
	return actor.ToBaseUser(), nil
}

func CanvasBoardForUpdate(tx *gorm.DB, id string) (CanvasBoard, error) {
	var board CanvasBoard
	err := lockForUpdate(tx).Where("id = ?", id).First(&board).Error
	return board, err
}

func canvasBoardView(board CanvasBoard, role string, canConfigureBilling bool) CanvasBoardView {
	return CanvasBoardView{CanvasBoard: board, Role: role, Active: board.State == CanvasBoardActive, CanConfigureBilling: canConfigureBilling}
}

func validCanvasProjectKey(key string) bool {
	if len(key) == 0 || len(key) > 128 {
		return false
	}
	return strings.IndexFunc(key, func(r rune) bool {
		return !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_')
	}) < 0
}

func ApplyCanvasBoardAction(actorID int, canConfigureBilling bool, input CanvasBoardAction) (any, error) {
	var result any
	var walletCredit int
	err := DB.Transaction(func(tx *gorm.DB) error {
		actor, err := CanvasBoardActor(tx, actorID)
		if err != nil {
			return err
		}
		if input.Action == "list" || input.Action == "sources" {
			var boards []CanvasBoard
			query := tx
			if input.Action == "sources" {
				query = query.Where("owner_id = ?", actorID)
			} else {
				assigned := tx.Model(&CanvasBoardMember{}).Select("board_id").Where("(subject_kind = ? AND subject = ?) OR (subject_kind = ? AND subject = ?)", "user", strconv.Itoa(actorID), "group", actor.Group)
				query = query.Where("state = ? AND (owner_id = ? OR id IN (?))", CanvasBoardActive, actorID, assigned)
			}
			if err := query.Order("id").Find(&boards).Error; err != nil {
				return err
			}
			views := make([]CanvasBoardView, 0, len(boards))
			for _, board := range boards {
				role, err := ResolveCanvasBoardRole(tx, board, actor)
				if err != nil {
					return err
				}
				if role != "" {
					views = append(views, canvasBoardView(board, role, canConfigureBilling))
				}
			}
			result = views
			return nil
		}
		if input.Action == "create" || input.Action == "source" {
			if !validCanvasProjectKey(input.SourceProjectId) {
				return ErrCanvasBoardInput
			}
			query := tx.Where("owner_id = ? AND source_project_id = ?", actorID, input.SourceProjectId)
			var board CanvasBoard
			if input.Action == "source" {
				if err := query.First(&board).Error; err != nil {
					return err
				}
			} else {
				if input.Title == "" || len(input.Title) > 240 {
					return ErrCanvasBoardInput
				}
				board = CanvasBoard{Id: uuid.NewString(), OwnerId: actorID, SourceProjectId: input.SourceProjectId, Title: input.Title, State: CanvasBoardPending}
				if err := tx.Clauses(clause.OnConflict{Columns: []clause.Column{{Name: "owner_id"}, {Name: "source_project_id"}}, DoNothing: true}).Create(&board).Error; err != nil {
					return err
				}
				board = CanvasBoard{}
				if err := query.First(&board).Error; err != nil {
					return err
				}
				if board.State == CanvasBoardDeleted {
					return ErrCanvasBoardState
				}
			}
			result = canvasBoardView(board, CanvasRoleOwner, canConfigureBilling)
			return nil
		}
		if _, err := uuid.Parse(input.Id); err != nil || len(input.Id) != 36 {
			return ErrCanvasBoardInput
		}
		board, err := CanvasBoardForUpdate(tx, input.Id)
		if err != nil {
			return err
		}
		role, err := ResolveCanvasBoardRole(tx, board, actor)
		if err != nil {
			return err
		}
		if input.Action == "billing.set" {
			if !canConfigureBilling || !CanvasCanManage(role) || board.State != CanvasBoardActive || input.Enabled == nil {
				return ErrCanvasBoardDenied
			}
			board.BillingEnabled = *input.Enabled
			result = canvasBoardView(board, role, canConfigureBilling)
			return tx.Save(&board).Error
		}
		if role == "" || board.State == CanvasBoardDeleted || (board.State != CanvasBoardActive && input.Action != "activate") {
			return ErrCanvasBoardDenied
		}
		result = canvasBoardView(board, role, canConfigureBilling)
		switch input.Action {
		case "resolve":
			return nil
		case "grant.self":
			view := CanvasBoardMembers{Members: []CanvasBoardMember{}, Grants: []CanvasBoardGrant{}}
			if err := tx.Where("board_id = ? AND user_id = ?", board.Id, actorID).Find(&view.Grants).Error; err != nil {
				return err
			}
			remaining, err := CanvasSubscriptionRemainingTx(tx, actorID)
			if err != nil {
				return err
			}
			view.PackageRemaining = &remaining
			result = view
			return nil
		case "activate", "delete", "patch":
			if input.Action != "patch" && role != CanvasRoleOwner || input.Action == "patch" && !CanvasCanEdit(role) {
				return ErrCanvasBoardDenied
			}
			switch input.Action {
			case "activate":
				board.State = CanvasBoardActive
			case "delete":
				var held int64
				if err := tx.Model(&CanvasGeneration{}).Where("board_id = ? AND reserved > 0", board.Id).Count(&held).Error; err != nil {
					return err
				}
				if held > 0 {
					return ErrCanvasBoardState
				}
				board.State = CanvasBoardDeleted
			case "patch":
				if input.Enabled != nil {
					return ErrCanvasBoardInput
				}
				if input.Title != "" {
					if len(input.Title) > 240 {
						return ErrCanvasBoardInput
					}
					board.Title = input.Title
				}
			}
			result = canvasBoardView(board, role, canConfigureBilling)
			return tx.Save(&board).Error
		case "members", "member.put", "member.delete", "grant.put", "grant.delete":
			if !CanvasCanManage(role) {
				return ErrCanvasBoardDenied
			}
			return applyCanvasBoardManagement(tx, board, role, input, &result)
		case "generation.resolve":
			if !canConfigureBilling || !CanvasCanManage(role) {
				return ErrCanvasBoardDenied
			}
			requestID, err := uuid.Parse(input.RequestId)
			if err != nil || requestID == uuid.Nil || requestID.String() != input.RequestId || input.UserId <= 0 {
				return ErrCanvasBoardInput
			}
			row, err := CanvasGenerationByKey(tx, CanvasGeneration{BoardId: board.Id, ActorId: input.UserId, RequestId: input.RequestId}, true)
			if err != nil {
				return err
			}
			status, charge := CanvasGenerationReleased, int64(0)
			switch input.Resolution {
			case "release":
			case "charge":
				status, charge = CanvasGenerationSettled, row.Reserved
			default:
				return ErrCanvasBoardInput
			}
			if !row.NeedsReconciliation(GetDBTimestampTx(tx)) || (row.Status == CanvasGenerationReserved && status == CanvasGenerationSettled) {
				return ErrCanvasGenerationChanged
			}
			walletCredit, err = FinalizeCanvasGenerationTx(tx, &row, status, charge, nil)
			result = row
			return err
		default:
			return ErrCanvasBoardInput
		}
	})
	if err == nil && walletCredit > 0 {
		SyncCanvasWalletCredit(input.UserId, walletCredit)
	}
	return result, err
}

// ApplyCanvasBoardAdminAction applies the cross-board actions reserved for
// users who have the CanvasOperate permission. The controller authenticates
// that capability before calling this function.
func ApplyCanvasBoardAdminAction(actorID int, canConfigureBilling bool, input CanvasBoardAction) (any, error) {
	var result any
	err := DB.Transaction(func(tx *gorm.DB) error {
		if _, err := CanvasBoardActor(tx, actorID); err != nil {
			return err
		}
		if input.Action == "admin.list" {
			var boards []CanvasBoard
			if err := tx.Where("state = ?", CanvasBoardActive).Order("id").Find(&boards).Error; err != nil {
				return err
			}
			views := make([]CanvasBoardView, 0, len(boards))
			for _, board := range boards {
				view := canvasBoardView(board, CanvasRoleManager, canConfigureBilling)
				view.CanManageSharing = true
				views = append(views, view)
			}
			result = views
			return nil
		}
		if _, err := uuid.Parse(input.Id); err != nil || len(input.Id) != 36 {
			return ErrCanvasBoardInput
		}
		board, err := CanvasBoardForUpdate(tx, input.Id)
		if err != nil {
			return err
		}
		if board.State != CanvasBoardActive {
			return ErrCanvasBoardDenied
		}
		boardView := canvasBoardView(board, CanvasRoleManager, canConfigureBilling)
		boardView.CanManageSharing = true
		switch input.Action {
		case "admin.resolve":
			var members []CanvasBoardMember
			if err := tx.Where("board_id = ?", board.Id).Order("subject_kind, subject").Find(&members).Error; err != nil {
				return err
			}
			var grants []CanvasBoardGrant
			if err := tx.Where("board_id = ?", board.Id).Order("user_id").Find(&grants).Error; err != nil {
				return err
			}
			result = CanvasBoardAdminResolution{Board: boardView, Members: members, Grants: grants}
			return nil
		case "admin.members.get":
			var members CanvasBoardMembers
			if err := tx.Where("board_id = ?", board.Id).Order("subject_kind, subject").Find(&members.Members).Error; err != nil {
				return err
			}
			if err := tx.Where("board_id = ?", board.Id).Order("user_id").Find(&members.Grants).Error; err != nil {
				return err
			}
			result = members
			return nil
		case "admin.billing.set":
			if !canConfigureBilling || input.Enabled == nil {
				return ErrCanvasBoardDenied
			}
			board.BillingEnabled = *input.Enabled
			view := canvasBoardView(board, CanvasRoleManager, true)
			view.CanManageSharing = true
			result = view
			return tx.Save(&board).Error
		case "admin.patch":
			if input.Enabled != nil {
				return ErrCanvasBoardInput
			}
			if input.Title != "" {
				if len(input.Title) > 240 {
					return ErrCanvasBoardInput
				}
				board.Title = input.Title
			}
			view := canvasBoardView(board, CanvasRoleManager, canConfigureBilling)
			view.CanManageSharing = true
			result = view
			return tx.Save(&board).Error
		case "admin.member.put", "admin.member.delete", "admin.grant.put", "admin.grant.delete":
			input.Action = strings.TrimPrefix(input.Action, "admin.")
			result = boardView
			return applyCanvasBoardManagement(tx, board, CanvasRoleOwner, input, &result)
		default:
			return ErrCanvasBoardInput
		}
	})
	return result, err
}

func applyCanvasBoardManagement(tx *gorm.DB, board CanvasBoard, role string, input CanvasBoardAction, result *any) error {
	switch input.Action {
	case "members":
		members := CanvasBoardMembers{Members: []CanvasBoardMember{}, Grants: []CanvasBoardGrant{}}
		if err := tx.Where("board_id = ?", board.Id).Order("subject_kind, subject").Find(&members.Members).Error; err != nil {
			return err
		}
		if err := tx.Where("board_id = ?", board.Id).Order("user_id").Find(&members.Grants).Error; err != nil {
			return err
		}
		*result = members
		return nil
	case "member.put", "member.delete":
		if input.Subject == "" || len(input.Subject) > 64 {
			return ErrCanvasBoardInput
		}
		switch input.SubjectKind {
		case "user":
			id, err := strconv.Atoi(input.Subject)
			if err != nil || id <= 0 || strconv.Itoa(id) != input.Subject || id == board.OwnerId {
				return ErrCanvasBoardInput
			}
			if input.Action == "member.put" {
				if _, err := CanvasBoardActor(tx, id); err != nil {
					return err
				}
			}
		case "group":
			if input.Action == "member.put" && !ratio_setting.ContainsGroupRatio(input.Subject) {
				// Check exact spelling even under case-insensitive SQL collations.
				var groups []string
				if err := tx.Model(&User{}).Where(commonGroupCol+" = ?", input.Subject).Pluck(commonGroupCol, &groups).Error; err != nil {
					return err
				}
				if !slices.Contains(groups, input.Subject) {
					return ErrCanvasBoardInput
				}
			}
		default:
			return ErrCanvasBoardInput
		}
		member := CanvasBoardMember{BoardId: board.Id, SubjectKind: input.SubjectKind, Subject: input.Subject}
		if err := tx.Where(&member).First(&member).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if member.Subject != input.Subject || member.SubjectKind != input.SubjectKind {
			return ErrCanvasBoardInput
		}
		if role != CanvasRoleOwner && (member.Role == CanvasRoleManager || input.Role == CanvasRoleManager) {
			return ErrCanvasBoardDenied
		}
		if input.Action == "member.delete" {
			return tx.Delete(&member).Error
		}
		if input.Role != CanvasRoleViewer && input.Role != CanvasRoleEditor && input.Role != CanvasRoleManager {
			return ErrCanvasBoardInput
		}
		member.Role = input.Role
		return tx.Save(&member).Error
	case "grant.put", "grant.delete":
		if input.UserId <= 0 {
			return ErrCanvasBoardInput
		}
		grant := CanvasBoardGrant{BoardId: board.Id, UserId: input.UserId}
		if err := tx.Where(&grant).First(&grant).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		if input.Action == "grant.delete" {
			return tx.Model(&grant).Update("enabled", false).Error
		}
		if input.Limit < 0 || input.Limit > int64(common.MaxWalletQuota) || input.Limit < grant.Used+grant.Reserved || input.ExpiresAt <= GetDBTimestampTx(tx) {
			return ErrCanvasBoardInput
		}
		user, err := CanvasBoardActor(tx, input.UserId)
		if err != nil {
			return err
		}
		targetRole, err := ResolveCanvasBoardRole(tx, board, user)
		if err != nil {
			return err
		}
		if !CanvasCanEdit(targetRole) {
			return ErrCanvasBoardDenied
		}
		grant.Limit, grant.ExpiresAt, grant.Enabled = input.Limit, input.ExpiresAt, input.Enabled == nil || *input.Enabled
		return tx.Save(&grant).Error
	}
	return ErrCanvasBoardInput
}
