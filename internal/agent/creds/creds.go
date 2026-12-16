// Package creds keeps the tokens of the servers: in Windows Credential
// Manager, or in memory for the tests (docs/plan/04-agent.md §2).
package creds

import (
	"errors"
	"sync"
)

// ErrNotFound means that there is no credential for the server.
var ErrNotFound = errors.New("credential not found")

// Credential is the login and the token of one server.
type Credential struct {
	Login string
	Token string
}

// Store keeps credentials by the normalized URL of the server.
type Store interface {
	Get(serverURL string) (Credential, error)
	Set(serverURL string, c Credential) error
	// Delete removes the credential; a missing one is not an error.
	Delete(serverURL string) error
}

// Target is the name of the credential of a server in Credential Manager.
func Target(serverURL string) string { return "AVCS/" + serverURL }

// Memory is the store of the tests (AVCS_CREDS=memory).
type Memory struct {
	mu sync.Mutex
	m  map[string]Credential
}

// NewMemory returns an empty in-memory store.
func NewMemory() *Memory { return &Memory{m: map[string]Credential{}} }

// Get implements Store.
func (s *Memory) Get(serverURL string) (Credential, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	c, ok := s.m[serverURL]
	if !ok {
		return Credential{}, ErrNotFound
	}
	return c, nil
}

// Set implements Store.
func (s *Memory) Set(serverURL string, c Credential) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.m[serverURL] = c
	return nil
}

// Delete implements Store.
func (s *Memory) Delete(serverURL string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.m, serverURL)
	return nil
}
