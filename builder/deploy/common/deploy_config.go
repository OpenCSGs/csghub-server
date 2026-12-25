package common

import (
	"log/slog"
	"time"

	"opencsg.com/csghub-server/builder/redis"
	"opencsg.com/csghub-server/common/config"
)

type DeployConfig struct {
	SecurityScan            config.SecurityScanConfig
	PublicDockerRegBase     string `json:"-"`
	ImageBuilderURL         string
	ImageRunnerURL          string
	MonitorInterval         time.Duration
	InternalRootDomain      string
	SpaceDeployTimeoutInMin int
	ModelDeployTimeoutInMin int
	BuildTimeoutInMin       int
	ModelDownloadEndpoint   string
	ChargingEnable          bool
	PublicRootDomain        string
	RedisLocker             *redis.DistributedLocker
	UniqueServiceName       string
	//download lfs object from internal s3 address
	S3Internal            bool
	S3AccessID            string
	S3AccessSecret        string
	S3Endpoint            string
	S3PublicBucket        string
	S3SSLEnabled          bool
	APIToken              string
	APIKey                string
	HeartBeatTimeInSec    int
	PublicDomain          string
	SSHDomain             string
	StuckTimeoutMin       int
	RunningReconcileHour  int
	UnhealthyReconcileMin int
	// AutoSpeculativeDecoding turns on automatic MTP speculative decoding
	// injection for model deployments (see config.Model.AutoSpeculativeDecoding).
	AutoSpeculativeDecoding bool
	// ModelCacheFrameworks lists the runtime frameworks whose deployments use
	// the shared model cache (see config.Model.CacheFrameworks).
	ModelCacheFrameworks []string
}

func BuildDeployConfig(cfg *config.Config) DeployConfig {
	slog.Info("init distributed locker")
	redisLocker := redis.InitDistributedLocker(cfg)
	return DeployConfig{
		SecurityScan:            cfg.Moderation.SecurityScan,
		PublicDockerRegBase:     cfg.Runner.PublicDockerRegBase,
		ImageBuilderURL:         cfg.Space.BuilderEndpoint,
		ImageRunnerURL:          cfg.Space.RunnerEndpoint,
		MonitorInterval:         10 * time.Second,
		InternalRootDomain:      cfg.Space.InternalRootDomain,
		SpaceDeployTimeoutInMin: cfg.Space.DeployTimeoutInMin,
		ModelDeployTimeoutInMin: cfg.Model.DeployTimeoutInMin,
		BuildTimeoutInMin:       cfg.Space.BuildTimeoutInMin,
		ModelDownloadEndpoint:   cfg.Model.DownloadEndpoint,
		ChargingEnable:          cfg.Accounting.ChargingEnable,
		PublicRootDomain:        cfg.Space.PublicRootDomain,
		S3Internal:              len(cfg.S3.InternalEndpoint) > 0,
		S3AccessID:              cfg.S3.AccessKeyID,
		S3AccessSecret:          cfg.S3.AccessKeySecret,
		S3Endpoint:              cfg.S3.Endpoint,
		S3PublicBucket:          cfg.Argo.S3PublicBucket,
		S3SSLEnabled:            cfg.S3.EnableSSL,
		UniqueServiceName:       cfg.UniqueServiceName,
		APIToken:                cfg.APIToken,
		APIKey:                  cfg.APIToken,
		HeartBeatTimeInSec:      cfg.Runner.HearBeatIntervalInSec,
		PublicDomain:            cfg.APIServer.PublicDomain,
		SSHDomain:               cfg.APIServer.SSHDomain,
		RedisLocker:             redisLocker,
		StuckTimeoutMin:         cfg.DeployReconcile.StuckTimeoutMin,
		RunningReconcileHour:    cfg.DeployReconcile.RunningReconcileHour,
		UnhealthyReconcileMin:   cfg.DeployReconcile.UnhealthyReconcileMin,
		AutoSpeculativeDecoding: cfg.Model.AutoSpeculativeDecoding,
		ModelCacheFrameworks:    cfg.Model.CacheFrameworks,
	}
}
