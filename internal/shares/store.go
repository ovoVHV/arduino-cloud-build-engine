// Package shares stores temporary, immutable project snapshots, not build artifacts.
package shares

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

const (
	MaxCompressed = 128 << 10
	maxStored     = 128 << 20
)

var (
	ErrQuota = errors.New("daily sharing limit")
	ErrFull  = errors.New("sharing capacity reached")
)

type Store struct{ pool *pgxpool.Pool }

func New(ctx context.Context, pool *pgxpool.Pool) (*Store, error) {
	_, err := pool.Exec(ctx, `
		CREATE TABLE IF NOT EXISTS project_shares (
			id text PRIMARY KEY,
			owner_hash bytea NOT NULL,
			network_hash bytea NOT NULL,
			revoke_hash bytea NOT NULL,
			created_at timestamptz NOT NULL DEFAULT now(),
			expires_at timestamptz NOT NULL,
			payload bytea CHECK (octet_length(payload) BETWEEN 1 AND 131072),
			CHECK (expires_at - created_at IN (interval '120 hours', interval '240 hours', interval '720 hours'))
		)`)
	if err != nil {
		return nil, err
	}
	return &Store{pool: pool}, nil
}

type Snapshot struct {
	ID          string
	OwnerHash   []byte
	NetworkHash []byte
	RevokeHash  []byte
	Days        int
	Compressed  []byte
}

func (s *Store) Create(ctx context.Context, item Snapshot) (time.Time, error) {
	var expires time.Time
	err := pgx.BeginTxFunc(ctx, s.pool, pgx.TxOptions{IsoLevel: pgx.ReadCommitted}, func(tx pgx.Tx) error {
		// Serialize admissions across API replicas. The next statement sees the
		// last writer's commit. This lock does not block readers or build jobs.
		if _, err := tx.Exec(ctx, "LOCK TABLE project_shares IN SHARE ROW EXCLUSIVE MODE"); err != nil {
			return err
		}
		var owner, network, daily, active, size int64
		err := tx.QueryRow(ctx, `
			SELECT count(*) FILTER (WHERE recent AND owner_hash=$1),
			       count(*) FILTER (WHERE recent AND network_hash=$2),
			       count(*) FILTER (WHERE recent), count(payload),
			       coalesce(sum(octet_length(payload)),0)
			FROM (SELECT *, created_at > now() - interval '24 hours' AS recent FROM project_shares) AS usage`,
			item.OwnerHash, item.NetworkHash).Scan(&owner, &network, &daily, &active, &size)
		if err != nil {
			return err
		}
		if owner >= 5 || network >= 10 {
			return ErrQuota
		}
		if daily >= 300 || active >= 5000 || size+int64(len(item.Compressed)) > maxStored {
			return ErrFull
		}
		return tx.QueryRow(ctx, `
			INSERT INTO project_shares(id,owner_hash,network_hash,revoke_hash,expires_at,payload)
			VALUES ($1,$2,$3,$4,now()+$5::int * interval '24 hours',$6) RETURNING expires_at`,
			item.ID, item.OwnerHash, item.NetworkHash, item.RevokeHash, item.Days, item.Compressed).Scan(&expires)
	})
	return expires, err
}

func (s *Store) Open(ctx context.Context, id string) ([]byte, error) {
	var payload []byte
	err := s.pool.QueryRow(ctx, `SELECT payload FROM project_shares
		WHERE id=$1 AND expires_at > now() AND payload IS NOT NULL`, id).Scan(&payload)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	return payload, err
}

// Release the bytes immediately, but keep the admission record for 24 hours.
func (s *Store) Revoke(ctx context.Context, id string, revokeHash []byte) (bool, error) {
	result, err := s.pool.Exec(ctx, `UPDATE project_shares SET payload=NULL
		WHERE id=$1 AND revoke_hash=$2 AND payload IS NOT NULL AND expires_at > now()`, id, revokeHash)
	return result.RowsAffected() == 1, err
}

func (s *Store) cleanup(ctx context.Context) error {
	_, err := s.pool.Exec(ctx, `DELETE FROM project_shares WHERE expires_at <= now()
		OR (payload IS NULL AND created_at <= now() - interval '24 hours')`)
	return err
}

func (s *Store) RunCleanup(ctx context.Context) {
	ticker := time.NewTicker(15 * time.Minute)
	defer ticker.Stop()
	for {
		run, cancel := context.WithTimeout(ctx, 10*time.Second)
		if err := s.cleanup(run); err != nil && ctx.Err() == nil {
			log.Printf("share cleanup: %v", err)
		}
		cancel()
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
