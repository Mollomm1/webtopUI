package store

import (
	"context"
	"time"

	"github.com/jackc/pgx/v5"
)

// SetTOTP stores (or with nil clears) a user's sealed TOTP secret.
func (s *Store) SetTOTP(ctx context.Context, userID string, secretEnc []byte) error {
	ct, err := s.pool.Exec(ctx, `update users set totp_secret_enc=$2, totp_last_step=0, updated_at=now() where id=$1`,
		userID, secretEnc)
	if err != nil {
		return mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// UseTOTPStep records the time step of an accepted code unless a later or
// equal step was already used (atomic replay protection).
func (s *Store) UseTOTPStep(ctx context.Context, userID string, step int64) (bool, error) {
	ct, err := s.pool.Exec(ctx, `update users set totp_last_step=$2 where id=$1 and totp_last_step < $2`, userID, step)
	if err != nil {
		return false, mapErr(err)
	}
	return ct.RowsAffected() == 1, nil
}

// WebAuthnCredential is one registered security key or passkey.
type WebAuthnCredential struct {
	ID           string
	UserID       string
	Name         string
	CredentialID []byte
	Credential   []byte // webauthn.Credential as JSON
	CreatedAt    time.Time
	LastUsedAt   *time.Time
}

func (s *Store) ListWebAuthn(ctx context.Context, userID string) ([]*WebAuthnCredential, error) {
	rows, err := s.pool.Query(ctx, `select id, user_id, name, credential_id, credential, created_at, last_used_at
		from webauthn_credentials where user_id=$1 order by created_at`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []*WebAuthnCredential{}
	for rows.Next() {
		var c WebAuthnCredential
		if err := rows.Scan(&c.ID, &c.UserID, &c.Name, &c.CredentialID, &c.Credential, &c.CreatedAt, &c.LastUsedAt); err != nil {
			return nil, err
		}
		out = append(out, &c)
	}
	return out, rows.Err()
}

func (s *Store) AddWebAuthn(ctx context.Context, c *WebAuthnCredential) error {
	return mapErr(s.pool.QueryRow(ctx, `insert into webauthn_credentials (user_id, name, credential_id, credential)
		values ($1,$2,$3,$4) returning id, created_at`, c.UserID, c.Name, c.CredentialID, c.Credential).Scan(&c.ID, &c.CreatedAt))
}

// UpdateWebAuthn stores the credential after a login (sign counter, flags).
func (s *Store) UpdateWebAuthn(ctx context.Context, userID string, credentialID, credential []byte) error {
	_, err := s.pool.Exec(ctx, `update webauthn_credentials set credential=$3, last_used_at=now()
		where user_id=$1 and credential_id=$2`, userID, credentialID, credential)
	return err
}

func (s *Store) DeleteWebAuthn(ctx context.Context, userID, id string) error {
	ct, err := s.pool.Exec(ctx, `delete from webauthn_credentials where user_id=$1 and id=$2`, userID, id)
	if err != nil {
		return mapErr(err)
	}
	if ct.RowsAffected() == 0 {
		return ErrNotFound
	}
	return nil
}

// ReplaceRecoveryCodes stores the hashes of a new set of recovery codes.
func (s *Store) ReplaceRecoveryCodes(ctx context.Context, userID string, hashes [][]byte) error {
	return s.tx(ctx, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, `delete from recovery_codes where user_id=$1`, userID); err != nil {
			return err
		}
		for _, h := range hashes {
			if _, err := tx.Exec(ctx, `insert into recovery_codes (user_id, code_hash) values ($1,$2)`, userID, h); err != nil {
				return err
			}
		}
		return nil
	})
}

// UseRecoveryCode consumes a recovery code; it reports whether it existed.
func (s *Store) UseRecoveryCode(ctx context.Context, userID string, hash []byte) (bool, error) {
	ct, err := s.pool.Exec(ctx, `delete from recovery_codes where user_id=$1 and code_hash=$2`, userID, hash)
	if err != nil {
		return false, err
	}
	return ct.RowsAffected() == 1, nil
}

// ResetMFA removes every second factor of a user.
func (s *Store) ResetMFA(ctx context.Context, userID string) error {
	return mapErr(s.tx(ctx, func(tx pgx.Tx) error {
		ct, err := tx.Exec(ctx, `update users set totp_secret_enc=null, totp_last_step=0, updated_at=now() where id=$1`, userID)
		if err != nil {
			return err
		}
		if ct.RowsAffected() == 0 {
			return ErrNotFound
		}
		if _, err := tx.Exec(ctx, `delete from webauthn_credentials where user_id=$1`, userID); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `delete from recovery_codes where user_id=$1`, userID)
		return err
	}))
}
