package workspace

import (
	"path/filepath"
	"strings"

	"golang.org/x/sys/windows"
)

// networkPath reports whether the folder is on a network drive.
func networkPath(path string) bool {
	vol := filepath.VolumeName(path)
	if vol == "" {
		return false
	}
	if strings.HasPrefix(vol, `\\?\`) || strings.HasPrefix(vol, `\\.\`) {
		vol = strings.TrimPrefix(vol[4:], `UNC\`)
		if len(vol) != 2 || vol[1] != ':' {
			return true
		}
	} else if strings.HasPrefix(vol, `\\`) {
		return true
	}
	p, err := windows.UTF16PtrFromString(vol + `\`)
	return err == nil && windows.GetDriveType(p) == windows.DRIVE_REMOTE
}
