package service

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/CornHead764/agentifi/backend/internal/auth"
	"github.com/CornHead764/agentifi/backend/internal/domain"
	"github.com/CornHead764/agentifi/backend/internal/provider"
	"github.com/CornHead764/agentifi/backend/internal/store"
)

// Odometer records the exact readings a vehicle's feed sends.
type Odometer struct{ base }

func NewOdometer(st *store.Store) *Odometer { return &Odometer{base: newBase(st)} }

// ErrOdometerWentBack is a reading below the one already recorded.
var ErrOdometerWentBack = errors.New("the odometer already reads higher than that")

// ErrNotAVehicle is a feed whose account was deleted or is no longer a car.
var ErrNotAVehicle = errors.New("that account is not a vehicle")

// IssueToken gives a vehicle a new feed token and returns it, the only time it
// exists outside the caller's hands. The vehicle's last token stops working.
func (o *Odometer) IssueToken(
	ctx context.Context, spaceID store.SpaceID, account store.Account,
) (string, error) {
	if account.IsDeleted || account.Type != provider.AssetTypeVehicle {
		return "", ErrNotAVehicle
	}
	token, err := auth.RandomToken(32)
	if err != nil {
		return "", err
	}
	return token, o.store.ReplaceOdometerFeed(ctx, spaceID, account.ID, auth.HashToken(token))
}

// Record takes a reading seen on a day. The same reading again moves only its
// date, since the car is known to stand at it still. The valuation keeps its
// monthly schedule: a feed reports far more often than a price is worth
// looking up.
func (o *Odometer) Record(
	ctx context.Context, spaceID store.SpaceID, accountID uuid.UUID, miles int, on domain.Date,
) error {
	return o.inTx(ctx, spaceID, func(tx *store.Store) error {
		account, err := tx.GetAccount(ctx, spaceID, accountID)
		if errors.Is(err, store.ErrNotFound) {
			return ErrNotAVehicle
		}
		if err != nil {
			return err
		}
		if account.IsDeleted || account.Type != provider.AssetTypeVehicle {
			return ErrNotAVehicle
		}
		if account.HasVehicleMileage {
			if miles < account.VehicleMileage {
				return ErrOdometerWentBack
			}
			if miles == account.VehicleMileage && account.MileageAsOf == on {
				return nil
			}
		}
		return tx.SetVehicleMileage(ctx, spaceID, accountID, miles, on)
	})
}
