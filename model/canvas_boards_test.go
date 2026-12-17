package model

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCanvasBoardRolePrecedence(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		owner, actor          int
		personal, group, want string
	}{
		{"owner", 1, 1, "", "viewer", "owner"},
		{"missing", 1, 2, "", "", ""},
		{"group", 1, 2, "", "editor", "editor"},
		{"personal narrows group", 1, 2, "viewer", "manager", "viewer"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, CanvasEffectiveRole(tc.owner, tc.actor, tc.personal, tc.group))
		})
	}
	require.False(t, CanvasCanEdit("viewer"))
	require.True(t, CanvasCanEdit("editor"))
	require.True(t, CanvasCanManage("manager"))
}

// TestCanvasBoardSessionApproval verifies the board-scoped session approval
// helpers used by Begin() to skip per-request confirmation round-trips.
func TestCanvasBoardSessionApproval(t *testing.T) {
	const (
		board   = "board-id-1"
		actor   = 7
		src     = "wallet"
		session = "session-hash-abc"
		now     = int64(1000)
		ttl     = int64(28800)
		quota   = int64(500)
	)

	// Before any upsert the slot is empty: not approved.
	require.False(t, CanvasBoardSessionApprovedTx(nil, board, actor, src, session, quota, now))

	// Invalid inputs must not panic and must return false.
	require.False(t, CanvasBoardSessionApprovedTx(nil, "", actor, src, session, quota, now))
	require.False(t, CanvasBoardSessionApprovedTx(nil, board, 0, src, session, quota, now))
	require.False(t, CanvasBoardSessionApprovedTx(nil, board, actor, "", session, quota, now))
	require.False(t, CanvasBoardSessionApprovedTx(nil, board, actor, src, "", quota, now))
	require.False(t, CanvasBoardSessionApprovedTx(nil, board, actor, src, session, 0, now))

	// UpsertCanvasBoardSessionApprovalTx with nil tx is a silent no-op.
	require.NoError(t, UpsertCanvasBoardSessionApprovalTx(nil, board, actor, src, session, quota, now+ttl))

	// After no-op upsert the check still returns false.
	require.False(t, CanvasBoardSessionApprovedTx(nil, board, actor, src, session, quota, now))

	// Approval checks against nil tx always return false regardless of args.
	require.False(t, CanvasBoardSessionApprovedTx(nil, board, actor, src, session, 1, now+ttl+1))
}
