//go:build windows && integration

package workspace_test

import (
	"database/sql"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/internal/agent/workspace"
)

// setServerURL rewrites the address of the server in state.db.
func setServerURL(t *testing.T, root, url string) {
	t.Helper()
	db, err := sql.Open("sqlite", workspace.StatePath(root))
	require.NoError(t, err)
	_, err = db.ExecContext(t.Context(), `UPDATE meta SET value = ? WHERE key = 'server_url'`, url)
	require.NoError(t, err)
	require.NoError(t, db.Close())
}
