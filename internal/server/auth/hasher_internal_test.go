package auth

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
)

func TestHasherHoldsASlotWhileItHashesAndGivesItBack(t *testing.T) {
	h := NewHasher(1)
	finished := make(chan error, 1)
	go func() {
		_, err := h.Hash(context.Background(), "password-1")
		finished <- err
	}()
	require.Eventually(t, func() bool { return len(h.sem) == 1 }, 5*time.Second, time.Millisecond, "the hash takes the only slot")

	// The slot is taken, so a second hash waits, and gives up when its context ends.
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	_, err := h.Hash(ctx, "password-2")
	require.ErrorIs(t, err, context.Canceled)
	_, err = h.Verify(ctx, "password-2", "$argon2id$v=19$m=65536,t=3,p=4$MDEyMzQ1Njc4OWFiY2RlZg$Ukgfk/Q4jZFlvbMljBZduuxfhYXbtcXuPmzQTi/mdpI")
	require.ErrorIs(t, err, context.Canceled)

	require.NoError(t, <-finished)
	require.Equal(t, 0, len(h.sem), "the slot is back")
}

func TestNewHasherNeedsAtLeastOneSlot(t *testing.T) {
	require.Equal(t, 1, cap(NewHasher(0).sem))
	require.Equal(t, 1, cap(NewHasher(-3).sem))
	require.Equal(t, 4, cap(NewHasher(4).sem))
}
