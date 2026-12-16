//go:build !windows

package creds

// New returns the in-memory store: Credential Manager exists on Windows only.
func New(bool) Store { return NewMemory() }
