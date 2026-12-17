package autostart_test

import (
	"io/fs"
	"testing"

	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/windows/registry"

	"avcs/internal/agent/autostart"
)

// testKeys returns keys of this test alone; the real Run key is never touched.
func testKeys(t *testing.T, installDir string) autostart.Run {
	t.Helper()
	base := `Software\AVCS-test-` + uuid.NewString()
	r := autostart.Run{RunKey: base + `\Run`, InstallKey: base + `\Install`}
	t.Cleanup(func() {
		for _, k := range []string{r.RunKey, r.InstallKey, base} {
			_ = registry.DeleteKey(registry.CURRENT_USER, k) // a key the test did not create is absent
		}
	})
	if installDir != "" {
		k, _, err := registry.CreateKey(registry.CURRENT_USER, r.InstallKey, registry.SET_VALUE)
		require.NoError(t, err)
		require.NoError(t, k.SetStringValue("InstallDir", installDir))
		require.NoError(t, k.Close())
	}
	return r
}

func value(t *testing.T, r autostart.Run) (string, bool) {
	t.Helper()
	k, err := registry.OpenKey(registry.CURRENT_USER, r.RunKey, registry.QUERY_VALUE)
	if err != nil {
		require.ErrorIs(t, err, fs.ErrNotExist)
		return "", false
	}
	defer func() { require.NoError(t, k.Close()) }()
	v, _, err := k.GetStringValue(autostart.ValueName)
	if err != nil {
		require.ErrorIs(t, err, fs.ErrNotExist)
		return "", false
	}
	return v, true
}

// T3.14: the Run value appears and disappears with the setting (04 §1).
func TestRunValueFollowsTheSetting(t *testing.T) {
	r := testKeys(t, `C:\Program Files\AVCS`)

	require.NoError(t, r.Apply(false), "nothing to remove is not an error")
	require.NoError(t, r.Apply(true))
	require.NoError(t, r.Apply(true))
	v, ok := value(t, r)
	require.True(t, ok)
	require.Equal(t, `"C:\Program Files\AVCS\avcs-agent.exe"`, v)

	require.NoError(t, r.Apply(false))
	_, ok = value(t, r)
	require.False(t, ok)
	require.NoError(t, r.Apply(false))
}

func TestNotInstalledAddsNothing(t *testing.T) {
	r := testKeys(t, "")
	require.NoError(t, r.Apply(true))
	_, ok := value(t, r)
	require.False(t, ok)
}

// T7.1: the choice of the installer is read once (07 §6).
func TestChoiceOfTheInstaller(t *testing.T) {
	r := testKeys(t, `C:\Program Files\AVCS`)

	choice, err := r.Choice()
	require.NoError(t, err)
	require.Nil(t, choice, "the installer has not asked for anything")

	k, err := registry.OpenKey(registry.CURRENT_USER, r.InstallKey, registry.SET_VALUE)
	require.NoError(t, err)
	require.NoError(t, k.SetDWordValue("Autostart", 0))
	require.NoError(t, k.Close())

	choice, err = r.Choice()
	require.NoError(t, err)
	require.NotNil(t, choice)
	require.False(t, *choice)

	require.NoError(t, r.ClearChoice())
	require.NoError(t, r.ClearChoice())
	choice, err = r.Choice()
	require.NoError(t, err)
	require.Nil(t, choice)
}
