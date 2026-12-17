package controller

import (
	"context"
	"errors"
	"testing"
	"testing/synctest"
	"time"

	"github.com/orka-agents/orka/internal/store"
	"github.com/stretchr/testify/require"
)

func TestControllerEpochManagerBoundsMutationRetries(t *testing.T) {
	for _, scenario := range []string{"active mutation", "ordinary conflict"} {
		t.Run(scenario, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				conflict := store.ErrConflict
				if scenario == "active mutation" {
					conflict = errors.Join(conflict, store.ErrControllerEpochMutationContention)
				}
				authority := &crashRecoveryUnavailableEpochStore{
					ControllerEpochStore: newRetainedIntentEpochStore(epochConflictLeavesPredecessor),
					casError:             conflict,
				}
				probe := &crashRecoveryEpochStore{ControllerEpochStore: authority}
				manager := NewControllerEpochManager(probe, controllerEpochTestTakeoverHolder)
				ctx, cancel := context.WithCancel(t.Context())
				defer cancel()
				timer := time.AfterFunc(6*time.Second, cancel)
				defer timer.Stop()
				start := time.Now()
				require.ErrorIs(t, manager.Start(ctx), context.Canceled)
				require.Equal(t, 6*time.Second, time.Since(start))
				require.Greater(t, len(probe.attemptedAt), 33)
				for i := 1; i < len(probe.attemptedAt); i++ {
					want := time.Duration(i) * 10 * time.Millisecond
					if scenario == "active mutation" && i <= 32 {
						want = min(want, 40*time.Millisecond)
					}
					require.Equal(t, want, probe.attemptedAt[i].Sub(probe.attemptedAt[i-1]), "retry %d", i)
					require.Equal(t, probe.changes[0], probe.changes[i])
				}
			})
		})
	}
}
