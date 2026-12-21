package service

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"

	"github.com/CornHead764/agentifi/backend/internal/auth"
	"github.com/CornHead764/agentifi/backend/internal/domain"
	"github.com/CornHead764/agentifi/backend/internal/provider"
	"github.com/CornHead764/agentifi/backend/internal/store"
)

// Odometer records the exact readings a vehicle's feed sends.
type Odometer struct{ base }

func NewOdometer(st *store.Store) *Odometer { return &Odometer{base: newBase(st)} }

// ImplausibleReading is a reading the car cannot have reached from its last
// exact one.
type ImplausibleReading struct {
	Reason string
	// WentBack is a reading below the last; otherwise it is too far above.
	WentBack bool
}

func (e *ImplausibleReading) Error() string { return e.Reason }

func checkPlausible(account store.Account, miles int, on domain.Date) error {
	last := account.VehicleMileage
	if miles < last {
		return &ImplausibleReading{WentBack: true, Reason: fmt.Sprintf(
			"%d miles is below the last exact reading of %d", miles, last)}
	}
	highest, known := domain.HighestPlausibleReading(last, account.MileageAsOf, on)
	if known && miles > highest {
		return &ImplausibleReading{Reason: fmt.Sprintf(
			"%d miles is %d more than the last exact reading of %d on %s, and a car is not driven more than %d miles a day",
			miles, miles-last, last, account.MileageAsOf, domain.MaxMilesPerDay)}
	}
	return nil
}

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
			if err := checkPlausible(account, miles, on); err != nil {
				return err
			}
			if miles == account.VehicleMileage && account.MileageAsOf == on {
				return nil
			}
		}
		return tx.SetVehicleMileage(ctx, spaceID, accountID, miles, on)
	})
}
