//go:build windows

package workspace

import "golang.org/x/sys/windows"

// hide sets the Hidden attribute, keeping the others.
func hide(path string) error {
	return changeAttr(path, func(a uint32) uint32 { return a | windows.FILE_ATTRIBUTE_HIDDEN })
}

// makeWritable removes the ReadOnly attribute, keeping the others.
func makeWritable(path string) error {
	return changeAttr(path, func(a uint32) uint32 { return a &^ windows.FILE_ATTRIBUTE_READONLY })
}

func changeAttr(path string, change func(uint32) uint32) error {
	p, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	a, err := windows.GetFileAttributes(p)
	if err != nil {
		return err
	}
	if n := change(a); n != a {
		return windows.SetFileAttributes(p, n)
	}
	return nil
}
