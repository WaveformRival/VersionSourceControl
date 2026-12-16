//go:build !windows

package services

import "errors"

var errOnlyWindows = errors.New("поддерживается только Windows")

func selectInExplorer(string) error { return errOnlyWindows }

func shellOpen(string) error { return errOnlyWindows }

func moveNew(string, string) error { return errOnlyWindows }
