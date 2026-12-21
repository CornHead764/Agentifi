package store

import (
	"context"
	"database/sql"
	"time"

	"github.com/google/uuid"
)

// OdometerFeed is the token one vehicle's odometer readings arrive with. The
// table holds the token's SHA-256 and never the token.
type OdometerFeed struct {
	SpaceID    SpaceID
	AccountID  uuid.UUID
	CreatedAt  time.Time
	LastUsedAt *time.Time
}

const odometerFeedColumns = `f.household_id, f.account_id, f.created_at, f.last_used_at`

// ReplaceOdometerFeed gives a vehicle a new token; the one before it stops
// working.
func (s *Store) ReplaceOdometerFeed(
	ctx context.Context, spaceID SpaceID, accountID uuid.UUID, tokenHash []byte,
) error {
	db, err := s.server()
	if err != nil {
		return err
	}
	_, err = db.Write().ExecContext(ctx, `
		INSERT INTO odometer_feeds (account_id, household_id, token_hash, created_at)
		VALUES (?, ?, ?, ?)
		ON CONFLICT (account_id) DO UPDATE SET household_id = excluded.household_id,
			token_hash = excluded.token_hash, created_at = excluded.created_at,
			last_used_at = NULL`,
		accountID, spaceID.UUID(), tokenHash, db.Now())
	return wrap("store: replace odometer feed", err)
}

// GetOdometerFeed is a vehicle's feed, or ErrNotFound when it has none.
func (s *Store) GetOdometerFeed(
	ctx context.Context, spaceID SpaceID, accountID uuid.UUID,
) (OdometerFeed, error) {
	db, err := s.server()
	if err != nil {
		return OdometerFeed{}, err
	}
	feed, err := scanOdometerFeed(db.Read().QueryRowContext(ctx, `
		SELECT `+odometerFeedColumns+` FROM odometer_feeds f
		WHERE f.household_id = ? AND f.account_id = ?`, spaceID.UUID(), accountID))
	return feed, wrap("store: get odometer feed", err)
}

// UseOdometerFeed finds the feed a token names and records the use. A feed of
// a deleted space is ErrNotFound.
func (s *Store) UseOdometerFeed(ctx context.Context, tokenHash []byte) (OdometerFeed, error) {
	db, err := s.server()
	if err != nil {
		return OdometerFeed{}, err
	}
	feed, err := scanOdometerFeed(db.Write().QueryRowContext(ctx, `
		UPDATE odometer_feeds AS f SET last_used_at = ?
		WHERE f.token_hash = ? AND EXISTS (
			SELECT 1 FROM households h WHERE h.id = f.household_id AND NOT h.is_deleted)
		RETURNING household_id, account_id, created_at, last_used_at`, db.Now(), tokenHash))
	return feed, wrap("store: use odometer feed", err)
}

// DeleteOdometerFeed revokes a vehicle's token. One it does not have is
// ErrNotFound.
func (s *Store) DeleteOdometerFeed(ctx context.Context, spaceID SpaceID, accountID uuid.UUID) error {
	db, err := s.server()
	if err != nil {
		return err
	}
	return sqliteExecOne(ctx, db.Write(), "store: delete odometer feed",
		`DELETE FROM odometer_feeds WHERE household_id = ? AND account_id = ?`, spaceID.UUID(), accountID)
}

func scanOdometerFeed(row scanner) (OdometerFeed, error) {
	var feed OdometerFeed
	var space uuid.UUID
	var created int64
	var used sql.Null[int64]
	if err := row.Scan(&space, &feed.AccountID, &created, &used); err != nil {
		return OdometerFeed{}, err
	}
	feed.SpaceID = SpaceIDOf(space)
	feed.CreatedAt, feed.LastUsedAt = fromUnixMillis(created), nullableTime(used)
	return feed, nil
}
