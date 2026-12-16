//go:build windows

package creds

import (
	"errors"
	"fmt"

	"github.com/danieljoos/wincred"
)

// New returns the in-memory store when memory is set, else Credential Manager.
func New(memory bool) Store {
	if memory {
		return NewMemory()
	}
	return windowsStore{}
}

// windowsStore keeps tokens as generic credentials of the user (04 §2):
// target AVCS/<server_url>, user name = login, blob = token, persisted for the machine.
type windowsStore struct{}

func (windowsStore) Get(serverURL string) (Credential, error) {
	c, err := wincred.GetGenericCredential(Target(serverURL))
	if err != nil {
		if errors.Is(err, wincred.ErrElementNotFound) {
			return Credential{}, ErrNotFound
		}
		return Credential{}, fmt.Errorf("read the credential of %s: %w", serverURL, err)
	}
	return Credential{Login: c.UserName, Token: string(c.CredentialBlob)}, nil
}

func (windowsStore) Set(serverURL string, c Credential) error {
	g := wincred.NewGenericCredential(Target(serverURL))
	g.UserName = c.Login
	g.CredentialBlob = []byte(c.Token)
	g.Persist = wincred.PersistLocalMachine
	if err := g.Write(); err != nil {
		return fmt.Errorf("write the credential of %s: %w", serverURL, err)
	}
	return nil
}

func (windowsStore) Delete(serverURL string) error {
	g, err := wincred.GetGenericCredential(Target(serverURL))
	if err != nil {
		if errors.Is(err, wincred.ErrElementNotFound) {
			return nil
		}
		return fmt.Errorf("find the credential of %s: %w", serverURL, err)
	}
	if err := g.Delete(); err != nil && !errors.Is(err, wincred.ErrElementNotFound) {
		return fmt.Errorf("delete the credential of %s: %w", serverURL, err)
	}
	return nil
}
