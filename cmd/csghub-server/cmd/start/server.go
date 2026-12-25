package start

import (
	"context"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"
	"opencsg.com/csghub-server/api/router"
	"opencsg.com/csghub-server/api/workflow"
	"opencsg.com/csghub-server/builder/deploy"
	"opencsg.com/csghub-server/builder/deploy/common"
	"opencsg.com/csghub-server/builder/event"
	"opencsg.com/csghub-server/builder/moderationpolicy"
	"opencsg.com/csghub-server/builder/redis"
	"opencsg.com/csghub-server/builder/store/cache"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/database/migrations"
	"opencsg.com/csghub-server/builder/temporal"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/docs"
)

var enableSwagger bool

// historicalMigrationTimeout bounds the work after acquiring the migration lease.
const historicalMigrationTimeout = 15 * time.Minute

func init() {
	serverCmd.Flags().BoolVar(&enableSwagger, "swagger", false, "Start swagger help docs")
}

var serverCmd = &cobra.Command{
	Use:     "server",
	Short:   "Start the API server",
	Example: serverExample(),
	RunE: func(cmd *cobra.Command, args []string) (err error) {
		cfg, err := config.LoadConfig()
		if err != nil {
			return err
		}

		enableSwagger = enableSwagger || cfg.EnableSwagger

		if enableSwagger {
			//	@securityDefinitions.apikey ApiKey
			//	@in                         header
			//	@name                       Authorization
			//	@description                Bearer token
			publicDomain, err := url.Parse(cfg.APIServer.PublicDomain)
			if err != nil {
				return fmt.Errorf("failed to parse api server public domain: %v", err)
			}
			docs.SwaggerInfo.Title = "CSGHub Server API"
			docs.SwaggerInfo.Description = "CSGHub Server API."
			docs.SwaggerInfo.Version = "1.0"
			docs.SwaggerInfo.Host = publicDomain.Host
			docs.SwaggerInfo.BasePath = "/api/v1"
			docs.SwaggerInfo.Schemes = []string{"http", "https"}
		}

		// Check APIToken length
		if len(cfg.APIToken) < 128 {
			return fmt.Errorf("API token length is less than 128, please check")
		}
		dbConfig := database.DBConfig{
			Dialect: database.DatabaseDialect(cfg.Database.Driver),
			DSN:     cfg.Database.DSN,
		}
		slog.Info("init database connection", "dialect", dbConfig.Dialect)
		if err := database.InitDB(dbConfig); err != nil {
			slog.Error("failed to initialize database", slog.Any("error", err))
			return fmt.Errorf("database initialization failed: %w", err)
		}

		locker, err := cache.NewCache(cmd.Context(), cache.RedisConfig{
			Addr:     cfg.Redis.Endpoint,
			Username: cfg.Redis.User,
			Password: cfg.Redis.Password,
		})
		if err != nil {
			return fmt.Errorf("initializing locker: %w", err)
		}

		if err := runStartupMigrations(cmd.Context(), locker, database.GetDB()); err != nil {
			return fmt.Errorf("failed to run migration: %w", err)
		}

		policyCtx, stopPolicy := context.WithCancel(cmd.Context())
		defer stopPolicy()
		if err := moderationpolicy.StartClient(policyCtx, cfg); err != nil {
			return fmt.Errorf("initialize moderation policy: %w", err)
		}
		slog.Info("init event publisher")
		err = event.InitEventPublisher(cfg)
		if err != nil {
			return fmt.Errorf("fail to initialize message queue, %w", err)
		}
		s3Internal := len(cfg.S3.InternalEndpoint) > 0
		slog.Info("init distributed locker")
		redisLocker := redis.InitDistributedLocker(cfg)

		slog.Info("init model inference deployer")
		err = deploy.Init(common.DeployConfig{
			ImageBuilderURL:         cfg.Space.BuilderEndpoint,
			ImageRunnerURL:          cfg.Space.RunnerEndpoint,
			MonitorInterval:         10 * time.Second,
			InternalRootDomain:      cfg.Space.InternalRootDomain,
			SpaceDeployTimeoutInMin: cfg.Space.DeployTimeoutInMin,
			ModelDeployTimeoutInMin: cfg.Model.DeployTimeoutInMin,
			ModelDownloadEndpoint:   cfg.Model.DownloadEndpoint,
			ChargingEnable:          cfg.Accounting.ChargingEnable,
			PublicRootDomain:        cfg.Space.PublicRootDomain,
			S3Internal:              s3Internal,
			RedisLocker:             redisLocker,
			UniqueServiceName:       cfg.UniqueServiceName,
			APIToken:                cfg.APIToken,
			APIKey:                  cfg.APIToken,
			HeartBeatTimeInSec:      cfg.Runner.HearBeatIntervalInSec,
		}, cfg, true)
		if err != nil {
			return fmt.Errorf("failed to init deploy: %w", err)
		}

		slog.Info("start temporal workflow")
		err = workflow.StartWorkflow(cfg, false)
		if err != nil {
			return err
		}

		// Stop the resource worker before closing the Temporal client it uses.
		defer temporal.Stop()
		stopResourceWorker, err := component.StartResourceStopWorker(cmd.Context(), cfg)
		if err != nil {
			return fmt.Errorf("failed to start resource stop worker: %w", err)
		}
		defer stopResourceWorker()

		slog.Info("start api server")
		router.RunServer(cfg, enableSwagger)
		return nil
	},
}

// Scope signal handling to bootstrap so the HTTP server retains its own shutdown behavior.
func runStartupMigrations(ctx context.Context, locker cache.RedisClient, appDB *database.DB) error {
	ctx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	migrator := migrations.NewMigrator(appDB)
	slog.Info("run migration")
	return migrations.RunLocked(ctx, appDB, locker, func(ctx context.Context) error {
		ctx, cancel := context.WithTimeout(ctx, historicalMigrationTimeout)
		defer cancel()
		if err := migrator.Init(ctx); err != nil {
			slog.Error("failed to init migration", slog.Any("error", err))
			return fmt.Errorf("failed to init migration: %w", err)
		}

		group, err := migrator.Migrate(ctx)
		if err != nil {
			return fmt.Errorf("failed to migrate: %w", err)
		}
		if err := migrations.RefreshAuditTriggers(ctx, appDB.BunDB); err != nil {
			return fmt.Errorf("refresh audit row triggers: %w", err)
		}
		if group.IsZero() {
			slog.Info("there are no new migrations to run (database is up to date)")
			return nil
		}
		slog.Info(fmt.Sprintf("migrated to %s", group))
		return nil
	})
}

func serverExample() string {
	return `
# for development
csghub-server start server
`
}
