//go:build !windows

package config

import "errors"

// currentSID has no meaning outside Windows: the agent runs there only.
func currentSID() (string, error) {
	return "", errors.New("the agent runs on Windows only")
}
