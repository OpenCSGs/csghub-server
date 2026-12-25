package migration

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"syscall"

	"github.com/spf13/cobra"
	"github.com/uptrace/bun/migrate"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/database/migrations"
	"opencsg.com/csghub-server/common/config"
)

// verboseMode whether to show SQL detail
var verboseMode bool

func init() {
	Cmd.Flags().BoolVar(&verboseMode, "verbose", false, "whether to show SQL detail")
	Cmd.AddCommand(
		initCmd,
		migrateCmd,
		resumeUTCCmd,
		rollbackCmd,
		lockCmd,
		unlockCmd,
		createGoCmd,
		createSQLCmd,
		statusCmd,
		markAppliedCmd,
	)
}

var (
	migrator *migrate.Migrator
	db       *database.DB
	redis    cache.RedisClient
)

var Cmd = &cobra.Command{
	Use:   "migration",
	Short: "run database migrations",
	Long:  "migration manage database schema, keeping it up-to-date with current application logic. Developer also uses migration to create new database migration during their development.",
	PersistentPreRunE: func(cmd *cobra.Command, args []string) (err error) {
		if verboseMode {
			err = os.Setenv("DB_DEBUG", "1")
			if err != nil {
				err = fmt.Errorf("setting ENV DB_DEBUG: %w", err)
				return
			}
		}
		// Creating a migration only writes a source file. It must not depend on
		// a running database or Redis instance.
		if cmd.Name() == "create_go" || cmd.Name() == "create_sql" {
			migrator = migrate.NewMigrator(nil, migrations.Migrations)
			return nil
		}

		config, err := config.LoadConfig()
		if err != nil {
			return
		}

		dbConfig := database.DBConfig{
			Dialect: database.DatabaseDialect(config.Database.Driver),
			DSN:     config.Database.DSN,
			// Schema/bootstrap work must run before audit functions exist and
			// must not attribute administrative data backfills to an API actor.
			DisableAuditHook: true,
		}

		db, err = database.NewDB(cmd.Context(), dbConfig)
		if err != nil {
			err = fmt.Errorf("initializing DB connection: %w", err)
			return
		}

		redis, err = cache.NewCache(cmd.Context(), cache.RedisConfig{
			Addr:     config.Redis.Endpoint,
			Username: config.Redis.User,
			Password: config.Redis.Password,
		})
		if err != nil {
			return fmt.Errorf("initializing redis: %w", err)
		}

		migrator = migrations.NewMigrator(db)

		return
	},
	Run: func(cmd *cobra.Command, args []string) {
		_ = cmd.Help()
	},
	PersistentPostRun: func(cmd *cobra.Command, args []string) {
		if db != nil {
			_ = db.Close()
		}
	},
}

func runLocked(ctx context.Context, fn func(context.Context) error) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	return migrations.RunLocked(ctx, db, redis, fn)
}

var initCmd = &cobra.Command{
	Use:   "init",
	Short: "create migration tables",
	RunE: func(cmd *cobra.Command, args []string) error {
		return runLocked(cmd.Context(), func(ctx context.Context) error {
			return migrator.Init(ctx)
		})
	},
}

var migrateCmd = &cobra.Command{
	Use:   "migrate",
	Short: "migrate database",
	RunE: func(cmd *cobra.Command, args []string) error {
		return runLocked(cmd.Context(), func(ctx context.Context) error {
			if err := migrator.Init(ctx); err != nil {
				return fmt.Errorf("initialize migrations: %w", err)
			}
			group, err := migrator.Migrate(ctx)
			if err != nil {
				return err
			}
			if err := migrations.RefreshAuditTriggers(ctx, db.BunDB); err != nil {
				return fmt.Errorf("refresh audit row triggers: %w", err)
			}
			if group.IsZero() {
				slog.Info("there are no new migrations to run (database is up to date)")
				return nil
			}
			slog.Info(fmt.Sprintf("migrated to %s", group))
			return nil
		})
	},
}

var resumeUTCCmd = &cobra.Command{
	Use:   "resume_utc_timestamps",
	Short: "finish UTC timestamp conversion after migration 20261215083528 was marked applied",
	Args:  cobra.NoArgs,
	RunE: func(cmd *cobra.Command, args []string) error {
		return runLocked(cmd.Context(), func(ctx context.Context) error {
			if err := migrations.ResumeUTCTimestamps(ctx, db.BunDB); err != nil {
				return err
			}
			return migrations.RefreshAuditTriggers(ctx, db.BunDB)
		})
	},
}

var rollbackCmd = &cobra.Command{
	Use:   "rollback",
	Short: "rollback the last migration group",
	RunE: func(cmd *cobra.Command, args []string) error {
		return runLocked(cmd.Context(), func(ctx context.Context) error {
			group, err := migrator.Rollback(ctx)
			if err != nil {
				return err
			}
			if group.IsZero() {
				slog.Info("there are no groups to roll back")
				return nil
			}
			slog.Info(fmt.Sprintf("rolled back %s", group))
			return nil
		})
	},
}

var lockCmd = &cobra.Command{
	Use:   "lock",
	Short: "lock migrations",
	RunE: func(cmd *cobra.Command, args []string) error {
		return migrator.Lock(cmd.Context())
	},
}

var unlockCmd = &cobra.Command{
	Use:   "unlock",
	Short: "unlock migrations",
	RunE: func(cmd *cobra.Command, args []string) error {
		return migrator.Unlock(cmd.Context())
	},
}

var createGoCmd = &cobra.Command{
	Use:   "create_go",
	Short: "create Go migration for developers",
	RunE: func(cmd *cobra.Command, args []string) error {
		name := strings.Join(args, "_")
		mf, err := migrator.CreateGoMigration(cmd.Context(), name)
		if err != nil {
			return err
		}
		slog.Info("created migration %s (%s)", mf.Name, mf.Path)
		return nil
	},
}

var createSQLCmd = &cobra.Command{
	Use:   "create_sql",
	Short: "create up and down SQL migrations for developers",
	RunE: func(cmd *cobra.Command, args []string) error {
		name := strings.Join(args, "_")
		files, err := migrator.CreateSQLMigrations(cmd.Context(), name)
		if err != nil {
			return err
		}

		for _, mf := range files {
			slog.Info("created migration %s (%s)", mf.Name, mf.Path)
		}

		return nil
	},
}

var statusCmd = &cobra.Command{
	Use:   "status",
	Short: "print migrations status",
	RunE: func(cmd *cobra.Command, args []string) error {
		ctx := migrations.WithDatabase(cmd.Context(), db)
		ms, err := migrator.MigrationsWithStatus(ctx)
		if err != nil {
			return err
		}
		slog.Info(fmt.Sprintf("migrations: %s", ms))
		slog.Info(fmt.Sprintf("unapplied migrations: %s", ms.Unapplied()))
		slog.Info(fmt.Sprintf("last migration group: %s", ms.LastGroup()))
		return nil
	},
}

var markAppliedCmd = &cobra.Command{
	Use:   "mark_applied",
	Short: "mark migrations as applied without actually running them",
	RunE: func(cmd *cobra.Command, args []string) error {
		return runLocked(cmd.Context(), func(ctx context.Context) error {
			group, err := migrator.Migrate(ctx, migrate.WithNopMigration())
			if err != nil {
				return err
			}
			if group.IsZero() {
				slog.Info("there are no new migrations to mark as applied")
				return nil
			}
			slog.Info(fmt.Sprintf("marked as applied %s", group))
			return nil
		})
	},
}
