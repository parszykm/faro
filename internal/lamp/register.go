package lamp

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
)

const (
	// MinRegisterCount and MaxRegisterCount bound how many lamps Register can
	// create in a single operator batch.
	MinRegisterCount = 1
	MaxRegisterCount = 100

	maxCodeAttempts = 5
)

// Operator registration errors.
var (
	ErrInvalidCount  = errors.New("lamp: count must be between 1 and 100")
	ErrCodeCollision = errors.New("lamp: failed to allocate unique pairing code")
)

// Beginner is satisfied by *pgx.Conn (and *pgxpool.Pool) connected as
// app_migrator for operator CLI lamp registration.
type Beginner interface {
	Begin(ctx context.Context) (pgx.Tx, error)
}

// RegisteredLamp holds the one-time credentials of a newly registered unpaired
// lamp. Callers must print DeviceSecret once and never log it.
type RegisteredLamp struct {
	ID           uuid.UUID
	PairingCode  string // canonical 8-character Crockford base32 code
	DeviceSecret string // raw base64url secret, shown once
}

// Register creates count unpaired lamps in a single transaction via
// app_sys.register_lamp. Either every lamp in the batch is committed or none
// are. conn must be connected as app_migrator (app_user lacks EXECUTE).
func Register(ctx context.Context, conn Beginner, count int) ([]RegisteredLamp, error) {
	return registerWithGenerators(ctx, conn, count, GeneratePairingCode, GenerateDeviceSecret)
}

func registerWithGenerators(
	ctx context.Context,
	conn Beginner,
	count int,
	genCode func() (string, error),
	genSecret func() (string, []byte, error),
) ([]RegisteredLamp, error) {
	if count < MinRegisterCount || count > MaxRegisterCount {
		return nil, ErrInvalidCount
	}

	tx, err := conn.Begin(ctx)
	if err != nil {
		return nil, fmt.Errorf("lamp: begin register transaction: %w", err)
	}
	defer tx.Rollback(context.Background())

	lamps := make([]RegisteredLamp, 0, count)
	for range count {
		id := uuid.New()
		rawSecret, secretHash, err := genSecret()
		if err != nil {
			return nil, err
		}

		var (
			code     string
			inserted bool
		)
		for range maxCodeAttempts {
			code, err = genCode()
			if err != nil {
				return nil, err
			}
			if err := tx.QueryRow(ctx,
				"SELECT app_sys.register_lamp($1, $2, $3)",
				id, code, secretHash,
			).Scan(&inserted); err != nil {
				return nil, fmt.Errorf("lamp: register: %w", err)
			}
			if inserted {
				break
			}
		}
		if !inserted {
			return nil, ErrCodeCollision
		}

		lamps = append(lamps, RegisteredLamp{
			ID:           id,
			PairingCode:  code,
			DeviceSecret: rawSecret,
		})
	}

	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("lamp: commit register transaction: %w", err)
	}
	return lamps, nil
}
