package app

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"avcs/internal/agent/store"
	"avcs/internal/clock"
)

type choice struct {
	value   *bool
	err     error
	cleared int
}

func (c *choice) Choice() (*bool, error) { return c.value, c.err }

func (c *choice) ClearChoice() error {
	c.cleared++
	c.value = nil
	return nil
}

// T7.1: the check box of the installer becomes the setting, once (07 §6).
func TestChoiceOfTheInstallerBecomesTheSetting(t *testing.T) {
	ctx := context.Background()
	st, err := store.Open(ctx, filepath.Join(t.TempDir(), "agent.db"), clock.Real{})
	require.NoError(t, err)
	t.Cleanup(func() { require.NoError(t, st.Close()) })
	have, err := st.Settings(ctx)
	require.NoError(t, err)
	require.True(t, have.Autostart, "the default")

	off := false
	from := &choice{value: &off}
	got, err := takeChoice(ctx, st, from, have)
	require.NoError(t, err)
	require.False(t, got.Autostart)
	stored, err := st.Settings(ctx)
	require.NoError(t, err)
	require.False(t, stored.Autostart)
	require.Equal(t, 1, from.cleared)

	got, err = takeChoice(ctx, st, from, stored)
	require.NoError(t, err)
	require.False(t, got.Autostart, "nothing asked: nothing changes")
	require.Equal(t, 1, from.cleared)

	got, err = takeChoice(ctx, st, &choice{err: errors.New("no access")}, stored)
	require.Error(t, err)
	require.Equal(t, stored, got)
}
