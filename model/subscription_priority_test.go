package model

import (
	"errors"
	"os"
	"strconv"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/glebarez/sqlite"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"gorm.io/driver/mysql"
	"gorm.io/driver/postgres"
	"gorm.io/gorm"
	"gorm.io/gorm/schema"
)

func TestPreConsumeUserSubscriptionPrefersUserPriority(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&SubscriptionPreConsumeRecord{}))
	t.Cleanup(func() {
		DB.Exec("DELETE FROM subscription_pre_consume_records")
	})

	now := GetDBTimestamp()
	planPriorityOne := 1
	planPriorityTwo := 2
	userPriorityOne := 1
	userPriorityTwo := 2
	firstPlan := &SubscriptionPlan{Id: 9811, Title: "First", DurationUnit: SubscriptionDurationMonth, DurationValue: 1, TotalAmount: 1000, ConsumePriority: &planPriorityOne}
	secondPlan := &SubscriptionPlan{Id: 9812, Title: "Second", DurationUnit: SubscriptionDurationMonth, DurationValue: 1, TotalAmount: 1000, ConsumePriority: &planPriorityTwo}
	seedSubscriptionResetPlan(t, firstPlan)
	seedSubscriptionResetPlan(t, secondPlan)
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9821, UserId: 981, PlanId: firstPlan.Id, AmountTotal: 1000, EndTime: now + 3600, Status: "active", UserConsumePriority: &userPriorityTwo})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9822, UserId: 981, PlanId: secondPlan.Id, AmountTotal: 1000, EndTime: now + 7200, Status: "active", UserConsumePriority: &userPriorityOne})

	result, err := PreConsumeUserSubscription("priority-user", 981, "gpt-5", 0, 100)

	require.NoError(t, err)
	assert.Equal(t, 9822, result.UserSubscriptionId)
}

func TestPreConsumeUserSubscriptionUsesPlanPriorityBeforeExpiry(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&SubscriptionPreConsumeRecord{}))
	t.Cleanup(func() {
		DB.Exec("DELETE FROM subscription_pre_consume_records")
	})

	now := GetDBTimestamp()
	planPriorityOne := 1
	planPriorityTwo := 2
	firstPlan := &SubscriptionPlan{Id: 9831, Title: "First", DurationUnit: SubscriptionDurationMonth, DurationValue: 1, TotalAmount: 1000, ConsumePriority: &planPriorityOne}
	secondPlan := &SubscriptionPlan{Id: 9832, Title: "Second", DurationUnit: SubscriptionDurationMonth, DurationValue: 1, TotalAmount: 1000, ConsumePriority: &planPriorityTwo}
	seedSubscriptionResetPlan(t, firstPlan)
	seedSubscriptionResetPlan(t, secondPlan)
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9841, UserId: 983, PlanId: firstPlan.Id, AmountTotal: 1000, EndTime: now + 7200, Status: "active"})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9842, UserId: 983, PlanId: secondPlan.Id, AmountTotal: 1000, EndTime: now + 3600, Status: "active"})

	result, err := PreConsumeUserSubscription("priority-plan", 983, "gpt-5", 0, 100)

	require.NoError(t, err)
	assert.Equal(t, 9841, result.UserSubscriptionId)
}

func TestResetUserSubscriptionConsumePriorityRestoresPlanPriority(t *testing.T) {
	truncateTables(t)
	require.NoError(t, DB.AutoMigrate(&SubscriptionPreConsumeRecord{}))
	t.Cleanup(func() {
		require.NoError(t, DB.Where("request_id = ?", "priority-reset").Delete(&SubscriptionPreConsumeRecord{}).Error)
	})

	now := GetDBTimestamp()
	planPriorityOne := 1
	planPriorityTwo := 2
	userPriorityOne := 1
	userPriorityTwo := 2
	firstPlan := &SubscriptionPlan{Id: 9851, Title: "First", DurationUnit: SubscriptionDurationMonth, DurationValue: 1, TotalAmount: 1000, ConsumePriority: &planPriorityOne}
	secondPlan := &SubscriptionPlan{Id: 9852, Title: "Second", DurationUnit: SubscriptionDurationMonth, DurationValue: 1, TotalAmount: 1000, ConsumePriority: &planPriorityTwo}
	seedSubscriptionResetPlan(t, firstPlan)
	seedSubscriptionResetPlan(t, secondPlan)
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9861, UserId: 985, PlanId: firstPlan.Id, AmountTotal: 1000, EndTime: now + 7200, Status: "active", UserConsumePriority: &userPriorityTwo})
	seedSubscriptionResetSub(t, &UserSubscription{Id: 9862, UserId: 985, PlanId: secondPlan.Id, AmountTotal: 1000, EndTime: now + 3600, Status: "active", UserConsumePriority: &userPriorityOne})

	require.NoError(t, ResetUserSubscriptionConsumePriority(985))
	result, err := PreConsumeUserSubscription("priority-reset", 985, "gpt-5", 0, 100)

	require.NoError(t, err)
	assert.Equal(t, 9861, result.UserSubscriptionId)
}

func TestCanvasSubscriptionIsolatedQuotaMatrix(t *testing.T) {
	for _, backend := range []string{"sqlite", "mysql", "postgres"} {
		t.Run(backend, func(t *testing.T) {
			var driver gorm.Dialector
			var databaseType common.DatabaseType
			switch backend {
			case "sqlite":
				driver = sqlite.Open(":memory:")
				databaseType = common.DatabaseTypeSQLite
			case "mysql":
				dsn := os.Getenv("TEST_MYSQL_DSN")
				if dsn == "" {
					t.Skip("TEST_MYSQL_DSN is not configured")
				}
				driver = mysql.Open(dsn)
				databaseType = common.DatabaseTypeMySQL
			case "postgres":
				dsn := os.Getenv("TEST_POSTGRES_DSN")
				if dsn == "" {
					t.Skip("TEST_POSTGRES_DSN is not configured")
				}
				driver = postgres.Open(dsn)
				databaseType = common.DatabaseTypePostgreSQL
			}

			db, err := gorm.Open(driver, &gorm.Config{NamingStrategy: schema.NamingStrategy{TablePrefix: "canvas_sub_test_"}})
			require.NoError(t, err)
			connection, err := db.DB()
			require.NoError(t, err)
			connection.SetMaxOpenConns(1)
			previous, previousLogDB, previousType, previousLogType := DB, LOG_DB, common.MainDatabaseType(), common.LogDatabaseType()
			previousRedis, previousBatchUpdate := common.RedisEnabled, common.BatchUpdateEnabled
			common.RedisEnabled, common.BatchUpdateEnabled = false, false
			DB, LOG_DB = db, db
			common.SetDatabaseTypes(databaseType, databaseType)
			initCol()
			models := []any{&SubscriptionPlan{}, &UserSubscription{}, &SubscriptionPreConsumeRecord{}, &SubscriptionOrder{}, &User{}, &TopUp{}, &Log{},
				&CanvasBoard{}, &CanvasBoardMember{}, &CanvasBoardGrant{}, &CanvasGeneration{}}
			t.Cleanup(func() {
				assert.NoError(t, db.Migrator().DropTable(models...))
				assert.NoError(t, connection.Close())
				DB, LOG_DB = previous, previousLogDB
				common.RedisEnabled, common.BatchUpdateEnabled = previousRedis, previousBatchUpdate
				common.SetDatabaseTypes(previousType, previousLogType)
				initCol()
			})
			for range 2 {
				require.NoError(t, db.AutoMigrate(models...))
			}
			versionQuery := "SELECT version()"
			if backend == "sqlite" {
				versionQuery = "SELECT sqlite_version()"
			}
			var version string
			require.NoError(t, db.Raw(versionQuery).Scan(&version).Error)
			t.Logf("database version: %s", version)
			exerciseCanvasSubscriptionQuota(t)
			exerciseCanvasGenerationLedger(t)
		})
	}
}

func exerciseCanvasGenerationLedger(t *testing.T) {
	t.Helper()

	const actorID = 9881
	require.NoError(t, DB.Create(&User{Id: actorID, Username: "canvas-ledger", AffCode: "canvas-ledger", Quota: 100, Status: common.UserStatusEnabled}).Error)
	board := CanvasBoard{Id: uuid.NewString(), OwnerId: actorID, SourceProjectId: "ledger", Title: "Ledger", State: CanvasBoardActive, BillingEnabled: true}
	require.NoError(t, DB.Create(&board).Error)
	_, err := ApplyCanvasBoardAction(actorID, false, CanvasBoardAction{Action: "member.put", Id: board.Id, SubjectKind: "group", Subject: "vip", Role: CanvasRoleViewer})
	require.NoError(t, err, "a configured group can be shared with before it has members")
	resolved, err := ResolveCanvasBoardRole(DB, board, User{Id: actorID + 1, Group: "vip"})
	require.NoError(t, err)
	assert.Equal(t, CanvasRoleViewer, resolved)
	require.NoError(t, DB.Create(&CanvasBoardMember{BoardId: board.Id, SubjectKind: "group", Subject: "Team", Role: CanvasRoleEditor}).Error)
	resolved, err = ResolveCanvasBoardRole(DB, board, User{Id: actorID + 1, Group: "team"})
	require.NoError(t, err)
	assert.Empty(t, resolved)
	resolved, err = ResolveCanvasBoardRole(DB, board, User{Id: actorID + 1, Group: "Team"})
	require.NoError(t, err)
	assert.Equal(t, CanvasRoleEditor, resolved)
	rollback := errors.New("canvas fixture rollback")
	walletKey := CanvasGeneration{BoardId: board.Id, ActorId: actorID, RequestId: uuid.NewString(), Digest: "wallet"}
	require.ErrorIs(t, DB.Transaction(func(tx *gorm.DB) error {
		cached, err := ReserveCanvasWalletTx(tx, actorID, 60)
		require.NoError(t, err)
		assert.False(t, cached)
		_, err = CreateCanvasGeneration(tx, walletKey)
		require.NoError(t, err)
		return rollback
	}), rollback)
	balance, err := GetUserQuota(actorID, true)
	require.NoError(t, err)
	assert.Equal(t, 100, balance)
	_, err = CanvasGenerationByKey(DB, walletKey, false)
	require.ErrorIs(t, err, gorm.ErrRecordNotFound)
	require.ErrorIs(t, DB.Transaction(func(tx *gorm.DB) error {
		_, err := ReserveCanvasWalletTx(tx, actorID, 101)
		return err
	}), ErrCanvasWalletInsufficient)

	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		_, err := ReserveCanvasWalletTx(tx, actorID, 60)
		require.NoError(t, err)
		walletKey.Status, walletKey.Source, walletKey.Reserved = CanvasGenerationSubmitted, CanvasGenerationWalletSource, 60
		return tx.Create(&walletKey).Error
	}))
	require.ErrorIs(t, DB.Transaction(func(tx *gorm.DB) error {
		row, err := CanvasGenerationByKey(tx, walletKey, true)
		require.NoError(t, err)
		credit, err := FinalizeCanvasGenerationTx(tx, &row, CanvasGenerationReleased, 0, nil)
		require.NoError(t, err)
		assert.Equal(t, 60, credit)
		return rollback
	}), rollback)
	balance, err = GetUserQuota(actorID, true)
	require.NoError(t, err)
	assert.Equal(t, 40, balance)
	row, err := CanvasGenerationByKey(DB, walletKey, false)
	require.NoError(t, err)
	assert.Equal(t, CanvasGenerationSubmitted, row.Status)
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		row, err := CanvasGenerationByKey(tx, walletKey, true)
		require.NoError(t, err)
		credit, err := FinalizeCanvasGenerationTx(tx, &row, CanvasGenerationSettled, 40, []byte(`{"data":[]}`))
		assert.Equal(t, 20, credit)
		return err
	}))
	balance, err = GetUserQuota(actorID, true)
	require.NoError(t, err)
	assert.Equal(t, 60, balance)
	require.ErrorIs(t, DB.Transaction(func(tx *gorm.DB) error {
		row, err := CanvasGenerationByKey(tx, walletKey, true)
		require.NoError(t, err)
		_, err = FinalizeCanvasGenerationTx(tx, &row, CanvasGenerationReleased, 0, nil)
		return err
	}), ErrCanvasGenerationChanged)

	for index, usageType := range []string{SubscriptionTypeCanvas, SubscriptionTypeStandard} {
		plan := SubscriptionPlan{Id: 9882 + index, Title: usageType, UsageType: usageType, DurationUnit: SubscriptionDurationMonth, DurationValue: 1, TotalAmount: 100}
		require.NoError(t, DB.Create(&plan).Error)
		require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
			_, err := CreateUserSubscriptionFromPlanTx(tx, actorID, &plan, "fixture")
			return err
		}))
		generation := CanvasGeneration{BoardId: board.Id, ActorId: actorID, RequestId: uuid.NewString(), Digest: usageType, Source: usageType, Status: CanvasGenerationSubmitted, Reserved: 60}
		if usageType == SubscriptionTypeStandard {
			generation.Source = CanvasGenerationSubscriptionSource
		}
		require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
			subscription, err := ReserveCanvasGenerationSubscriptionTx(tx, actorID, usageType, generation.Reserved)
			require.NoError(t, err)
			generation.SubscriptionId, generation.QuotaRevision = subscription.Id, subscription.QuotaRevision
			if usageType == SubscriptionTypeCanvas {
				require.NoError(t, tx.Create(&CanvasBoardGrant{BoardId: board.Id, UserId: actorID, Limit: 100, Reserved: 60, Enabled: true, ExpiresAt: GetDBTimestampTx(tx) + 3600}).Error)
			}
			return tx.Create(&generation).Error
		}))
		require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
			row, err := CanvasGenerationByKey(tx, generation, true)
			require.NoError(t, err)
			credit, err := FinalizeCanvasGenerationTx(tx, &row, CanvasGenerationReview, 0, nil)
			assert.Zero(t, credit)
			return err
		}))
		assert.EqualValues(t, 60, getSubscriptionResetSub(t, generation.SubscriptionId).AmountUsed)
		require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
			row, err := CanvasGenerationByKey(tx, generation, true)
			require.NoError(t, err)
			_, err = FinalizeCanvasGenerationTx(tx, &row, CanvasGenerationSettled, 40, []byte(`{"data":[]}`))
			return err
		}))
		assert.EqualValues(t, 40, getSubscriptionResetSub(t, generation.SubscriptionId).AmountUsed)
		generation.RequestId, generation.Reserved, generation.Quota = uuid.NewString(), 10, 0
		require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
			_, err := ReserveCanvasGenerationSubscriptionTx(tx, actorID, usageType, generation.Reserved)
			require.NoError(t, err)
			if usageType == SubscriptionTypeCanvas {
				require.NoError(t, tx.Model(&CanvasBoardGrant{}).Where("board_id = ? AND user_id = ?", board.Id, actorID).Update("reserved", 10).Error)
			}
			return tx.Create(&generation).Error
		}))
		_, err := AdminResetUserSubscriptionsByPlan(actorID, plan.Id, false)
		require.NoError(t, err)
		require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
			_, err := ReserveCanvasGenerationSubscriptionTx(tx, actorID, usageType, 7)
			return err
		}))
		require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
			row, err := CanvasGenerationByKey(tx, generation, true)
			require.NoError(t, err)
			_, err = FinalizeCanvasGenerationTx(tx, &row, CanvasGenerationReleased, 0, nil)
			return err
		}))
		assert.EqualValues(t, 7, getSubscriptionResetSub(t, generation.SubscriptionId).AmountUsed)
		if usageType == SubscriptionTypeCanvas {
			var grant CanvasBoardGrant
			require.NoError(t, DB.Where("board_id = ? AND user_id = ?", board.Id, actorID).First(&grant).Error)
			assert.Zero(t, grant.Reserved)
			assert.EqualValues(t, 40, grant.Used)
		}
	}
}

func exerciseCanvasSubscriptionQuota(t *testing.T) {
	t.Helper()

	const userID = 9871
	const purchaserID = 9874
	for _, id := range []int{userID, purchaserID} {
		require.NoError(t, DB.Create(&User{Id: id, Username: "subscriber-" + strconv.Itoa(id), AffCode: strconv.Itoa(id)}).Error)
	}
	strict := false
	canvas := &SubscriptionPlan{Id: 9872, Title: "Canvas", UsageType: "infinite_canvas", DurationUnit: SubscriptionDurationMonth, DurationValue: 1, TotalAmount: 100, AllowWalletOverflow: &strict}
	ordinary := &SubscriptionPlan{Id: 9873, Title: "Standard", DurationUnit: SubscriptionDurationMonth, DurationValue: 1, TotalAmount: 200}
	seedSubscriptionResetPlan(t, canvas)
	seedSubscriptionResetPlan(t, ordinary)
	_, err := AdminBindSubscription(userID, canvas.Id, "fixture")
	require.NoError(t, err)
	var canvasSub, ordinarySub UserSubscription
	require.NoError(t, DB.Where("user_id = ? AND plan_id = ?", userID, canvas.Id).First(&canvasSub).Error)
	assert.Equal(t, "infinite_canvas", canvasSub.UsageType)
	require.NoError(t, PurchaseSubscriptionWithBalance(purchaserID, canvas.Id))
	var purchased UserSubscription
	require.NoError(t, DB.Where("user_id = ? AND plan_id = ?", purchaserID, canvas.Id).First(&purchased).Error)
	assert.Equal(t, "infinite_canvas", purchased.UsageType)
	hasSubscription, err := HasActiveUserSubscription(userID)
	require.NoError(t, err)
	assert.False(t, hasSubscription)
	overflow, err := UserActiveSubscriptionsAllowWalletOverflow(userID)
	require.NoError(t, err)
	assert.True(t, overflow)
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		available, err := StandardSubscriptionCanReserveTx(tx, userID, 30)
		require.NoError(t, err)
		assert.False(t, available)
		remaining, err := CanvasSubscriptionRemainingTx(tx, userID)
		assert.EqualValues(t, 100, remaining)
		return err
	}))

	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		subscription, err := CreateUserSubscriptionFromPlanTx(tx, userID, ordinary, "order")
		if err == nil {
			ordinarySub = *subscription
		}
		return err
	}))
	standardCharge, err := PreConsumeUserSubscription("ordinary-with-canvas", userID, "fixture-model", 0, 80)
	require.NoError(t, err)
	assert.Equal(t, ordinarySub.Id, standardCharge.UserSubscriptionId)
	var reservation *UserSubscription
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		var err error
		reservation, err = ReserveCanvasSubscriptionTx(tx, userID, 80)
		return err
	}))
	assert.Equal(t, canvasSub.Id, reservation.Id)
	require.ErrorIs(t, DB.Transaction(func(tx *gorm.DB) error {
		_, err := ReserveCanvasSubscriptionTx(tx, userID, 30)
		return err
	}), ErrCanvasSubscriptionInsufficient)

	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return AdjustCanvasSubscriptionTx(tx, userID, reservation.Id, reservation.QuotaRevision, -20)
	}))
	assert.EqualValues(t, 60, getSubscriptionResetSub(t, canvasSub.Id).AmountUsed)
	_, err = AdminResetUserSubscriptionsByPlan(userID, canvas.Id, false)
	require.NoError(t, err)
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		_, err := ReserveCanvasSubscriptionTx(tx, userID, 25)
		return err
	}))
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return AdjustCanvasSubscriptionTx(tx, userID, reservation.Id, reservation.QuotaRevision, -20)
	}))
	assert.EqualValues(t, 25, getSubscriptionResetSub(t, canvasSub.Id).AmountUsed)
	assert.EqualValues(t, 80, getSubscriptionResetSub(t, ordinarySub.Id).AmountUsed)
	_, err = AdminDeleteUserSubscription(canvasSub.Id)
	require.NoError(t, err)
	require.NoError(t, DB.Transaction(func(tx *gorm.DB) error {
		return AdjustCanvasSubscriptionTx(tx, userID, canvasSub.Id, reservation.QuotaRevision, -20)
	}))
	subscriptions, err := GetAllUserSubscriptions(userID)
	require.NoError(t, err)
	require.Len(t, subscriptions, 1)
	assert.Equal(t, ordinarySub.Id, subscriptions[0].Subscription.Id)
}
