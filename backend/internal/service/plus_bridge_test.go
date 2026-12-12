//go:build unit

package service

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
)

type activeUserIndexStubCache struct {
	stubConcurrencyCacheForTest
	activeUserIDs []int64
	activeUserErr error
	activeCalls   int
}

func (c *activeUserIndexStubCache) GetActiveUserIDs(_ context.Context) ([]int64, error) {
	c.activeCalls++
	if c.activeUserErr != nil {
		return nil, c.activeUserErr
	}
	return c.activeUserIDs, nil
}

var _ ActiveUserIndexCache = (*activeUserIndexStubCache)(nil)

func TestPlusBridge_NilAndEmptySafety(t *testing.T) {
	ctx := context.Background()

	require.Nil(t, PlusActiveUserIDs(ctx, nil))
	require.Empty(t, PlusAccountsLoadBatch(ctx, nil, []AccountWithConcurrency{{ID: 1, MaxConcurrency: 5}}))
	require.Empty(t, PlusAPIKeyConcurrencyBatch(ctx, nil, []int64{1}))
	require.Empty(t, PlusUsersLoadBatch(ctx, nil, []UserWithConcurrency{{ID: 1, MaxConcurrency: 5}}))

	opsNoConc := &OpsService{}
	require.Nil(t, PlusActiveUserIDs(ctx, opsNoConc))
	require.Empty(t, PlusAccountsLoadBatch(ctx, opsNoConc, []AccountWithConcurrency{{ID: 1, MaxConcurrency: 5}}))
	require.Empty(t, PlusAPIKeyConcurrencyBatch(ctx, opsNoConc, []int64{1}))
	require.Empty(t, PlusUsersLoadBatch(ctx, opsNoConc, []UserWithConcurrency{{ID: 1, MaxConcurrency: 5}}))

	var nilConc *ConcurrencyService
	ids, err := nilConc.GetActiveUserIDs(ctx)
	require.NoError(t, err)
	require.Nil(t, ids)

	concNilCache := NewConcurrencyService(nil)
	ids, err = concNilCache.GetActiveUserIDs(ctx)
	require.NoError(t, err)
	require.Nil(t, ids)

	opsWithCache := &OpsService{concurrencyService: NewConcurrencyService(&activeUserIndexStubCache{activeUserIDs: []int64{10}})}
	require.Empty(t, PlusAccountsLoadBatch(ctx, opsWithCache, nil))
	require.Empty(t, PlusAPIKeyConcurrencyBatch(ctx, opsWithCache, nil))
	require.Empty(t, PlusUsersLoadBatch(ctx, opsWithCache, nil))
}

func TestPlusActiveUserIDs_UnsupportedAndErrorFailOpen(t *testing.T) {
	ctx := context.Background()

	// Cache without ActiveUserIndexCache returns nil, nil cleanly.
	opsUnsupported := &OpsService{concurrencyService: NewConcurrencyService(&stubConcurrencyCacheForTest{})}
	require.Nil(t, PlusActiveUserIDs(ctx, opsUnsupported))

	// Cache error fails open cleanly.
	errCache := &activeUserIndexStubCache{activeUserErr: errors.New("redis unavailable")}
	opsErr := &OpsService{concurrencyService: NewConcurrencyService(errCache)}
	require.Nil(t, PlusActiveUserIDs(ctx, opsErr))
	require.Equal(t, 1, errCache.activeCalls)
}

func TestPlusBridge_ActiveUsersAndLoads(t *testing.T) {
	ctx := context.Background()
	cache := &activeUserIndexStubCache{
		activeUserIDs: []int64{101, 202},
		stubConcurrencyCacheForTest: stubConcurrencyCacheForTest{
			loadBatch: map[int64]*AccountLoadInfo{
				11: {AccountID: 11, CurrentConcurrency: 3, WaitingCount: 1, LoadRate: 40},
			},
			apiKeyConcurrency: map[int64]int{
				501: 2,
			},
			usersLoadBatch: map[int64]*UserLoadInfo{
				101: {UserID: 101, CurrentConcurrency: 4, WaitingCount: 1, LoadRate: 62},
			},
		},
	}
	ops := &OpsService{concurrencyService: NewConcurrencyService(cache)}

	require.Equal(t, []int64{101, 202}, PlusActiveUserIDs(ctx, ops))

	accLoads := PlusAccountsLoadBatch(ctx, ops, []AccountWithConcurrency{{ID: 11, MaxConcurrency: 10}})
	require.Len(t, accLoads, 1)
	require.Equal(t, 3, accLoads[11].CurrentConcurrency)
	require.Equal(t, 1, accLoads[11].WaitingCount)

	keyConc := PlusAPIKeyConcurrencyBatch(ctx, ops, []int64{501, 502})
	require.Equal(t, 2, keyConc[501])
	require.Equal(t, 0, keyConc[502])

	userLoads := PlusUsersLoadBatch(ctx, ops, []UserWithConcurrency{{ID: 101, MaxConcurrency: 8}})
	require.Len(t, userLoads, 1)
	require.Equal(t, 4, userLoads[101].CurrentConcurrency)
	require.Equal(t, 1, userLoads[101].WaitingCount)

	// Error paths fail open to empty maps (use fresh account ID so 200ms load cache is bypassed).
	cache.loadBatchErr = errors.New("redis timeout")
	cache.apiKeyConcurrencyErr = errors.New("redis timeout")
	cache.usersLoadErr = errors.New("redis timeout")
	require.Empty(t, PlusAccountsLoadBatch(ctx, ops, []AccountWithConcurrency{{ID: 12, MaxConcurrency: 10}}))
	require.Equal(t, map[int64]int{501: 0}, PlusAPIKeyConcurrencyBatch(ctx, ops, []int64{501}))
	require.Empty(t, PlusUsersLoadBatch(ctx, ops, []UserWithConcurrency{{ID: 101, MaxConcurrency: 8}}))
}
