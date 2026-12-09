//go:build !ee && !saas

package database

import "github.com/jackc/pgx/v5/pgxpool"

func configureAuditPGPool(_ *pgxpool.Config, _ bool) error { return nil }
