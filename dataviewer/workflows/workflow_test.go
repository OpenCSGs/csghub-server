package workflows

import (
	"testing"
	"time"

	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
	"go.temporal.io/sdk/workflow"
	mock_temporal "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/temporal"
	mock_activity "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/dataviewer/workflows"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	dvCom "opencsg.com/csghub-server/dataviewer/common"
)

// workflowTestDeadlockDetectionTimeout relaxes the temporal test environment's
// 1s deadlock detection: on a heavily loaded machine (go test ./...) the
// workflow goroutine can be starved past the default and falsely fail with
// [TMPRL1101] Potential deadlock detected.
const workflowTestDeadlockDetectionTimeout = time.Minute

type workflowTester struct {
	env   *testsuite.TestWorkflowEnvironment
	mocks struct {
		mockact *mock_activity.MockDataViewerActivity
	}
}

func newWorkflowTester(t *testing.T) (*workflowTester, error) {
	suite := testsuite.WorkflowTestSuite{}
	tester := &workflowTester{
		env: suite.NewTestWorkflowEnvironment(),
	}
	tester.env.SetWorkerOptions(worker.Options{
		EnableSessionWorker:      true,
		DeadlockDetectionTimeout: workflowTestDeadlockDetectionTimeout,
	})

	mockact := mock_activity.NewMockDataViewerActivity(t)
	tester.mocks.mockact = mockact

	cfg, err := config.LoadConfig()
	require.Nil(t, err)

	mtc := mock_temporal.NewMockClient(t)
	mtc.EXPECT().NewWorker(dvCom.TaskQueueDataViewerDatasetUpdate, mock.Anything).Return(tester.env)
	mtc.EXPECT().Start().Return(nil)

	err = BuildDataViewerRunWorker(mtc, cfg, mockact)

	if err != nil {
		return nil, err
	}

	return tester, nil
}

func TestWorkflow_DataviewerWorkflow(t *testing.T) {
	testConversion := func(t *testing.T, card dvCom.CardData, files dvCom.RepoFilesClass, format dvCom.RepoDataType, version workflow.Version) {
		tester, err := newWorkflowTester(t)
		require.NoError(t, err)

		if version == workflow.DefaultVersion {
			tester.env.OnGetVersion("dataviewer-declared-format", workflow.DefaultVersion, 1).Return(version).Once()
		}

		cfg, err := config.LoadConfig()
		require.Nil(t, err)

		req := types.UpdateViewerReq{
			Namespace: "test",
			Name:      "test",
			Branch:    "test",
			RepoType:  types.DatasetRepo,
		}

		tester.mocks.mockact.EXPECT().BeginViewerJob(mock.Anything).Return(nil)
		tester.mocks.mockact.EXPECT().GetCardFromReadme(mock.Anything, req).Return(&card, nil)
		tester.mocks.mockact.EXPECT().ScanRepoFiles(mock.Anything,
			dvCom.ScanRepoFileReq{
				Req:              req,
				ConvertLimitSize: cfg.DataViewer.ConvertLimitSize,
				MaxFileNum:       cfg.DataViewer.ScanFileNumLimit,
			}).Return(&files, nil)
		tester.mocks.mockact.EXPECT().DetermineCardData(mock.Anything, dvCom.DetermineCardReq{
			Card:         card,
			Class:        files,
			RepoDataType: format,
		}).Return(&dvCom.CardData{}, nil)

		tester.mocks.mockact.EXPECT().CheckIfNeedRebuild(mock.Anything, dvCom.CheckBuildReq{
			Req:  req,
			Card: dvCom.CardData{},
		}).Return(true, nil)

		tester.mocks.mockact.EXPECT().CreateParquetBranch(mock.Anything, req).Return(dvCom.ParquetBranch, nil)

		tester.mocks.mockact.EXPECT().DownloadSplitFiles(mock.Anything,
			dvCom.DownloadFileReq{
				Req:  req,
				Card: dvCom.CardData{},
			},
		).Return(&dvCom.DownloadCard{}, nil)

		tester.mocks.mockact.EXPECT().ConvertToParquetFiles(mock.Anything, dvCom.ConvertReq{
			Req:          req,
			DownloadCard: dvCom.DownloadCard{},
			RepoDataType: format,
		}).Return(nil)

		tester.mocks.mockact.EXPECT().UploadParquetFiles(mock.Anything, dvCom.UploadParquetReq{
			Req:          req,
			DownloadCard: dvCom.DownloadCard{},
			NewBranch:    dvCom.ParquetBranch,
		}).Return(&dvCom.CardData{}, nil)

		tester.mocks.mockact.EXPECT().UpdateCardData(mock.Anything, dvCom.UpdateCardReq{
			Req:            req,
			OriginCardData: card,
			FinalCardData:  dvCom.CardData{},
		}).Return(nil)

		tester.mocks.mockact.EXPECT().CleanUp(mock.Anything, req).Return(nil)

		tester.mocks.mockact.EXPECT().UpdateWorkflowStatus(mock.Anything, dvCom.UpdateWorkflowStatusReq{
			Req:                req,
			WorkflowErrMsg:     "",
			ShouldUpdateViewer: true,
		}).Return(nil)

		tester.env.ExecuteWorkflow(DataViewerUpdateWorkflow, dvCom.WorkflowUpdateParams{
			Req:    req,
			Config: cfg,
		})

		require.True(t, tester.env.IsWorkflowCompleted())
		require.NoError(t, tester.env.GetWorkflowError())
	}

	files := dvCom.RepoFilesClass{
		JsonlFiles: map[string]*dvCom.RepoFile{
			"metadata.json": {File: &types.File{Path: "metadata.json", Size: 127}},
		},
		CsvFiles: map[string]*dvCom.RepoFile{
			"train.csv": {File: &types.File{Path: "train.csv", Size: 1024}},
		},
	}
	for _, tc := range []struct {
		name    string
		path    interface{}
		format  dvCom.RepoDataType
		version workflow.Version
	}{
		{"undeclared format priority", nil, RepoJsonData, 1},
		{"declared CSV with JSON metadata", "train.csv", RepoCsvData, 1},
		{"declared CSV glob", "*.csv", RepoCsvData, 1},
		{"invalid declared path", true, RepoJsonData, 1},
		{"missing declared path", "missing.csv", RepoJsonData, 1},
		{"legacy format priority", "train.csv", RepoJsonData, workflow.DefaultVersion},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var card dvCom.CardData
			if tc.path != nil {
				card.Configs = []dvCom.ConfigData{{
					ConfigName: "default",
					DataFiles:  []dvCom.DataFiles{{Split: "train", Path: tc.path}},
				}}
			}
			testConversion(t, card, files, tc.format, tc.version)
		})
	}

	t.Run("parquet", func(t *testing.T) {
		tester, err := newWorkflowTester(t)
		require.NoError(t, err)

		cfg, err := config.LoadConfig()
		require.Nil(t, err)

		req := types.UpdateViewerReq{
			Namespace: "test",
			Name:      "test",
			Branch:    "test",
			RepoType:  types.DatasetRepo,
		}

		tester.mocks.mockact.EXPECT().BeginViewerJob(mock.Anything).Return(nil)
		tester.mocks.mockact.EXPECT().GetCardFromReadme(mock.Anything, req).Return(&dvCom.CardData{}, nil)
		tester.mocks.mockact.EXPECT().ScanRepoFiles(mock.Anything,
			dvCom.ScanRepoFileReq{
				Req:              req,
				ConvertLimitSize: cfg.DataViewer.ConvertLimitSize,
				MaxFileNum:       cfg.DataViewer.ScanFileNumLimit,
			}).Return(&dvCom.RepoFilesClass{
			ParquetFiles: map[string]*dvCom.RepoFile{
				"test": {
					File: &types.File{
						Path: "test",
						Size: 1024,
					},
				},
			},
		}, nil)
		tester.mocks.mockact.EXPECT().DetermineCardData(mock.Anything,
			dvCom.DetermineCardReq{
				Card: dvCom.CardData{},
				Class: dvCom.RepoFilesClass{
					ParquetFiles: map[string]*dvCom.RepoFile{
						"test": {
							File: &types.File{
								Path: "test",
								Size: 1024,
							},
						},
					},
				},
				RepoDataType: RepoParquetData,
			}).Return(&dvCom.CardData{}, nil)

		tester.mocks.mockact.EXPECT().CheckIfNeedRebuild(mock.Anything, dvCom.CheckBuildReq{
			Req:  req,
			Card: dvCom.CardData{},
		}).Return(true, nil)

		tester.mocks.mockact.EXPECT().CreateParquetBranch(mock.Anything, req).Return(dvCom.ParquetBranch, nil)

		tester.mocks.mockact.EXPECT().CopyParquetFiles(mock.Anything, dvCom.CopyParquetReq{
			Req:              req,
			ComputedCardData: dvCom.CardData{},
			NewBranch:        dvCom.ParquetBranch,
		}).Return(&dvCom.CardData{}, nil)

		tester.mocks.mockact.EXPECT().UpdateCardData(mock.Anything, dvCom.UpdateCardReq{
			Req:            req,
			OriginCardData: dvCom.CardData{},
			FinalCardData:  dvCom.CardData{},
		}).Return(nil)

		tester.mocks.mockact.EXPECT().CleanUp(mock.Anything, req).Return(nil)

		tester.mocks.mockact.EXPECT().UpdateWorkflowStatus(mock.Anything, dvCom.UpdateWorkflowStatusReq{
			Req:                req,
			WorkflowErrMsg:     "",
			ShouldUpdateViewer: true,
		}).Return(nil)

		tester.env.ExecuteWorkflow(DataViewerUpdateWorkflow, dvCom.WorkflowUpdateParams{
			Req:    req,
			Config: cfg,
		})

		require.True(t, tester.env.IsWorkflowCompleted())
		require.NoError(t, tester.env.GetWorkflowError())
	})

	t.Run("no convertible files/cleanup old data", func(t *testing.T) {
		tester, err := newWorkflowTester(t)
		require.NoError(t, err)

		cfg, err := config.LoadConfig()
		require.Nil(t, err)

		req := types.UpdateViewerReq{
			Namespace: "test",
			Name:      "test",
			Branch:    "test",
			RepoType:  types.DatasetRepo,
		}

		tester.mocks.mockact.EXPECT().BeginViewerJob(mock.Anything).Return(nil)
		tester.mocks.mockact.EXPECT().GetCardFromReadme(mock.Anything, req).Return(&dvCom.CardData{}, nil)
		tester.mocks.mockact.EXPECT().ScanRepoFiles(mock.Anything,
			dvCom.ScanRepoFileReq{
				Req:              req,
				ConvertLimitSize: cfg.DataViewer.ConvertLimitSize,
				MaxFileNum:       cfg.DataViewer.ScanFileNumLimit,
			}).Return(&dvCom.RepoFilesClass{
			AllFiles:     map[string]*dvCom.RepoFile{},
			ParquetFiles: map[string]*dvCom.RepoFile{},
			JsonlFiles:   map[string]*dvCom.RepoFile{},
			CsvFiles:     map[string]*dvCom.RepoFile{},
		}, nil)

		// DetermineCardData returns nil card (Configs == nil) when no scope files found
		tester.mocks.mockact.EXPECT().DetermineCardData(mock.Anything,
			dvCom.DetermineCardReq{
				Card: dvCom.CardData{},
				Class: dvCom.RepoFilesClass{
					AllFiles:     map[string]*dvCom.RepoFile{},
					ParquetFiles: map[string]*dvCom.RepoFile{},
					JsonlFiles:   map[string]*dvCom.RepoFile{},
					CsvFiles:     map[string]*dvCom.RepoFile{},
				},
				RepoDataType: "",
			},
		).Return(nil, nil)

		// Activity: cleanup old viewer data
		tester.mocks.mockact.EXPECT().CleanupOldViewerData(mock.Anything, req).Return(nil)

		// Update workflow status: success, should update viewer
		tester.mocks.mockact.EXPECT().UpdateWorkflowStatus(mock.Anything, dvCom.UpdateWorkflowStatusReq{
			Req:                req,
			WorkflowErrMsg:     "",
			ShouldUpdateViewer: true,
		}).Return(nil)

		tester.env.ExecuteWorkflow(DataViewerUpdateWorkflow, dvCom.WorkflowUpdateParams{
			Req:    req,
			Config: cfg,
		})

		require.True(t, tester.env.IsWorkflowCompleted())
		require.NoError(t, tester.env.GetWorkflowError())
	})
}
