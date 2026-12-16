package workspace

import (
	"errors"

	"golang.org/x/sys/windows"
)

// replaceFile moves tmp over dst atomically (04 §6.2 step 3.5).
func replaceFile(tmp, dst string) error {
	from, err := windows.UTF16PtrFromString(tmp)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(dst)
	if err != nil {
		return err
	}
	return windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
}

// inUse reports whether another program holds the file (04 §6.2 step 3.6).
func inUse(err error) bool {
	return errors.Is(err, windows.ERROR_SHARING_VIOLATION) || errors.Is(err, windows.ERROR_ACCESS_DENIED) ||
		errors.Is(err, windows.ERROR_LOCK_VIOLATION)
}

// setReadOnly sets or removes the ReadOnly attribute, keeping the others.
func setReadOnly(path string, on bool) error {
	return changeAttr(path, func(a uint32) uint32 {
		if on {
			return a | windows.FILE_ATTRIBUTE_READONLY
		}
		return a &^ windows.FILE_ATTRIBUTE_READONLY
	})
}
