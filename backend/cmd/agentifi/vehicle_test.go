package main

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/CornHead764/agentifi/backend/internal/auth"
	"github.com/CornHead764/agentifi/backend/internal/domain"
	"github.com/CornHead764/agentifi/backend/internal/store"
)

func TestVehicleCommandSetsARateAndIssuesAToken(t *testing.T) {
	ctx := t.Context()
	db, err := store.OpenSQLite(ctx, t.TempDir(), time.Now)
	require.NoError(t, err)
	defer db.Close()
	_, err = db.Migrate(ctx)
	require.NoError(t, err)
	space := store.Space{ID: store.NewSpaceID(), Name: "Test", PrimaryCurrency: "USD"}
	require.NoError(t, db.CreateSpace(ctx, &space))
	valuedAt := time.Date(2026, time.May, 1, 0, 0, 0, 0, time.UTC)
	car := store.Account{
		SpaceID: space.ID, Name: "Car 1", Kind: domain.KindAsset, Type: "vehicle", Currency: "USD",
		VehicleMileage: 30000, HasVehicleMileage: true,
		MileageAsOf: domain.NewDate(2026, time.March, 1), ValuedAt: &valuedAt,
	}
	require.NoError(t, db.CreateAccount(ctx, space.ID, &car))

	var out bytes.Buffer
	require.NoError(t, setMilesPerYear(ctx, db, "car 1", 14600, &out))
	stored, err := db.GetAccount(ctx, space.ID, car.ID)
	require.NoError(t, err)
	require.Equal(t, 14600, stored.MilesPerYear)
	require.Nil(t, stored.ValuedAt)

	out.Reset()
	require.NoError(t, listVehicles(ctx, db, domain.NewDate(2026, time.June, 9), &out))
	require.Contains(t, out.String(), "34000 (estimated)")

	out.Reset()
	require.NoError(t, issueFeedToken(ctx, db, car.ID.String(), &out))
	feed, err := db.UseOdometerFeed(ctx, auth.HashToken(strings.TrimSpace(out.String())))
	require.NoError(t, err)
	require.Equal(t, car.ID, feed.AccountID)

	require.Error(t, issueFeedToken(ctx, db, "Car 2", &out))
}
