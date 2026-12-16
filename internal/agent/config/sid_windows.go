//go:build windows

package config

import (
	"fmt"

	"golang.org/x/sys/windows"
)

// currentSID is the SID of the user of the process.
func currentSID() (string, error) {
	u, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return "", fmt.Errorf("get the user of the process: %w", err)
	}
	return u.User.Sid.String(), nil
}
