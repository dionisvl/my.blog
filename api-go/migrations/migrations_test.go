package migrations_test

import (
	"context"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"api-go/internal/repository/testhelper"
	"api-go/migrations"
)

// Two API instances starting together apply each migration once; a later start applies nothing.
func TestUpIsSerializedAndRepeatable(t *testing.T) {
	ctx := context.Background()
	db := testhelper.NewBareTestDB(t).SQLDB()

	var wg sync.WaitGroup
	applied := make([]int, 2)
	errs := make([]error, 2)
	for i := range applied {
		wg.Go(func() { applied[i], errs[i] = migrations.Up(ctx, db) })
	}
	wg.Wait()
	require.NoError(t, errs[0])
	require.NoError(t, errs[1])
	assert.Equal(t, 2, applied[0]+applied[1], "each migration runs exactly once")

	again, err := migrations.Up(ctx, db)
	require.NoError(t, err)
	assert.Zero(t, again)
}
