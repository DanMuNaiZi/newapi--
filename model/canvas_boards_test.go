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
