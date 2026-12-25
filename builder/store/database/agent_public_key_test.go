package database_test

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/testutil"
)

func newMockDatabase(t *testing.T) (*database.DB, sqlmock.Sqlmock) {
	t.Helper()
	core, mock := testutil.NewMockBunDB(t, sqlmock.QueryMatcherRegexp)
	return &database.DB{Operator: database.Operator{Core: core}, BunDB: core}, mock
}

func testEd25519JWK(t *testing.T, seed byte) (json.RawMessage, database.AgentPublicKeyJWK, string) {
	t.Helper()
	seedBytes := make([]byte, ed25519.SeedSize)
	for i := range seedBytes {
		seedBytes[i] = seed + byte(i)
	}
	priv := ed25519.NewKeyFromSeed(seedBytes)
	pub := priv.Public().(ed25519.PublicKey)
	x := base64.RawURLEncoding.EncodeToString(pub)
	raw := json.RawMessage(fmt.Sprintf(`{"kty":"OKP","crv":"Ed25519","x":%q}`, x))
	jwk, fp, err := database.ParseAndNormalizeEd25519JWK(raw)
	require.NoError(t, err)
	return raw, jwk, fp
}

func TestParseAndNormalizeEd25519JWK(t *testing.T) {
	raw, jwk, fp := testEd25519JWK(t, 1)
	require.Equal(t, "OKP", jwk.Kty)
	require.Equal(t, "Ed25519", jwk.Crv)
	require.NotEmpty(t, jwk.X)
	require.NotEmpty(t, fp)

	// Re-parsing produces the exact same thumbprint.
	jwk2, fp2, err := database.ParseAndNormalizeEd25519JWK(raw)
	require.NoError(t, err)
	require.Equal(t, jwk, jwk2)
	require.Equal(t, fp, fp2)

	t.Run("rejects private key field d", func(t *testing.T) {
		withPriv := json.RawMessage(fmt.Sprintf(`{"kty":"OKP","crv":"Ed25519","x":%q,"d":"secret-private-key"}`, jwk.X))
		_, _, err := database.ParseAndNormalizeEd25519JWK(withPriv)
		require.ErrorIs(t, err, database.ErrAgentAuthInvalidInput)
		require.ErrorContains(t, err, `field "d"`)
	})

	t.Run("rejects oversized public_key JWK payload", func(t *testing.T) {
		oversized := json.RawMessage(`{"kty":"OKP","crv":"Ed25519","x":"` + jwk.X + `","pad":"` + string(make([]byte, 4096)) + `"}`)
		_, _, err := database.ParseAndNormalizeEd25519JWK(oversized)
		require.ErrorIs(t, err, database.ErrAgentAuthInvalidInput)
	})

	t.Run("rejects malformed, non-curve, or small-order Ed25519 JWKs", func(t *testing.T) {
		allZeros := base64.RawURLEncoding.EncodeToString(make([]byte, ed25519.PublicKeySize))
		identityBytes := make([]byte, ed25519.PublicKeySize)
		identityBytes[0] = 0x01
		identityX := base64.RawURLEncoding.EncodeToString(identityBytes)
		nonCanonical := make([]byte, ed25519.PublicKeySize)
		for i := range nonCanonical {
			nonCanonical[i] = 0xff
		}
		nonCanonical[31] = 0x7f
		nonCanonicalX := base64.RawURLEncoding.EncodeToString(nonCanonical)

		cases := []string{
			``,
			`null`,
			`[]`,
			`{"kty":"RSA","crv":"Ed25519","x":"` + jwk.X + `"}`,
			`{"kty":"OKP","crv":"P-256","x":"` + jwk.X + `"}`,
			`{"kty":"OKP","crv":"Ed25519","x":"short"}`,
			`{"kty":"OKP","crv":"Ed25519","x":"` + jwk.X + `="}`,
			`{"kty":"OKP","crv":"Ed25519","x":"` + allZeros + `"}`,
			`{"kty":"OKP","crv":"Ed25519","x":"` + identityX + `"}`,
			`{"kty":"OKP","crv":"Ed25519","x":"` + nonCanonicalX + `"}`,
			`{"kty":"OKP","crv":"Ed25519"}`,
		}
		for _, tc := range cases {
			_, _, err := database.ParseAndNormalizeEd25519JWK(json.RawMessage(tc))
			require.ErrorIs(t, err, database.ErrAgentAuthInvalidInput, tc)
		}
	})
}

func TestAgentKeyScalarValidations(t *testing.T) {
	kid, err := database.ValidateAgentPublicKeyKid("", "-fp_default-01")
	require.NoError(t, err)
	require.Equal(t, "-fp_default-01", kid)

	kid, err = database.ValidateAgentPublicKeyKid("_key-2026_01.v1", "fp-default")
	require.NoError(t, err)
	require.Equal(t, "_key-2026_01.v1", kid)

	for _, badKid := range []string{".", "..", "a..b", "bad:colon", "bad?q=1", "bad#frag", "bad%20x", "bad|pipe", "bad/slash", "bad space", "bad\nline"} {
		_, err = database.ValidateAgentPublicKeyKid(badKid, "fp-default")
		require.ErrorIs(t, err, database.ErrAgentAuthInvalidInput, badKid)
	}
}

func TestAgentPublicKeyStore_CreateExternalIdentityWithKey(t *testing.T) {
	ctx := context.Background()
	_, jwk, fp := testEd25519JWK(t, 7)

	t.Run("creates external identity and public key atomically", func(t *testing.T) {
		db, mock := newMockDatabase(t)
		store := database.NewAgentPublicKeyStoreWithDB(db)

		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT count\(\*\) FROM "agent_identities"`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(2))
		mock.ExpectQuery(`INSERT INTO "agent_identities"`).WillReturnRows(
			sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(10, time.Now(), time.Now()),
		)
		mock.ExpectQuery(`INSERT INTO "agent_public_keys"`).WillReturnRows(
			sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(20, time.Now(), time.Now()),
		)
		mock.ExpectCommit()

		res, err := store.CreateExternalIdentityWithKey(ctx, database.CreateExternalIdentityParams{
			Identity: &database.AgentIdentity{
				OwnerUserUUID: "user-1",
				AgentName:     "my-local-agent",
				Description:   "local dev agent",
			},
			PublicKey: &database.AgentPublicKey{
				PublicKeyJWK: jwk,
				Fingerprint:  fp,
			},
		})
		require.NoError(t, err)
		require.Equal(t, database.AgentIdentityTypeExternal, res.Identity.IdentityType)
		require.Contains(t, res.Identity.AgentID, "agt_")
		require.Equal(t, fp, res.PublicKey.Kid)
		require.Equal(t, res.Identity.AgentID, res.PublicKey.AgentID)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("rejects when external identity quota reached", func(t *testing.T) {
		db, mock := newMockDatabase(t)
		store := database.NewAgentPublicKeyStoreWithDB(db)

		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT count\(\*\) FROM "agent_identities"`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(50))
		mock.ExpectRollback()

		_, err := store.CreateExternalIdentityWithKey(ctx, database.CreateExternalIdentityParams{
			Identity: &database.AgentIdentity{
				OwnerUserUUID: "user-1",
				AgentName:     "overflow-agent",
			},
			PublicKey: &database.AgentPublicKey{
				PublicKeyJWK: jwk,
				Fingerprint:  fp,
			},
			MaxIdentitiesPerUser: 50,
		})
		require.ErrorIs(t, err, database.ErrAgentExternalQuotaExceeded)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("maps duplicate name and fingerprint unique errors", func(t *testing.T) {
		cases := []struct {
			name    string
			dbErr   string
			wantErr error
		}{
			{
				name:    "duplicate external name",
				dbErr:   `ERROR: duplicate key value violates unique constraint "uidx_agent_identities_owner_external_name_active" (SQLSTATE 23505)`,
				wantErr: database.ErrAgentExternalNameDuplicate,
			},
			{
				name:    "duplicate public key fingerprint",
				dbErr:   `ERROR: duplicate key value violates unique constraint "uidx_agent_public_keys_fingerprint_active" (SQLSTATE 23505)`,
				wantErr: database.ErrAgentPublicKeyDuplicate,
			},
		}
		for _, tc := range cases {
			t.Run(tc.name, func(t *testing.T) {
				db, mock := newMockDatabase(t)
				store := database.NewAgentPublicKeyStoreWithDB(db)

				mock.ExpectBegin()
				mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 1))
				mock.ExpectQuery(`SELECT count\(\*\) FROM "agent_identities"`).WillReturnRows(sqlmock.NewRows([]string{"count"}).AddRow(0))
				if errors.Is(tc.wantErr, database.ErrAgentExternalNameDuplicate) {
					mock.ExpectQuery(`INSERT INTO "agent_identities"`).WillReturnError(errors.New(tc.dbErr))
				} else {
					mock.ExpectQuery(`INSERT INTO "agent_identities"`).WillReturnRows(
						sqlmock.NewRows([]string{"id", "created_at", "updated_at"}).AddRow(10, time.Now(), time.Now()),
					)
					mock.ExpectQuery(`INSERT INTO "agent_public_keys"`).WillReturnError(errors.New(tc.dbErr))
				}
				mock.ExpectRollback()

				_, err := store.CreateExternalIdentityWithKey(ctx, database.CreateExternalIdentityParams{
					Identity: &database.AgentIdentity{
						OwnerUserUUID: "user-1",
						AgentName:     "dup-agent",
					},
					PublicKey: &database.AgentPublicKey{
						PublicKeyJWK: jwk,
						Fingerprint:  fp,
					},
				})
				require.ErrorIs(t, err, tc.wantErr)
				require.NoError(t, mock.ExpectationsWereMet())
			})
		}
	})
}

func TestAgentPublicKeyStore_KeyRotationAndDelete(t *testing.T) {
	ctx := context.Background()
	_, jwk, fp := testEd25519JWK(t, 11)

	t.Run("AddKey rejects internal identity", func(t *testing.T) {
		db, mock := newMockDatabase(t)
		store := database.NewAgentPublicKeyStoreWithDB(db)

		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT .* FROM "agent_identities"`).WillReturnRows(
			sqlmock.NewRows([]string{"agent_id", "owner_user_uuid", "identity_type", "status"}).
				AddRow("sub-1", "user-1", "internal", database.AgentIdentityStatusActive),
		)
		mock.ExpectRollback()

		_, err := store.AddKey(ctx, "sub-1", "user-1", &database.AgentPublicKey{PublicKeyJWK: jwk, Fingerprint: fp}, 5)
		require.ErrorIs(t, err, database.ErrAgentAuthInvalidInput)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("RevokeKey returns ErrDatabaseNoRows when kid missing", func(t *testing.T) {
		db, mock := newMockDatabase(t)
		store := database.NewAgentPublicKeyStoreWithDB(db)

		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT .* FROM "agent_identities"`).WillReturnRows(
			sqlmock.NewRows([]string{"agent_id", "owner_user_uuid", "identity_type", "status"}).
				AddRow("agt_1", "user-1", database.AgentIdentityTypeExternal, database.AgentIdentityStatusActive),
		)
		mock.ExpectExec(`UPDATE "agent_public_keys"`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectRollback()

		err := store.RevokeKey(ctx, "agt_1", "user-1", "missing-kid")
		require.ErrorIs(t, err, errorx.ErrDatabaseNoRows)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("AddKey rejects unvalidated small-order key directly at store boundary", func(t *testing.T) {
		db, mock := newMockDatabase(t)
		store := database.NewAgentPublicKeyStoreWithDB(db)

		allZerosX := base64.RawURLEncoding.EncodeToString(make([]byte, ed25519.PublicKeySize))
		_, err := store.AddKey(ctx, "agt_1", "user-1", &database.AgentPublicKey{
			PublicKeyJWK: database.AgentPublicKeyJWK{Kty: "OKP", Crv: "Ed25519", X: allZerosX},
		}, 5)
		require.ErrorIs(t, err, database.ErrAgentAuthInvalidInput)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("RevokeKey rejects invalid kid before touching DB and prunes old revoked keys on success", func(t *testing.T) {
		db, mock := newMockDatabase(t)
		store := database.NewAgentPublicKeyStoreWithDB(db)

		require.ErrorIs(t, store.RevokeKey(ctx, "agt_1", "user-1", ".."), database.ErrAgentAuthInvalidInput)
		require.NoError(t, mock.ExpectationsWereMet())

		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT .* FROM "agent_identities"`).WillReturnRows(
			sqlmock.NewRows([]string{"agent_id", "owner_user_uuid", "identity_type", "status"}).
				AddRow("agt_1", "user-1", database.AgentIdentityTypeExternal, database.AgentIdentityStatusActive),
		)
		mock.ExpectExec(`UPDATE "agent_public_keys"`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE agent_public_keys SET deleted_at = CURRENT_TIMESTAMP.*ORDER BY revoked_at DESC NULLS LAST, id DESC OFFSET`).WillReturnResult(sqlmock.NewResult(0, 0))
		mock.ExpectCommit()

		require.NoError(t, store.RevokeKey(ctx, "agt_1", "user-1", "kid-1"))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("UpdateExternalIdentityStatus locks owner and guards identity_type", func(t *testing.T) {
		db, mock := newMockDatabase(t)
		store := database.NewAgentPublicKeyStoreWithDB(db)

		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT .* FROM "agent_identities"`).WillReturnRows(
			sqlmock.NewRows([]string{"agent_id", "owner_user_uuid", "identity_type", "status"}).
				AddRow("agt_1", "user-1", database.AgentIdentityTypeExternal, database.AgentIdentityStatusActive),
		)
		mock.ExpectExec(`UPDATE "agent_identities" .*owner_user_uuid = 'user-1' AND identity_type = 'external'`).
			WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectCommit()

		require.NoError(t, store.UpdateExternalIdentityStatus(ctx, "agt_1", "user-1", database.AgentIdentityStatusDisabled))
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("GetActiveByAgentIDAndKid joins active external identity", func(t *testing.T) {
		db, mock := newMockDatabase(t)
		store := database.NewAgentPublicKeyStoreWithDB(db)

		mock.ExpectQuery(`SELECT .* FROM "agent_public_keys" AS "apk" INNER JOIN agent_identities AS ai ON ai\.agent_id = apk\.agent_id WHERE .*ai\.identity_type = 'external' AND ai\.status = 'active' AND ai\.deleted_at IS NULL`).
			WillReturnRows(sqlmock.NewRows([]string{"agent_id", "kid", "status"}).AddRow("agt_1", "kid-1", database.AgentPublicKeyStatusActive))

		key, err := store.GetActiveByAgentIDAndKid(ctx, "agt_1", "kid-1")
		require.NoError(t, err)
		require.Equal(t, "kid-1", key.Kid)
		require.NoError(t, mock.ExpectationsWereMet())
	})

	t.Run("SoftDeleteExternalIdentity soft-deletes identity and revokes all keys", func(t *testing.T) {
		db, mock := newMockDatabase(t)
		store := database.NewAgentPublicKeyStoreWithDB(db)

		mock.ExpectBegin()
		mock.ExpectExec(`SELECT pg_advisory_xact_lock`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectQuery(`SELECT .* FROM "agent_identities"`).WillReturnRows(
			sqlmock.NewRows([]string{"agent_id", "owner_user_uuid", "identity_type", "status"}).
				AddRow("agt_1", "user-1", database.AgentIdentityTypeExternal, database.AgentIdentityStatusActive),
		)
		mock.ExpectExec(`UPDATE "agent_identities"`).WillReturnResult(sqlmock.NewResult(0, 1))
		mock.ExpectExec(`UPDATE "agent_public_keys"`).WillReturnResult(sqlmock.NewResult(0, 2))
		mock.ExpectCommit()

		err := store.SoftDeleteExternalIdentity(ctx, "agt_1", "user-1")
		require.NoError(t, err)
		require.NoError(t, mock.ExpectationsWereMet())
	})
}
