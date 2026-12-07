package domain

import (
	"testing"

	"github.com/stretchr/testify/require"
)

func TestOrderStateMachineTransitions(t *testing.T) {
	require.True(t, CanTransition(StatusNotStarted, StatusExecuting))
	require.True(t, CanTransition(StatusExecuting, StatusPending))
	require.True(t, CanTransition(StatusExecuting, StatusSuccess))
	require.True(t, CanTransition(StatusExecuting, StatusFailed))
	require.True(t, CanTransition(StatusPending, StatusExecuting))
	require.True(t, CanTransition(StatusPending, StatusSuccess))
	require.True(t, CanTransition(StatusPending, StatusFailed))

	// Terminal states cannot transition out.
	require.True(t, StatusSuccess.Terminal())
	require.True(t, StatusFailed.Terminal())
	require.False(t, CanTransition(StatusSuccess, StatusFailed))
	require.False(t, CanTransition(StatusSuccess, StatusPending))
	require.False(t, CanTransition(StatusFailed, StatusExecuting))
	require.False(t, CanTransition(StatusFailed, StatusSuccess))

	// Skipping execution is disallowed.
	require.False(t, CanTransition(StatusNotStarted, StatusSuccess))

	err := ValidateTransition(StatusSuccess, StatusFailed)
	require.ErrorIs(t, err, ErrInvalidTransition)
}
