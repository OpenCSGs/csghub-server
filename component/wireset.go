package component

import (
	"context"
	"errors"

	"github.com/google/wire"
	mock_accounting "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/accounting"
	mock_dataviewer_client "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/dataviewer"
	mock_deploy "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/deploy"
	mock_git "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/git/gitserver"
	mock_importer "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/importer"
	mock_multisync "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/multisync"
	mock_preader "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/parquet"
	mock_rpc "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rpc"
	mock_rsa "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/rsa"
	mock_s3 "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/s3"
	mock_component "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	mock_checker "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component/checker"
	mock_cache "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/mirror/cache"
	"opencsg.com/csghub-server/aigateway/sample"
	"opencsg.com/csghub-server/component/checker"

	"opencsg.com/csghub-server/builder/accounting"
	"opencsg.com/csghub-server/builder/deploy"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/importer"
	"opencsg.com/csghub-server/builder/llm"
	"opencsg.com/csghub-server/builder/multisync"
	"opencsg.com/csghub-server/builder/parquet"
	"opencsg.com/csghub-server/builder/rebac"

	// "opencsg.com/csghub-server/builder/parquet"
	"opencsg.com/csghub-server/builder/dataviewer"
	"opencsg.com/csghub-server/builder/rpc"
	"opencsg.com/csghub-server/builder/rsa"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/s3"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/tests"
	"opencsg.com/csghub-server/mirror/cache"
)

type mockedComponents struct {
	accounting          *mock_component.MockAccountingComponent
	repo                *mock_component.MockRepoComponent
	tag                 *mock_component.MockTagComponent
	space               *mock_component.MockSpaceComponent
	runtimeArchitecture *mock_component.MockRuntimeArchitectureComponent
	sensitive           *mock_component.MockSensitiveComponent
	cluster             *mock_component.MockClusterComponent
}

var MockedStoreSet = wire.NewSet(
	tests.NewMockStores,
)

var MockedComponentSet = wire.NewSet(
	mock_component.NewMockAccountingComponent,
	wire.Bind(new(AccountingComponent), new(*mock_component.MockAccountingComponent)),
	mock_component.NewMockRepoComponent,
	wire.Bind(new(RepoComponent), new(*mock_component.MockRepoComponent)),
	mock_component.NewMockTagComponent,
	wire.Bind(new(TagComponent), new(*mock_component.MockTagComponent)),
	mock_component.NewMockSpaceComponent,
	wire.Bind(new(SpaceComponent), new(*mock_component.MockSpaceComponent)),
	mock_component.NewMockRuntimeArchitectureComponent,
	wire.Bind(new(RuntimeArchitectureComponent), new(*mock_component.MockRuntimeArchitectureComponent)),
	mock_component.NewMockSensitiveComponent,
	wire.Bind(new(SensitiveComponent), new(*mock_component.MockSensitiveComponent)),
	mock_component.NewMockImportComponent,
	wire.Bind(new(ImportComponent), new(*mock_component.MockImportComponent)),
	mock_component.NewMockSpaceTemplateComponent,
	wire.Bind(new(SpaceTemplateComponent), new(*mock_component.MockSpaceTemplateComponent)),
	mock_component.NewMockMCPServerComponent,
	wire.Bind(new(MCPServerComponent), new(*mock_component.MockMCPServerComponent)),
	mock_component.NewMockClusterComponent,
	wire.Bind(new(ClusterComponent), new(*mock_component.MockClusterComponent)),
)

var MockedGitServerSet = wire.NewSet(
	mock_git.NewMockGitServer,
	wire.Bind(new(gitserver.GitServer), new(*mock_git.MockGitServer)),
)

var MockedUserSvcSet = wire.NewSet(
	mock_rpc.NewMockUserSvcClient,
	wire.Bind(new(rpc.UserSvcClient), new(*mock_rpc.MockUserSvcClient)),
)

var MockedS3Set = wire.NewSet(
	mock_s3.NewMockClient,
	wire.Bind(new(s3.Client), new(*mock_s3.MockClient)),
)

var MockedS3CoreSet = wire.NewSet(
	mock_s3.NewMockCore,
	wire.Bind(new(s3.Core), new(*mock_s3.MockCore)),
)

var MockedMultiSyncClientSet = wire.NewSet(
	mock_multisync.NewMockClient,
	wire.Bind(new(multisync.Client), new(*mock_multisync.MockClient)),
)

var MockedDeployerSet = wire.NewSet(
	mock_deploy.NewMockDeployer,
	wire.Bind(new(deploy.Deployer), new(*mock_deploy.MockDeployer)),
)

var MockedCacheSet = wire.NewSet(
	mock_cache.NewMockCache,
	wire.Bind(new(cache.Cache), new(*mock_cache.MockCache)),
)

var MockedAccountingClientSet = wire.NewSet(
	mock_accounting.NewMockAccountingClient,
	wire.Bind(new(accounting.AccountingClient), new(*mock_accounting.MockAccountingClient)),
)

var MockedParquetReaderSet = wire.NewSet(
	mock_preader.NewMockReader,
	wire.Bind(new(parquet.Reader), new(*mock_preader.MockReader)),
)

var MockedModerationSvcClientSet = wire.NewSet(
	mock_rpc.NewMockModerationSvcClient,
	wire.Bind(new(rpc.ModerationSvcClient), new(*mock_rpc.MockModerationSvcClient)),
)

var MockedXnetSvcClientSet = wire.NewSet(
	mock_rpc.NewMockXnetSvcClient,
	wire.Bind(new(rpc.XnetSvcClient), new(*mock_rpc.MockXnetSvcClient)),
)

var MockedDataviewerClientSet = wire.NewSet(
	mock_dataviewer_client.NewMockDataviewerClient,
	wire.Bind(new(dataviewer.DataviewerClient), new(*mock_dataviewer_client.MockDataviewerClient)),
)

var MockedRsaReader = wire.NewSet(
	mock_rsa.NewMockKeysReader,
	wire.Bind(new(rsa.KeysReader), new(*mock_rsa.MockKeysReader)),
)

var MockedImporterSet = wire.NewSet(
	mock_importer.NewMockImporter,
	wire.Bind(new(importer.Importer), new(*mock_importer.MockImporter)),
)

var MockedCheckerSet = wire.NewSet(
	mock_checker.NewMockGitCallbackChecker,
	wire.Bind(new(checker.GitCallbackChecker), new(*mock_checker.MockGitCallbackChecker)),
)

func ProvideTestConfig() *config.Config {
	return &config.Config{
		S3: struct {
			AccessKeyID      string `env:"STARHUB_SERVER_S3_ACCESS_KEY_ID"`
			AccessKeySecret  string `env:"STARHUB_SERVER_S3_ACCESS_KEY_SECRET"`
			Region           string `env:"STARHUB_SERVER_S3_REGION"`
			Endpoint         string `env:"STARHUB_SERVER_S3_ENDPOINT" default:"localhost:9000"`
			EnableDualstack  bool   `env:"STARHUB_SERVER_S3_ENABLE_DUALSTACK" default:"true"`
			InternalEndpoint string `env:"STARHUB_SERVER_S3_INTERNAL_ENDPOINT"`
			Bucket           string `env:"STARHUB_SERVER_S3_BUCKET" default:"opencsg-test"`
			EnableSSL        bool   `env:"STARHUB_SERVER_S3_ENABLE_SSL" default:"false"`
			BucketLookup     string `env:"STARHUB_SERVER_S3_BUCKET_LOOKUP" default:"auto"`
			PublicBucket     string `env:"STARHUB_SERVER_S3_PUBLIC_BUCKET" default:"opencsg-public-resource"`
		}{
			Bucket: "test-bucket",
		},
	}
}

var RepoComponentSet = wire.NewSet(NewTestRepoComponent)

func NewTestPromptComponent(config *config.Config, stores *tests.MockStores, repoComponent RepoComponent, rpcUser rpc.UserSvcClient, gitServer gitserver.GitServer) *promptComponentImpl {
	config.APIServer.PublicDomain = "https://foo.com"
	config.APIServer.SSHDomain = "ssh://test@127.0.0.1"
	return &promptComponentImpl{
		userStore:         stores.User,
		userLikeStore:     stores.UserLikes,
		promptConvStore:   stores.PromptConversation,
		promptPrefixStore: stores.PromptPrefix,
		llmConfigStore:    stores.LLMConfig,
		promptStore:       stores.Prompt,
		namespaceStore:    stores.Namespace,
		userSvcClient:     rpcUser,
		gitServer:         gitServer,
		repoStore:         stores.Repo,
		llmClient:         llm.NewClient(),
		config:            config,
		repoComponent:     repoComponent,
	}
}

var PromptComponentSet = wire.NewSet(NewTestPromptComponent)

func NewTestUserComponent(
	stores *tests.MockStores,
	gitServer gitserver.GitServer,
	spaceComponent SpaceComponent,
	repoComponent RepoComponent,
	deployer deploy.Deployer,
	accountingComponent AccountingComponent,
) *userComponentImpl {
	return &userComponentImpl{
		userStore:           stores.User,
		modelStore:          stores.Model,
		datasetStore:        stores.Dataset,
		codeStore:           stores.Code,
		spaceStore:          stores.Space,
		namespaceStore:      stores.Namespace,
		gitServer:           gitServer,
		spaceComponent:      spaceComponent,
		repoComponent:       repoComponent,
		deployer:            deployer,
		userLikeStore:       stores.UserLikes,
		repoStore:           stores.Repo,
		deployTaskStore:     stores.DeployTask,
		collectionStore:     stores.Collection,
		accountingComponent: accountingComponent,
		spaceResourceStore:  stores.SpaceResource,
		userResourcesStore:  stores.UserResources,
		promptStore:         stores.Prompt,
		workflowStore:       stores.Workflow,
		clusterStore:        stores.ClusterInfo,
		mcpServerStore:      stores.MCPServerStore,
		skillStore:          stores.Skill,
	}
}

var UserComponentSet = wire.NewSet(NewTestUserComponent)

var SpaceComponentSet = wire.NewSet(NewTestSpaceComponent)

func NewTestModelComponent(
	config *config.Config,
	stores *tests.MockStores,
	repoComponent RepoComponent,
	spaceComponent SpaceComponent,
	deployer deploy.Deployer,
	accountingComponent AccountingComponent,
	runtimeArchComponent RuntimeArchitectureComponent,
	gitServer gitserver.GitServer,
	userSvcClient rpc.UserSvcClient,
	clusterComponent ClusterComponent,
) *modelComponentImpl {
	config.APIServer.PublicDomain = "https://foo.com"
	config.APIServer.SSHDomain = "ssh://test@127.0.0.1"
	return &modelComponentImpl{
		config:                    config,
		repoComponent:             repoComponent,
		spaceComponent:            spaceComponent,
		modelStore:                stores.Model,
		repoStore:                 stores.Repo,
		spaceResourceStore:        stores.SpaceResource,
		userStore:                 stores.User,
		deployer:                  deployer,
		accountingComponent:       accountingComponent,
		tagStore:                  stores.Tag,
		runtimeArchComponent:      runtimeArchComponent,
		datasetStore:              stores.Dataset,
		recomStore:                stores.Recom,
		gitServer:                 gitServer,
		userLikesStore:            stores.UserLikes,
		repoRuntimeFrameworkStore: stores.RepoRuntimeFramework,
		deployTaskStore:           stores.DeployTask,
		runtimeFrameworksStore:    stores.RuntimeFramework,
		userSvcClient:             userSvcClient,
		runtimeArchitecturesStore: stores.RuntimeArch,
		mirrorStore:               stores.Mirror,
		lfsMetaObjectStore:        stores.LfsMetaObject,
		clusterComponent:          clusterComponent,
		inferenceArchStore:        stores.InferenceArch,
		metadataStore:             stores.Metadata,
		repositoryStatisticsStore: stores.RepositoryStatistics,
	}
}

var ModelComponentSet = wire.NewSet(NewTestModelComponent)

func NewTestAccountingComponent(stores *tests.MockStores, accountingClient accounting.AccountingClient, userSvcClient rpc.UserSvcClient, authorizer rebac.Authorizer) *accountingComponentImpl {
	return &accountingComponentImpl{
		accountingClient: accountingClient,
		userStore:        stores.User,
		orgStore:         stores.Org,
		namespaceStore:   stores.Namespace,
		memberStore:      stores.Member,
		deployTaskStore:  stores.DeployTask,
		userSvcClient:    userSvcClient,
		rebac:            authorizer,
	}
}

var AccountingComponentSet = wire.NewSet(NewTestAccountingComponent)

func NewTestGitHTTPComponent(
	config *config.Config,
	stores *tests.MockStores,
	repoComponent RepoComponent,
	gitServer gitserver.GitServer,
	s3Client s3.Client,
	s3Core s3.Core,
	xnetClient rpc.XnetSvcClient,
) *gitHTTPComponentImpl {
	config.APIServer.PublicDomain = "https://foo.com"
	config.APIServer.SSHDomain = "ssh://test@127.0.0.1"
	return &gitHTTPComponentImpl{
		config:             config,
		repoComponent:      repoComponent,
		repoStore:          stores.Repo,
		userStore:          stores.User,
		gitServer:          gitServer,
		s3Client:           s3Client,
		lfsMetaObjectStore: stores.LfsMetaObject,
		lfsLockStore:       stores.LfsLock,
		s3Core:             s3Core,
		mirrorStore:        stores.Mirror,
		xnetClient:         xnetClient,
	}
}

var GitHTTPComponentSet = wire.NewSet(NewTestGitHTTPComponent)

func NewTestDiscussionComponent(
	stores *tests.MockStores,
) *discussionComponentImpl {
	return &discussionComponentImpl{
		repoStore:       stores.Repo,
		userStore:       stores.User,
		discussionStore: stores.Discussion,
	}
}

var DiscussionComponentSet = wire.NewSet(NewTestDiscussionComponent)

func NewTestRuntimeArchitectureComponent(stores *tests.MockStores, repoComponent RepoComponent, gitServer gitserver.GitServer) *runtimeArchitectureComponentImpl {
	return &runtimeArchitectureComponentImpl{
		repoComponent:             repoComponent,
		repoStore:                 stores.Repo,
		repoRuntimeFrameworkStore: stores.RepoRuntimeFramework,
		runtimeFrameworksStore:    stores.RuntimeFramework,
		runtimeArchStore:          stores.RuntimeArch,
		resouceModelStore:         stores.ResourceModel,
		tagStore:                  stores.Tag,
		tagRuleStore:              stores.TagRule,
		metadataStore:             stores.Metadata,
		gitServer:                 gitServer,
	}
}

var RuntimeArchComponentSet = wire.NewSet(NewTestRuntimeArchitectureComponent)

func NewTestMirrorComponent(config *config.Config, stores *tests.MockStores, repoComponent RepoComponent, _ gitserver.GitServer, _ s3.Client, authorizer rebac.Authorizer) *mirrorComponentImpl {
	component := &mirrorComponentImpl{
		repoComp:                    repoComponent,
		accessTokenStore:            stores.AccessToken,
		modelStore:                  stores.Model,
		datasetStore:                stores.Dataset,
		codeStore:                   stores.Code,
		repoStore:                   stores.Repo,
		mirrorStore:                 stores.Mirror,
		mirrorRepoStore:             database.NewMirrorRepoStore(nil),
		mirrorSourceStore:           stores.MirrorSource,
		syncVersionStore:            stores.SyncVersion,
		namespaceStore:              stores.Namespace,
		userStore:                   stores.User,
		orgStore:                    stores.Org,
		memberStore:                 stores.Member,
		rebac:                       authorizer,
		config:                      config,
		mirrorNamespaceMappingStore: stores.MirrorNamespaceMapping,
		mirrorMetadataClientFactory: multisync.FromOpenCSG,
	}
	component.createRepoForAuthorizedUser = func(context.Context, authorizedRepoCreateRequest) (*gitserver.CreateRepoResp, *database.Repository, *gitserver.CommitFilesReq, error) {
		return nil, nil, nil, errors.New("authorized repository creator must be injected by the test")
	}
	return component
}

var MirrorComponentSet = wire.NewSet(NewTestMirrorComponent)

func NewTestCollectionComponent(stores *tests.MockStores, spaceComponent SpaceComponent, authorizer rebac.Authorizer) *collectionComponentImpl {
	return &collectionComponentImpl{
		collectionStore: stores.Collection,
		orgStore:        stores.Org,
		repoStore:       stores.Repo,
		userStore:       stores.User,
		namespaceStore:  stores.Namespace,
		userLikesStore:  stores.UserLikes,
		spaceComponent:  spaceComponent,
		rebac:           authorizer,
	}
}

var CollectionComponentSet = wire.NewSet(NewTestCollectionComponent)

func NewTestBroadcastComponent(stores *tests.MockStores) *broadcastComponentImpl {
	return &broadcastComponentImpl{
		broadcastStore: stores.Broadcast,
	}
}

var BroadcastComponentSet = wire.NewSet(NewTestBroadcastComponent)

func NewTestDatasetComponent(config *config.Config, stores *tests.MockStores, repoComponent RepoComponent, userSvcClient rpc.UserSvcClient, sensitiveComponent SensitiveComponent, gitServer gitserver.GitServer) *datasetComponentImpl {
	return &datasetComponentImpl{
		config:             config,
		repoComponent:      repoComponent,
		tagStore:           stores.Tag,
		datasetStore:       stores.Dataset,
		repoStore:          stores.Repo,
		namespaceStore:     stores.Namespace,
		userStore:          stores.User,
		sensitiveComponent: sensitiveComponent,
		gitServer:          gitServer,
		userLikesStore:     stores.UserLikes,
		userSvcClient:      userSvcClient,
		recomStore:         stores.Recom,
		lfsMetaObjectStore: stores.LfsMetaObject,
	}
}

var DatasetComponentSet = wire.NewSet(NewTestDatasetComponent)

func NewTestCodeComponent(config *config.Config, stores *tests.MockStores, repoComponent RepoComponent, userSvcClient rpc.UserSvcClient, gitServer gitserver.GitServer) *codeComponentImpl {
	return &codeComponentImpl{
		config:         config,
		repoComponent:  repoComponent,
		codeStore:      stores.Code,
		repoStore:      stores.Repo,
		templateStore:  stores.AgentTemplate,
		userLikesStore: stores.UserLikes,
		gitServer:      gitServer,
		userSvcClient:  userSvcClient,
		recomStore:     stores.Recom,
	}
}

func NewTestSkillComponent(config *config.Config, stores *tests.MockStores, repoComponent RepoComponent, userSvcClient rpc.UserSvcClient, gitServer gitserver.GitServer, s3Client s3.Client) *skillComponentImpl {
	return &skillComponentImpl{
		config:            config,
		repoComponent:     repoComponent,
		skillStore:        stores.Skill,
		repoStore:         stores.Repo,
		userLikesStore:    stores.UserLikes,
		gitServer:         gitServer,
		userSvcClient:     userSvcClient,
		recomStore:        stores.Recom,
		s3Client:          s3Client,
		skillVersionStore: stores.SkillVersion,
	}
}

var CodeComponentSet = wire.NewSet(NewTestCodeComponent)
var SkillComponentSet = wire.NewSet(NewTestSkillComponent)

func NewTestMultiSyncComponent(config *config.Config, stores *tests.MockStores, gitServer gitserver.GitServer, authorizer rebac.Authorizer) *multiSyncComponentImpl {
	return &multiSyncComponentImpl{
		multiSyncStore:   stores.MultiSync,
		repoStore:        stores.Repo,
		modelStore:       stores.Model,
		datasetStore:     stores.Dataset,
		namespaceStore:   stores.Namespace,
		userStore:        stores.User,
		recomStore:       stores.Recom,
		syncVersionStore: stores.SyncVersion,
		tagStore:         stores.Tag,
		fileStore:        stores.File,
		codeStore:        stores.Code,
		promptStore:      stores.Prompt,
		mcpStore:         stores.MCPServerStore,
		skillStore:       stores.Skill,
		metadataStore:    stores.Metadata,
		gitServer:        gitServer,
		rebac:            authorizer,
	}
}

var MultiSyncComponentSet = wire.NewSet(NewTestMultiSyncComponent)

func NewTestInternalComponent(config *config.Config, stores *tests.MockStores, repoComponent RepoComponent, gitServer gitserver.GitServer, dvClient dataviewer.DataviewerClient, checker checker.GitCallbackChecker) *internalComponentImpl {
	i := &internalComponentImpl{
		config:         config,
		sshKeyStore:    stores.SSH,
		repoStore:      stores.Repo,
		namespaceStore: stores.Namespace,
		repoComponent:  repoComponent,
		gitServer:      gitServer,
		dataviewer:     dvClient,
	}
	i.callbackCheckers = append(i.callbackCheckers, checker)
	return i
}

var InternalComponentSet = wire.NewSet(NewTestInternalComponent)

func NewTestPullRequestComponent(config *config.Config, stores *tests.MockStores, repoComponent RepoComponent, gitServer gitserver.GitServer) *pullRequestComponentImpl {
	return &pullRequestComponentImpl{
		pullRequestStore:     stores.PullRequest,
		protectedBranchStore: stores.ProtectedBranch,
		repoStore:            stores.Repo,
		userStore:            stores.User,
		gitServer:            gitServer,
		repoComponent:        repoComponent,
	}
}

var PullRequestComponentSet = wire.NewSet(NewTestPullRequestComponent)

func NewTestMirrorSourceComponent(config *config.Config, stores *tests.MockStores) *mirrorSourceComponentImpl {
	return &mirrorSourceComponentImpl{
		mirrorSourceStore: stores.MirrorSource,
		userStore:         stores.User,
	}
}

var MirrorSourceComponentSet = wire.NewSet(NewTestMirrorSourceComponent)

var SpaceResourceComponentSet = wire.NewSet(NewTestSpaceResourceComponent)

func NewTestTagComponent(config *config.Config, stores *tests.MockStores, sensitiveChecker rpc.ModerationSvcClient) *tagComponentImpl {
	return &tagComponentImpl{
		tagStore:         stores.Tag,
		repoStore:        stores.Repo,
		sensitiveChecker: sensitiveChecker,
		userStore:        stores.User,
	}
}

var TagComponentSet = wire.NewSet(NewTestTagComponent)

func NewTestRecomComponent(config *config.Config, stores *tests.MockStores, gitServer gitserver.GitServer) *recomComponentImpl {
	return &recomComponentImpl{
		recomStore: stores.Recom,
		userStore:  stores.User,
		repoStore:  stores.Repo,
		gitServer:  gitServer,
	}
}

var RecomComponentSet = wire.NewSet(NewTestRecomComponent)

func NewTestSpaceSdkComponent(config *config.Config, stores *tests.MockStores) *spaceSdkComponentImpl {
	return &spaceSdkComponentImpl{
		spaceSdkStore: stores.SpaceSdk,
	}
}

var SpaceSdkComponentSet = wire.NewSet(NewTestSpaceSdkComponent)

func NewTestTelemetryComponent(config *config.Config, stores *tests.MockStores) *telemetryComponentImpl {
	return &telemetryComponentImpl{
		telemetryStore: stores.Telemetry,
		userStore:      stores.User,
		repoStore:      stores.Repo,
	}
}

var TelemetryComponentSet = wire.NewSet(NewTestTelemetryComponent)

func NewTestClusterComponent(config *config.Config, deployer deploy.Deployer, stores *tests.MockStores) *clusterComponentImpl {
	return &clusterComponentImpl{
		deployer:        deployer,
		clusterStore:    stores.ClusterInfo,
		deployTaskStore: stores.DeployTask,
		resStore:        stores.SpaceResource,
		workflowStore:   stores.Workflow,
		namespaceStore:  stores.Namespace,
		config:          config,
	}
}

var ClusterComponentSet = wire.NewSet(NewTestClusterComponent)

func NewTestEvaluationComponent(
	config *config.Config,
	stores *tests.MockStores,
	deployer deploy.Deployer,
	accountingComponent AccountingComponent,
	repoComponent RepoComponent,
	userSvcClient rpc.UserSvcClient,
	gitServer gitserver.GitServer,
) *evaluationComponentImpl {
	return &evaluationComponentImpl{
		deployer:              deployer,
		userStore:             stores.User,
		modelStore:            stores.Model,
		datasetStore:          stores.Dataset,
		mirrorStore:           stores.Mirror,
		repoStore:             stores.Repo,
		spaceResourceStore:    stores.SpaceResource,
		tokenStore:            stores.AccessToken,
		workflowStore:         stores.Workflow,
		runtimeFrameworkStore: stores.RuntimeFramework,
		config:                config,
		accountingComponent:   accountingComponent,
		repoComponent:         repoComponent,
		userSvcClient:         userSvcClient,
		clusterStore:          stores.ClusterInfo,
		git:                   gitServer,
	}
}

var EvaluationComponentSet = wire.NewSet(NewTestEvaluationComponent)

func NewTestHFDatasetComponent(config *config.Config, stores *tests.MockStores, repoComponent RepoComponent, gitServer gitserver.GitServer) *hFDatasetComponentImpl {
	return &hFDatasetComponentImpl{
		repoComponent: repoComponent,
		tagStore:      stores.Tag,
		datasetStore:  stores.Dataset,
		repoStore:     stores.Repo,
		gitServer:     gitServer,
	}
}

var HFDatasetComponentSet = wire.NewSet(NewTestHFDatasetComponent)

func NewTestRepoFileComponent(config *config.Config, stores *tests.MockStores, gitServer gitserver.GitServer) *repoFileComponentImpl {
	return &repoFileComponentImpl{
		repoFileStore: stores.RepoFile,
		repoStore:     stores.Repo,
		gitServer:     gitServer,
	}
}

var RepoFileComponentSet = wire.NewSet(NewTestRepoFileComponent)

func NewTestSensitiveComponent(config *config.Config, checker rpc.ModerationSvcClient) *sensitiveComponentImpl {
	return &sensitiveComponentImpl{
		checker: checker,
	}
}

var SensitiveComponentSet = wire.NewSet(NewTestSensitiveComponent)

func NewTestSSHKeyComponent(config *config.Config, stores *tests.MockStores, gitServer gitserver.GitServer) *sSHKeyComponentImpl {
	return &sSHKeyComponentImpl{
		sshKeyStore: stores.SSH,
		userStore:   stores.User,
		gitServer:   gitServer,
	}
}

var SSHKeyComponentSet = wire.NewSet(NewTestSSHKeyComponent)

func NewTestListComponent(config *config.Config, stores *tests.MockStores) *listComponentImpl {
	return &listComponentImpl{
		modelStore:   stores.Model,
		datasetStore: stores.Dataset,
		spaceStore:   stores.Space,
	}
}

var ListComponentSet = wire.NewSet(NewTestListComponent)

func NewTestSyncClientSettingComponent(config *config.Config, stores *tests.MockStores) *syncClientSettingComponentImpl {
	return &syncClientSettingComponentImpl{
		settingStore: stores.SyncClientSetting,
		userStore:    stores.User,
	}
}

var SyncClientSettingComponentSet = wire.NewSet(NewTestSyncClientSettingComponent)

func NewTestEventComponent(config *config.Config, stores *tests.MockStores) *eventComponentImpl {
	return &eventComponentImpl{
		eventStore: stores.Event,
	}
}

var EventComponentSet = wire.NewSet(NewTestEventComponent)

func NewTestLicenseComponent(config *config.Config, stores *tests.MockStores, keysReader rsa.KeysReader) *licenseComponentImpl {
	return &licenseComponentImpl{
		publicKeyFile:  "publickey.pem",
		privateKeyFile: "privatekey.pem",
		userStore:      stores.User,
		licenseStore:   stores.License,
		keysReader:     keysReader,
	}
}

var LicenseComponentSet = wire.NewSet(NewTestLicenseComponent)

func NewTestImportComponent(config *config.Config, stores *tests.MockStores, importer importer.Importer) *importComponentImpl {
	return &importComponentImpl{
		userStore: stores.User,
		repoStore: stores.Repo,
		importer:  importer,
	}
}

var ImportComponentSet = wire.NewSet(NewTestImportComponent)

func NewTestSpaceTemplateComponent(config *config.Config, stores *tests.MockStores) *spaceTemplateComponentImpl {
	return &spaceTemplateComponentImpl{
		spaceTemplateStore: stores.SpaceTemplate,
	}
}

var SpaceTemplateComponentSet = wire.NewSet(NewTestSpaceTemplateComponent)

func NewTestRuleComponent(config *config.Config, stores *tests.MockStores) *ruleComponentImpl {
	return &ruleComponentImpl{
		ruleStore: stores.RuleStore,
	}
}

var RuleComponentSet = wire.NewSet(NewTestRuleComponent)

func NewTestMCPServerComponent(config *config.Config, stores *tests.MockStores, rpcUser rpc.UserSvcClient, repoComponent RepoComponent, gitServer gitserver.GitServer, authorizer rebac.Authorizer) *mcpServerComponentImpl {
	return &mcpServerComponentImpl{
		config:             config,
		repoComponent:      repoComponent,
		repoStore:          stores.Repo,
		orgStore:           stores.Org,
		gitServer:          gitServer,
		userSvcClient:      rpcUser,
		mcpServerStore:     stores.MCPServerStore,
		userLikesStore:     stores.UserLikes,
		recomStore:         stores.Recom,
		spaceResourceStore: stores.SpaceResource,
		namespaceStore:     stores.Namespace,
		rebac:              authorizer,
	}
}

var MCPServerComponentSet = wire.NewSet(NewTestMCPServerComponent)

func NewTestMCPScannerComponent(config *config.Config, stores *tests.MockStores, gitServer gitserver.GitServer) *mcpScannerComponentImpl {
	return &mcpScannerComponentImpl{
		llmConfigStore: stores.LLMConfig,
		promptStore:    stores.PromptPrefix,
		gitServer:      gitServer,
	}
}

var MCPScannerComponentSet = wire.NewSet(NewTestMCPScannerComponent)

func NewTestStatComponent(config *config.Config, stores *tests.MockStores, rpcUser rpc.UserSvcClient, repoComponent RepoComponent, gitServer gitserver.GitServer) *statComponentImpl {
	return &statComponentImpl{
		config:          config,
		statSnapStore:   stores.StatSnapStore,
		deployTaskStore: stores.DeployTask,
	}
}

var StatComponentTestSet = wire.NewSet(NewTestStatComponent)

func NewTestLLMServiceComponent(config *config.Config, stores *tests.MockStores) *llmServiceComponentImpl {
	return &llmServiceComponentImpl{
		llmConfigStore:    stores.LLMConfig,
		promptPrefixStore: stores.PromptPrefix,
		sampleRegistry:    sample.NewDefaultRegistry(),
		aigatewayClient: rpc.NewHttpClient(
			config.InternalAIGatewayURL(),
			rpc.AuthWithApiKey(config.APIToken),
		),
	}
}

var LLMServiceComponentTestSet = wire.NewSet(NewTestLLMServiceComponent)

func NewTestNotebookComponent(
	stores *tests.MockStores,
	repoComponent RepoComponent,
	deployer deploy.Deployer,
) *notebookComponentImpl {
	return &notebookComponentImpl{
		userStore:              stores.User,
		repoComponent:          repoComponent,
		deployer:               deployer,
		deployTaskStore:        stores.DeployTask,
		spaceResourceStore:     stores.SpaceResource,
		runtimeFrameworksStore: stores.RuntimeFramework,
	}
}

var NotebookComponentSet = wire.NewSet(NewTestNotebookComponent)

func NewTestXnetComponent(
	stores *tests.MockStores,
	xnetClient rpc.XnetSvcClient,
	repoComp RepoComponent,
) *XnetComponentImpl {
	return &XnetComponentImpl{
		repoStore:      stores.Repo,
		xnetClient:     xnetClient,
		userStore:      stores.User,
		namespaceStore: stores.Namespace,
		repoComp:       repoComp,
	}
}

var XnetComponentSet = wire.NewSet(NewTestXnetComponent)
