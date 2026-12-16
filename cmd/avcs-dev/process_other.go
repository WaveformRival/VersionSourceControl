//go:build !windows

package main

import (
	"context"
	"errors"
)

var errNoAgent = errors.New("the agent runs on Windows only")

func workingSet(int) (uint64, error) { return 0, errNoAgent }

func waitGone(context.Context, int) error { return errNoAgent }
