package workflows

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/mcuadros/go-defaults"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.temporal.io/sdk/testsuite"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/parquet"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/builder/store/s3"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	dvCom "opencsg.com/csghub-server/dataviewer/common"

	mockGit "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/git/gitserver"
	mockdb "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/database"
	mockS3 "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/builder/store/s3"
)

func NewTestDataViewerActivity(cfg *config.Config, gs gitserver.GitServer, s3Client s3.Client, viewerStore database.DataviewerStore) (DataViewerActivity, error) {
	return &dataViewerActivityImpl{
		gitServer:   gs,
		s3Client:    s3Client,
		cfg:         cfg,
		viewerStore: viewerStore,
	}, nil
}

func TestActivity_GetCardFromReadme(t *testing.T) {
	ctx := context.TODO()

	config := &config.Config{}
	dvstore := mockdb.NewMockDataviewerStore(t)
	mockGitServer := mockGit.NewMockGitServer(t)
	s3Client := mockS3.NewMockClient(t)

	req := types.UpdateViewerReq{
		Namespace: "testns",
		Name:      "testname",
		Branch:    "main",
		RepoType:  types.DatasetRepo,
		RepoID:    int64(1),
	}

	// configs:
	// - config_name: "foo"
	//   data_files:
	//   - split: train
	// 	   path: foo/..
	// - config_name: "bar"
	//   data_files:
	//   - split: train
	// 	   path: bar/..

	mockGitServer.EXPECT().GetRepoFileContents(mock.Anything, gitserver.GetRepoInfoByPathReq{
		Namespace: req.Namespace,
		Name:      req.Name,
		Ref:       req.Branch,
		Path:      types.REPOCARD_FILENAME,
		RepoType:  req.RepoType,
	}).Return(&types.File{
		LfsRelativePath: "a/b",
		Content:         "LS0tCmNvbmZpZ3M6Ci0gY29uZmlnX25hbWU6ICJmb28iCiAgZGF0YV9maWxlczoKICAtIHNwbGl0OiB0cmFpbgogICAgcGF0aDogZm9vLy4qCi0gY29uZmlnX25hbWU6ICJiYXIiCiAgZGF0YV9maWxlczoKICAtIHNwbGl0OiB0cmFpbgpwYXRoOiBiYXIvLioKLS0tCg==",
	}, nil)

	dvActivity, err := NewTestDataViewerActivity(config, mockGitServer, s3Client, dvstore)
	require.Nil(t, err)

	card, err := dvActivity.GetCardFromReadme(ctx, req)
	require.Nil(t, err)
	require.NotNil(t, card)
	require.Equal(t, "foo", card.Configs[0].ConfigName)
	require.Equal(t, "bar", card.Configs[1].ConfigName)
}

func TestActivity_ScanRepoFiles(t *testing.T) {
	ctx := context.TODO()

	config := &config.Config{}
	defaults.SetDefaults(config)

	dvstore := mockdb.NewMockDataviewerStore(t)
	mockGitServer := mockGit.NewMockGitServer(t)
	s3Client := mockS3.NewMockClient(t)

	req := types.UpdateViewerReq{
		Namespace: "testns",
		Name:      "testname",
		Branch:    "main",
		RepoType:  types.DatasetRepo,
		RepoID:    int64(1),
	}

	mockGitServer.EXPECT().GetTree(mock.Anything, types.GetTreeRequest{
		Namespace: req.Namespace,
		Name:      req.Name,
		Ref:       req.Branch,
		RepoType:  req.RepoType,
		Limit:     500,
		Recursive: true,
	}).Return(
		&types.GetRepoFileTreeResp{
			Files: []*types.File{
				{Name: "foobar.parquet", Path: "foo/foobar.parquet"},
			}}, nil,
	)

	dvActivity, err := NewTestDataViewerActivity(config, mockGitServer, s3Client, dvstore)
	require.Nil(t, err)

	cls, err := dvActivity.ScanRepoFiles(ctx, dvCom.ScanRepoFileReq{
		Req:              req,
		ConvertLimitSize: config.DataViewer.ConvertLimitSize,
		MaxFileNum:       config.DataViewer.ScanFileNumLimit,
	})
	require.Nil(t, err)
	require.NotNil(t, cls)
	require.Equal(t, 1, len(cls.AllFiles))
	require.Equal(t, 1, len(cls.ParquetFiles))
	require.Equal(t, 0, len(cls.JsonlFiles))
	require.Equal(t, 0, len(cls.CsvFiles))
}

func TestActivity_DetermineCardData(t *testing.T) {
	ctx := context.TODO()

	config := &config.Config{}
	dvstore := mockdb.NewMockDataviewerStore(t)
	mockGitServer := mockGit.NewMockGitServer(t)
	s3Client := mockS3.NewMockClient(t)

	card := dvCom.CardData{}

	repoFileClass := dvCom.RepoFilesClass{
		AllFiles: map[string]*dvCom.RepoFile{
			"foo.parquet": {
				File: &types.File{
					Name: "foo.parquet",
					Path: "train/foo.parquet",
				},
			},
		},
		ParquetFiles: map[string]*dvCom.RepoFile{
			"foo.parquet": {
				File: &types.File{
					Name: "foo.parquet",
					Path: "train/foo.parquet",
				},
			},
		},
		JsonlFiles: map[string]*dvCom.RepoFile{},
		CsvFiles:   map[string]*dvCom.RepoFile{},
	}

	dvActivity, err := NewTestDataViewerActivity(config, mockGitServer, s3Client, dvstore)
	require.Nil(t, err)

	res, err := dvActivity.DetermineCardData(ctx,
		dvCom.DetermineCardReq{
			Card:         card,
			Class:        repoFileClass,
			RepoDataType: RepoParquetData,
		})
	require.Nil(t, err)
	require.NotNil(t, res)
	require.Equal(t, 1, len(res.Configs))
	require.Equal(t, "default", res.Configs[0].ConfigName)
}

func TestActivity_CheckIfNeedRebuild(t *testing.T) {
	ctx := context.TODO()

	config := &config.Config{}
	dvstore := mockdb.NewMockDataviewerStore(t)
	mockGitServer := mockGit.NewMockGitServer(t)
	s3Client := mockS3.NewMockClient(t)

	req := types.UpdateViewerReq{
		Namespace: "testns",
		Name:      "testname",
		Branch:    "main",
		RepoType:  types.DatasetRepo,
		RepoID:    int64(1),
	}

	card := dvCom.CardData{
		Configs: []dvCom.ConfigData{
			{
				ConfigName: "default",
				DataFiles: []dvCom.DataFiles{
					{
						Split: "train",
						Path:  "train/foo.parquet",
					},
				},
			},
		},
		DatasetInfos: []dvCom.DatasetInfo{
			{
				ConfigName: "default",
				Splits: []dvCom.Split{
					{
						Name: "train",
						Origins: []dvCom.FileObject{
							{
								RepoFile:   "foo.parquet",
								LastCommit: "abcdefg",
							},
						},
					},
				},
			},
		},
	}

	dvstore.EXPECT().GetViewerByRepoID(ctx, int64(1)).Return(&database.Dataviewer{
		DataviewerJob: &database.DataviewerJob{
			CardMD5: "123456",
		},
	}, nil)

	dvActivity, err := NewTestDataViewerActivity(config, mockGitServer, s3Client, dvstore)
	require.Nil(t, err)

	res, err := dvActivity.CheckIfNeedRebuild(ctx,
		dvCom.CheckBuildReq{
			Req:  req,
			Card: card,
		})
	require.Nil(t, err)
	require.True(t, res)
}

func TestActivity_CreateParquetBranch(t *testing.T) {
	ctx := context.TODO()

	config := &config.Config{}
	dvstore := mockdb.NewMockDataviewerStore(t)
	mockGitServer := mockGit.NewMockGitServer(t)
	s3Client := mockS3.NewMockClient(t)

	dvActivity, err := NewTestDataViewerActivity(config, mockGitServer, s3Client, dvstore)
	require.Nil(t, err)

	req := types.UpdateViewerReq{
		Namespace: "testns",
		Name:      "testname",
		Branch:    "main",
		RepoType:  types.DatasetRepo,
		RepoID:    int64(1),
	}

	mockGitServer.EXPECT().GetRepoBranchByName(ctx, gitserver.GetBranchReq{
		Namespace: req.Namespace,
		Name:      req.Name,
		Ref:       dvCom.ParquetBranch,
		RepoType:  req.RepoType,
	},
	).Return(nil, nil)

	mockGitServer.EXPECT().RepositoryExists(ctx, gitserver.CheckRepoReq{
		RepoType:  types.RepositoryType(config.RepoTemplate.EmptyRepoType),
		Namespace: config.RepoTemplate.EmptyNameSpace,
		Name:      config.RepoTemplate.EmptyRepoName,
	}).Return(true, nil)

	mockGitServer.EXPECT().GetRepoLastCommit(ctx, gitserver.GetRepoLastCommitReq{
		Namespace: config.RepoTemplate.EmptyNameSpace,
		Name:      config.RepoTemplate.EmptyRepoName,
		RepoType:  types.RepositoryType(config.RepoTemplate.EmptyRepoType),
		Ref:       types.MainBranch,
	}).Return(&types.Commit{}, nil)

	mockGitServer.EXPECT().UpdateRepoFile(&types.UpdateFileReq{
		Username:    GitDefaultUserName,
		Email:       GitDefaultUserEmail,
		Message:     "update gitattributes file in new branch refs-convert-parquet",
		Content:     base64.StdEncoding.EncodeToString([]byte(types.DatasetGitattributesContent)),
		NewBranch:   dvCom.ParquetBranch,
		Branch:      dvCom.ParquetBranch,
		Namespace:   req.Namespace,
		Name:        req.Name,
		FilePath:    types.GitattributesFileName,
		RepoType:    req.RepoType,
		StartBranch: "main",
	}).Return(nil)

	res, err := dvActivity.CreateParquetBranch(ctx, req)
	require.Nil(t, err)
	require.Equal(t, dvCom.ParquetBranch, res)
}

func TestActivity_CalcStatistics(t *testing.T) {
	config := &config.Config{}
	dvstore := mockdb.NewMockDataviewerStore(t)
	mockGitServer := mockGit.NewMockGitServer(t)
	s3Client := mockS3.NewMockClient(t)

	dvActivity, err := NewTestDataViewerActivity(config, mockGitServer, s3Client, dvstore)
	require.Nil(t, err)

	t.Run("basic statistics calculation", func(t *testing.T) {
		cardReq := &dvCom.UpdateCardReq{
			FinalCardData: dvCom.CardData{
				DatasetInfos: []dvCom.DatasetInfo{
					{
						ConfigName: "config1",
						Splits: []dvCom.Split{
							{
								Name:        "train",
								NumExamples: 1000,
								Files: []dvCom.FileObject{
									{Size: 1024},
									{Size: 2048},
								},
								Origins: []dvCom.FileObject{
									{DownloadSize: 4096},
									{DownloadSize: 8192},
								},
							},
							{
								Name:        "test",
								NumExamples: 500,
								Files: []dvCom.FileObject{
									{Size: 512},
								},
								Origins: []dvCom.FileObject{
									{DownloadSize: 1024},
								},
							},
						},
					},
					{
						ConfigName: "config2",
						Splits: []dvCom.Split{
							{
								Name:        "validation",
								NumExamples: 300,
								Files: []dvCom.FileObject{
									{Size: 256},
									{Size: 128},
								},
								Origins: []dvCom.FileObject{
									{DownloadSize: 512},
									{DownloadSize: 256},
								},
							},
						},
					},
				},
			},
		}

		dvActivity.CalcStatistics(cardReq)

		require.Equal(t, int64(1800), cardReq.FinalCardData.Rows_Num)         // 1000 + 500 + 300
		require.Equal(t, int64(3968), cardReq.FinalCardData.Converted_Size)   // 1024+2048+512+256+128
		require.Equal(t, int64(14080), cardReq.FinalCardData.Downloaded_Size) // 4096+8192+1024+512+256
	})

	t.Run("empty dataset", func(t *testing.T) {
		cardReq := &dvCom.UpdateCardReq{
			FinalCardData: dvCom.CardData{
				DatasetInfos: []dvCom.DatasetInfo{},
			},
		}

		dvActivity.CalcStatistics(cardReq)

		require.Equal(t, int64(0), cardReq.FinalCardData.Rows_Num)
		require.Equal(t, int64(0), cardReq.FinalCardData.Converted_Size)
		require.Equal(t, int64(0), cardReq.FinalCardData.Downloaded_Size)
	})

	t.Run("only files without origins", func(t *testing.T) {
		cardReq := &dvCom.UpdateCardReq{
			FinalCardData: dvCom.CardData{
				DatasetInfos: []dvCom.DatasetInfo{
					{
						ConfigName: "config1",
						Splits: []dvCom.Split{
							{
								Name:        "train",
								NumExamples: 100,
								Files: []dvCom.FileObject{
									{Size: 1024},
									{Size: 2048},
								},
								Origins: []dvCom.FileObject{},
							},
						},
					},
				},
			},
		}

		dvActivity.CalcStatistics(cardReq)

		require.Equal(t, int64(100), cardReq.FinalCardData.Rows_Num)
		require.Equal(t, int64(3072), cardReq.FinalCardData.Converted_Size) // 1024+2048
		require.Equal(t, int64(0), cardReq.FinalCardData.Downloaded_Size)
	})

	t.Run("only origins without files", func(t *testing.T) {
		cardReq := &dvCom.UpdateCardReq{
			FinalCardData: dvCom.CardData{
				DatasetInfos: []dvCom.DatasetInfo{
					{
						ConfigName: "config1",
						Splits: []dvCom.Split{
							{
								Name:        "train",
								NumExamples: 200,
								Files:       []dvCom.FileObject{},
								Origins: []dvCom.FileObject{
									{DownloadSize: 4096},
									{DownloadSize: 8192},
								},
							},
						},
					},
				},
			},
		}

		dvActivity.CalcStatistics(cardReq)

		require.Equal(t, int64(200), cardReq.FinalCardData.Rows_Num)
		require.Equal(t, int64(0), cardReq.FinalCardData.Converted_Size)
		require.Equal(t, int64(12288), cardReq.FinalCardData.Downloaded_Size)
	})

	t.Run("large numbers calculation", func(t *testing.T) {
		cardReq := &dvCom.UpdateCardReq{
			FinalCardData: dvCom.CardData{
				DatasetInfos: []dvCom.DatasetInfo{
					{
						ConfigName: "large_config",
						Splits: []dvCom.Split{
							{
								Name:        "train",
								NumExamples: 1000000,
								Files: []dvCom.FileObject{
									{Size: 1024 * 1024 * 1024}, // 1GB
									{Size: 512 * 1024 * 1024},  // 512MB
								},
								Origins: []dvCom.FileObject{
									{DownloadSize: 2 * 1024 * 1024 * 1024}, // 2GB
									{DownloadSize: 1 * 1024 * 1024 * 1024}, // 1GB
								},
							},
						},
					},
				},
			},
		}

		dvActivity.CalcStatistics(cardReq)

		expectedConvertedSize := int64(1024*1024*1024 + 512*1024*1024)     // 1GB + 512MB = 1.5GB
		expectedDownloadSize := int64(2*1024*1024*1024 + 1*1024*1024*1024) // 2GB + 1GB = 3GB

		require.Equal(t, int64(1000000), cardReq.FinalCardData.Rows_Num)
		require.Equal(t, expectedConvertedSize, cardReq.FinalCardData.Converted_Size)
		require.Equal(t, expectedDownloadSize, cardReq.FinalCardData.Downloaded_Size)
	})

	t.Run("complex scenario with multiple configs and splits", func(t *testing.T) {
		cardReq := &dvCom.UpdateCardReq{
			FinalCardData: dvCom.CardData{
				DatasetInfos: []dvCom.DatasetInfo{
					{
						ConfigName: "english",
						Splits: []dvCom.Split{
							{
								Name:        "train",
								NumExamples: 50000,
								Files: []dvCom.FileObject{
									{Size: 100 * 1024 * 1024}, // 100MB
								},
								Origins: []dvCom.FileObject{
									{DownloadSize: 200 * 1024 * 1024}, // 200MB
								},
							},
							{
								Name:        "test",
								NumExamples: 10000,
								Files: []dvCom.FileObject{
									{Size: 20 * 1024 * 1024}, // 20MB
								},
								Origins: []dvCom.FileObject{
									{DownloadSize: 40 * 1024 * 1024}, // 40MB
								},
							},
						},
					},
					{
						ConfigName: "chinese",
						Splits: []dvCom.Split{
							{
								Name:        "train",
								NumExamples: 80000,
								Files: []dvCom.FileObject{
									{Size: 150 * 1024 * 1024}, // 150MB
								},
								Origins: []dvCom.FileObject{
									{DownloadSize: 300 * 1024 * 1024}, // 300MB
								},
							},
							{
								Name:        "validation",
								NumExamples: 20000,
								Files: []dvCom.FileObject{
									{Size: 30 * 1024 * 1024}, // 30MB
								},
								Origins: []dvCom.FileObject{
									{DownloadSize: 60 * 1024 * 1024}, // 60MB
								},
							},
						},
					},
				},
			},
		}

		dvActivity.CalcStatistics(cardReq)

		expectedRows := int64(50000 + 10000 + 80000 + 20000)                // 160000
		expectedConvertedSize := int64((100 + 20 + 150 + 30) * 1024 * 1024) // 300MB
		expectedDownloadSize := int64((200 + 40 + 300 + 60) * 1024 * 1024)  // 600MB

		require.Equal(t, expectedRows, cardReq.FinalCardData.Rows_Num)
		require.Equal(t, expectedConvertedSize, cardReq.FinalCardData.Converted_Size)
		require.Equal(t, expectedDownloadSize, cardReq.FinalCardData.Downloaded_Size)
	})
}

func TestActivity_getExistingRepoFiles(t *testing.T) {
	ctx := context.TODO()
	cfg := &config.Config{}
	dvstore := mockdb.NewMockDataviewerStore(t)
	s3Client := mockS3.NewMockClient(t)
	req := types.UpdateViewerReq{
		Namespace: "ns",
		Name:      "name",
		RepoType:  types.DatasetRepo,
		Branch:    "refs-convert-parquet",
	}

	t.Run("empty paths skip git call", func(t *testing.T) {
		mockGitServer := mockGit.NewMockGitServer(t)
		dvActivity, err := NewTestDataViewerActivity(cfg, mockGitServer, s3Client, dvstore)
		require.Nil(t, err)

		existing, err := dvActivity.(*dataViewerActivityImpl).getExistingRepoFiles(ctx, req, nil)
		require.NoError(t, err)
		require.Empty(t, existing)
	})

	t.Run("returns existing paths", func(t *testing.T) {
		mockGitServer := mockGit.NewMockGitServer(t)
		paths := []string{"default/train/00000.parquet", "default/train/00001.parquet"}
		mockGitServer.EXPECT().GetFilesByRevisionAndPaths(ctx, gitserver.GetFilesByRevisionAndPathsReq{
			Namespace: req.Namespace,
			Name:      req.Name,
			RepoType:  req.RepoType,
			Revision:  req.Branch,
			Paths:     paths,
		}).Return([]*types.File{
			{Path: "default/train/00000.parquet"},
		}, nil)

		dvActivity, err := NewTestDataViewerActivity(cfg, mockGitServer, s3Client, dvstore)
		require.Nil(t, err)

		existing, err := dvActivity.(*dataViewerActivityImpl).getExistingRepoFiles(ctx, req, paths)
		require.NoError(t, err)
		require.Equal(t, "default/train/00000.parquet", existing["default/train/00000.parquet"])
		_, exists := existing["default/train/00001.parquet"]
		require.False(t, exists)
	})

	t.Run("returns git error", func(t *testing.T) {
		mockGitServer := mockGit.NewMockGitServer(t)
		paths := []string{"default/train/00000.parquet"}
		mockGitServer.EXPECT().GetFilesByRevisionAndPaths(ctx, gitserver.GetFilesByRevisionAndPathsReq{
			Namespace: req.Namespace,
			Name:      req.Name,
			RepoType:  req.RepoType,
			Revision:  req.Branch,
			Paths:     paths,
		}).Return(nil, errors.New("blob lookup failed"))

		dvActivity, err := NewTestDataViewerActivity(cfg, mockGitServer, s3Client, dvstore)
		require.Nil(t, err)

		existing, err := dvActivity.(*dataViewerActivityImpl).getExistingRepoFiles(ctx, req, paths)
		require.Error(t, err)
		require.Nil(t, existing)
		require.Contains(t, err.Error(), "files by paths")
	})
}

func TestActivity_GetCardFromReadme_RejectsUnsafePathSegments(t *testing.T) {
	req := types.UpdateViewerReq{
		Namespace: "testns",
		Name:      "testname",
		Branch:    "main",
		RepoType:  types.DatasetRepo,
		RepoID:    int64(1),
	}

	testCases := []struct {
		name       string
		configName string
		split      string
	}{
		{name: "config parent traversal", configName: "../evil", split: "train"},
		{name: "split separator", configName: "default", split: "train/test"},
		{name: "config absolute path", configName: "/tmp/evil", split: "train"},
		{name: "config overlong", configName: strings.Repeat("a", maxCardPathSegmentLength+1), split: "train"},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			dvstore := mockdb.NewMockDataviewerStore(t)
			mockGitServer := mockGit.NewMockGitServer(t)
			s3Client := mockS3.NewMockClient(t)

			content := fmt.Sprintf("---\nconfigs:\n- config_name: %q\n  data_files:\n  - split: %q\n    path: data/*\n---\n",
				testCase.configName, testCase.split)
			mockGitServer.EXPECT().GetRepoFileContents(mock.Anything, gitserver.GetRepoInfoByPathReq{
				Namespace: req.Namespace,
				Name:      req.Name,
				Ref:       req.Branch,
				Path:      types.REPOCARD_FILENAME,
				RepoType:  req.RepoType,
			}).Return(&types.File{
				Content: base64.StdEncoding.EncodeToString([]byte(content)),
			}, nil)

			dvActivity, err := NewTestDataViewerActivity(&config.Config{}, mockGitServer, s3Client, dvstore)
			require.NoError(t, err)

			card, err := dvActivity.GetCardFromReadme(context.TODO(), req)
			require.Error(t, err)
			require.Nil(t, card)
			require.ErrorContains(t, err, "invalid dataset card")
		})
	}
}

func TestActivity_DownloadSplitFiles_RejectsUnsafePathSegments(t *testing.T) {
	req := types.UpdateViewerReq{
		Namespace: "testns",
		Name:      "testname",
		Branch:    "main",
		RepoType:  types.DatasetRepo,
		RepoID:    int64(1),
	}

	testCases := []struct {
		name       string
		configName string
		split      string
		field      string
	}{
		{name: "config parent traversal", configName: "../evil", split: "train", field: "config_name"},
		{name: "config separator", configName: "foo/bar", split: "train", field: "config_name"},
		{name: "split parent traversal", configName: "default", split: "../evil", field: "split"},
		{name: "split separator", configName: "default", split: "train/test", field: "split"},
		{name: "split NUL byte", configName: "default", split: "train\x00test", field: "split"},
	}

	for _, testCase := range testCases {
		t.Run(testCase.name, func(t *testing.T) {
			cacheDir := t.TempDir()
			cfg := &config.Config{}
			cfg.DataViewer.CacheDir = cacheDir

			activity := &dataViewerActivityImpl{cfg: cfg}
			downloadCard, err := executeDownloadSplitFiles(t, activity, dvCom.DownloadFileReq{
				Req: req,
				Card: dvCom.CardData{
					DatasetInfos: []dvCom.DatasetInfo{
						{
							ConfigName: testCase.configName,
							Splits:     []dvCom.Split{{Name: testCase.split}},
						},
					},
				},
			})

			require.Error(t, err)
			require.Nil(t, downloadCard)
			require.ErrorContains(t, err, testCase.field)

			entries, readErr := os.ReadDir(cacheDir)
			require.NoError(t, readErr)
			require.Empty(t, entries, "invalid card must not create cache entries")
		})
	}
}

func TestActivity_DownloadSplitFiles_ValidPathsStayWithinCache(t *testing.T) {
	cacheDir := t.TempDir()
	cfg := &config.Config{}
	cfg.DataViewer.CacheDir = cacheDir
	activity := &dataViewerActivityImpl{cfg: cfg}

	req := types.UpdateViewerReq{
		Namespace: "testns",
		Name:      "testname",
		Branch:    "main",
		RepoType:  types.DatasetRepo,
		RepoID:    int64(1),
	}

	downloadCard, err := executeDownloadSplitFiles(t, activity, dvCom.DownloadFileReq{
		Req: req,
		Card: dvCom.CardData{
			DatasetInfos: []dvCom.DatasetInfo{
				{
					ConfigName: "default",
					Splits:     []dvCom.Split{{Name: "train"}},
				},
			},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, downloadCard)
	require.Len(t, downloadCard.Subsets, 1)
	require.Len(t, downloadCard.Subsets[0].Splits, 1)

	split := downloadCard.Subsets[0].Splits[0]
	require.True(t, strings.HasSuffix(split.LocalPath, filepath.Join("default", "train")))
	require.True(t, strings.HasSuffix(split.ExportPath, filepath.Join("default", "train_export")))
	require.NoError(t, ensurePathWithinRoot(resolvedRoot(t, cacheDir), split.LocalPath))
	require.NoError(t, ensurePathWithinRoot(resolvedRoot(t, cacheDir), split.ExportPath))
}

func resolvedRoot(t *testing.T, cacheDir string) string {
	t.Helper()
	root, err := resolveCacheRoot(cacheDir)
	require.NoError(t, err)
	return root
}

func executeDownloadSplitFiles(t *testing.T, activity *dataViewerActivityImpl, req dvCom.DownloadFileReq) (*dvCom.DownloadCard, error) {
	t.Helper()

	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(activity.DownloadSplitFiles)

	value, err := env.ExecuteActivity(activity.DownloadSplitFiles, req)
	if err != nil {
		return nil, err
	}
	var downloadCard dvCom.DownloadCard
	require.NoError(t, value.Get(&downloadCard))
	return &downloadCard, nil
}

func TestActivity_DownloadSplitFiles_WritesFileWithinCache(t *testing.T) {
	cacheDir := t.TempDir()
	cfg := &config.Config{}
	cfg.DataViewer.CacheDir = cacheDir

	req := types.UpdateViewerReq{
		Namespace: "testns",
		Name:      "testname",
		Branch:    "main",
		RepoType:  types.DatasetRepo,
		RepoID:    int64(1),
	}
	content := `{"id":1}`
	mockGitServer := mockGit.NewMockGitServer(t)
	mockGitServer.EXPECT().GetRepoFileReader(mock.Anything, gitserver.GetRepoInfoByPathReq{
		Namespace: req.Namespace,
		Name:      req.Name,
		Ref:       req.Branch,
		Path:      "data/a.json",
		RepoType:  req.RepoType,
	}).Return(io.NopCloser(strings.NewReader(content)), int64(len(content)), nil)

	activity := &dataViewerActivityImpl{cfg: cfg, gitServer: mockGitServer}
	downloadCard, err := executeDownloadSplitFiles(t, activity, dvCom.DownloadFileReq{
		Req: req,
		Card: dvCom.CardData{
			DatasetInfos: []dvCom.DatasetInfo{
				{
					ConfigName: "default",
					Splits: []dvCom.Split{{
						Name: "train",
						Origins: []dvCom.FileObject{
							{RepoFile: "data/a.json"},
						},
					}},
				},
			},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, downloadCard)

	split := downloadCard.Subsets[0].Splits[0]
	require.NoError(t, ensurePathWithinRoot(resolvedRoot(t, cacheDir), split.LocalPath))
	require.Len(t, split.Files, 1)
	require.Equal(t, "00000.json", split.Files[0].LocalFileName)

	localFile := filepath.Join(split.LocalPath, split.Files[0].LocalFileName)
	info, err := os.Stat(localFile)
	require.NoError(t, err)
	require.Equal(t, os.FileMode(cacheFilePermission), info.Mode().Perm())
	require.Equal(t, int64(len(content)), info.Size())
}

func TestActivity_DetermineCardData_DropsReadmeDatasetInfos(t *testing.T) {
	ctx := context.TODO()
	dvActivity := &dataViewerActivityImpl{}

	card := dvCom.CardData{
		DatasetInfos: []dvCom.DatasetInfo{
			{
				ConfigName: "readme",
				Splits: []dvCom.Split{{
					Name:    "train",
					Origins: []dvCom.FileObject{{RepoFile: "../../etc/passwd"}},
				}},
			},
		},
	}
	res, err := dvActivity.DetermineCardData(ctx, dvCom.DetermineCardReq{
		Card:         card,
		RepoDataType: RepoJsonData,
		Class: dvCom.RepoFilesClass{
			JsonlFiles: map[string]*dvCom.RepoFile{
				"data/train-00000.json": {File: &types.File{Name: "train-00000.json", Path: "data/train-00000.json"}},
			},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, res)
	require.Len(t, res.Configs, 1)
	require.Len(t, res.DatasetInfos, 1)
	require.Equal(t, DefaultSubsetName, res.DatasetInfos[0].ConfigName)
	require.Equal(t, "data/train-00000.json", res.DatasetInfos[0].Splits[0].Origins[0].RepoFile)
}

func TestActivity_ConvertToParquetFiles_RejectsUnsafeCard(t *testing.T) {
	activity := &dataViewerActivityImpl{cfg: &config.Config{}}
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(activity.ConvertToParquetFiles)

	_, err := env.ExecuteActivity(activity.ConvertToParquetFiles, dvCom.ConvertReq{
		Req: types.UpdateViewerReq{Namespace: "testns", Name: "testname"},
		DownloadCard: dvCom.DownloadCard{
			Subsets: []dvCom.DownloadSubset{
				{ConfigName: "../evil", Splits: []dvCom.DownloadSplit{{Name: "train"}}},
			},
		},
	})
	require.ErrorContains(t, err, "invalid download card")
}

func TestActivity_UploadParquetFiles_RejectsUnsafeCard(t *testing.T) {
	activity := &dataViewerActivityImpl{cfg: &config.Config{}}
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(activity.UploadParquetFiles)

	_, err := env.ExecuteActivity(activity.UploadParquetFiles, dvCom.UploadParquetReq{
		Req: types.UpdateViewerReq{Namespace: "testns", Name: "testname"},
		DownloadCard: dvCom.DownloadCard{
			Subsets: []dvCom.DownloadSubset{
				{ConfigName: "default", Splits: []dvCom.DownloadSplit{{Name: "train/evil"}}},
			},
		},
	})
	require.ErrorContains(t, err, "invalid download card")
}

func TestActivity_CopyParquetFiles_RejectsUnsafeCard(t *testing.T) {
	activity := &dataViewerActivityImpl{cfg: &config.Config{}}
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(activity.CopyParquetFiles)

	_, err := env.ExecuteActivity(activity.CopyParquetFiles, dvCom.CopyParquetReq{
		Req: types.UpdateViewerReq{Namespace: "testns", Name: "testname"},
		ComputedCardData: dvCom.CardData{
			DatasetInfos: []dvCom.DatasetInfo{
				{ConfigName: "../evil", Splits: []dvCom.Split{{Name: "train"}}},
			},
		},
	})
	require.ErrorContains(t, err, "invalid dataset card")
}

func TestActivity_CleanUp_InvalidCacheRootDoesNotFail(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "cache[1]")
	cfg := &config.Config{}
	cfg.DataViewer.CacheDir = cacheDir

	activity := &dataViewerActivityImpl{cfg: cfg}
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(activity.CleanUp)

	_, err := env.ExecuteActivity(activity.CleanUp, types.UpdateViewerReq{
		Namespace: "testns",
		Name:      "testname",
		RepoType:  types.DatasetRepo,
	})
	require.NoError(t, err)
}

func TestActivity_CleanUp_RemovesCacheRepoPath(t *testing.T) {
	cacheDir := t.TempDir()
	cfg := &config.Config{}
	cfg.DataViewer.CacheDir = cacheDir

	req := types.UpdateViewerReq{
		Namespace: "testns",
		Name:      "testname",
		RepoType:  types.DatasetRepo,
	}
	activity := &dataViewerActivityImpl{cfg: cfg}
	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(activity.DownloadSplitFiles)
	env.RegisterActivity(activity.CleanUp)

	// Prime the cache directory the cleanup activity will remove.
	_, err := env.ExecuteActivity(activity.DownloadSplitFiles, dvCom.DownloadFileReq{Req: req, Card: dvCom.CardData{}})
	require.NoError(t, err)

	parent := filepath.Join(cacheDir, string(req.RepoType), req.Namespace, req.Name)
	entries, err := os.ReadDir(parent)
	require.NoError(t, err)
	require.Len(t, entries, 1)

	_, err = env.ExecuteActivity(activity.CleanUp, req)
	require.NoError(t, err)

	entries, err = os.ReadDir(parent)
	require.NoError(t, err)
	require.Empty(t, entries)
}

func TestActivity_DownloadSplitFiles_SanitizesGlobNames(t *testing.T) {
	cacheDir := t.TempDir()
	cfg := &config.Config{}
	cfg.DataViewer.CacheDir = cacheDir

	req := types.UpdateViewerReq{
		Namespace: "testns",
		Name:      "testname",
		Branch:    "main",
		RepoType:  types.DatasetRepo,
		RepoID:    int64(1),
	}
	content := `{"id":1}`
	mockGitServer := mockGit.NewMockGitServer(t)
	mockGitServer.EXPECT().GetRepoFileReader(mock.Anything, gitserver.GetRepoInfoByPathReq{
		Namespace: req.Namespace,
		Name:      req.Name,
		Ref:       req.Branch,
		Path:      "data/a.json",
		RepoType:  req.RepoType,
	}).Return(io.NopCloser(strings.NewReader(content)), int64(len(content)), nil)

	activity := &dataViewerActivityImpl{cfg: cfg, gitServer: mockGitServer}
	downloadCard, err := executeDownloadSplitFiles(t, activity, dvCom.DownloadFileReq{
		Req: req,
		Card: dvCom.CardData{
			DatasetInfos: []dvCom.DatasetInfo{
				{
					ConfigName: "config[1]",
					Splits: []dvCom.Split{{
						Name:    "train?",
						Origins: []dvCom.FileObject{{RepoFile: "data/a.json"}},
					}},
				},
			},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, downloadCard)

	split := downloadCard.Subsets[0].Splits[0]
	require.Equal(t, cacheStorageSegment("config[1]"), filepath.Base(filepath.Dir(split.LocalPath)))
	require.Equal(t, cacheStorageSegment("train?"), filepath.Base(split.LocalPath))
	require.False(t, strings.ContainsAny(split.LocalPath, "*?[]{}"))
	require.NoError(t, ensurePathWithinRoot(resolvedRoot(t, cacheDir), split.LocalPath))

	_, err = os.Stat(filepath.Join(split.LocalPath, split.Files[0].LocalFileName))
	require.NoError(t, err)
}

func TestActivity_DownloadSplitFiles_ResolvesSymlinkCacheRoot(t *testing.T) {
	realRoot := t.TempDir()
	linkParent := t.TempDir()
	linkRoot := filepath.Join(linkParent, "cache")
	require.NoError(t, os.Symlink(realRoot, linkRoot))

	cfg := &config.Config{}
	cfg.DataViewer.CacheDir = linkRoot
	req := types.UpdateViewerReq{
		Namespace: "testns",
		Name:      "testname",
		Branch:    "main",
		RepoType:  types.DatasetRepo,
		RepoID:    int64(1),
	}
	content := `{"id":1}`
	mockGitServer := mockGit.NewMockGitServer(t)
	mockGitServer.EXPECT().GetRepoFileReader(mock.Anything, gitserver.GetRepoInfoByPathReq{
		Namespace: req.Namespace,
		Name:      req.Name,
		Ref:       req.Branch,
		Path:      "data/a.json",
		RepoType:  req.RepoType,
	}).Return(io.NopCloser(strings.NewReader(content)), int64(len(content)), nil)

	activity := &dataViewerActivityImpl{cfg: cfg, gitServer: mockGitServer}
	downloadCard, err := executeDownloadSplitFiles(t, activity, dvCom.DownloadFileReq{
		Req: req,
		Card: dvCom.CardData{
			DatasetInfos: []dvCom.DatasetInfo{
				{
					ConfigName: "default",
					Splits: []dvCom.Split{{
						Name:    "train",
						Origins: []dvCom.FileObject{{RepoFile: "data/a.json"}},
					}},
				},
			},
		},
	})
	require.NoError(t, err)
	require.NotNil(t, downloadCard)

	resolvedRoot, err := filepath.EvalSymlinks(realRoot)
	require.NoError(t, err)
	split := downloadCard.Subsets[0].Splits[0]
	require.NoError(t, ensurePathWithinRoot(resolvedRoot, split.LocalPath))
	require.NotContains(t, split.LocalPath, linkRoot)
	_, err = os.Stat(filepath.Join(split.LocalPath, split.Files[0].LocalFileName))
	require.NoError(t, err)
}

func TestActivity_GetCardFromReadme_IgnoresUnusedDatasetInfo(t *testing.T) {
	req := types.UpdateViewerReq{
		Namespace: "testns",
		Name:      "testname",
		Branch:    "main",
		RepoType:  types.DatasetRepo,
		RepoID:    int64(1),
	}
	content := "---\nconfigs:\n- config_name: default\n  data_files:\n  - split: train\n    path: data/*\ndataset_info:\n- config_name: ../evil\n  splits:\n  - name: ../evil\n---\n"
	mockGitServer := mockGit.NewMockGitServer(t)
	mockGitServer.EXPECT().GetRepoFileContents(mock.Anything, gitserver.GetRepoInfoByPathReq{
		Namespace: req.Namespace,
		Name:      req.Name,
		Ref:       req.Branch,
		Path:      types.REPOCARD_FILENAME,
		RepoType:  req.RepoType,
	}).Return(&types.File{
		Content: base64.StdEncoding.EncodeToString([]byte(content)),
	}, nil)

	dvActivity, err := NewTestDataViewerActivity(&config.Config{}, mockGitServer, mockS3.NewMockClient(t), mockdb.NewMockDataviewerStore(t))
	require.NoError(t, err)
	card, err := dvActivity.GetCardFromReadme(context.TODO(), req)
	require.NoError(t, err)
	require.NotNil(t, card)
	require.Len(t, card.Configs, 1)
	require.Equal(t, "default", card.Configs[0].ConfigName)
}

func TestActivity_DownloadSplitFiles_RejectsDuplicateConfigs(t *testing.T) {
	cacheDir := t.TempDir()
	cfg := &config.Config{}
	cfg.DataViewer.CacheDir = cacheDir
	activity := &dataViewerActivityImpl{cfg: cfg}

	_, err := executeDownloadSplitFiles(t, activity, dvCom.DownloadFileReq{
		Req: types.UpdateViewerReq{
			Namespace: "testns",
			Name:      "testname",
			Branch:    "main",
			RepoType:  types.DatasetRepo,
		},
		Card: dvCom.CardData{
			Configs: []dvCom.ConfigData{
				{ConfigName: "default", DataFiles: []dvCom.DataFiles{{Split: "train"}}},
				{ConfigName: "default", DataFiles: []dvCom.DataFiles{{Split: "test"}}},
			},
		},
	})
	require.ErrorContains(t, err, "is duplicated")

	entries, readErr := os.ReadDir(cacheDir)
	require.NoError(t, readErr)
	require.Empty(t, entries)
}

func TestActivity_DownloadSplitFiles_RejectsGlobCacheRoot(t *testing.T) {
	cacheDir := filepath.Join(t.TempDir(), "cache[1]")
	cfg := &config.Config{}
	cfg.DataViewer.CacheDir = cacheDir
	activity := &dataViewerActivityImpl{cfg: cfg}

	_, err := executeDownloadSplitFiles(t, activity, dvCom.DownloadFileReq{
		Req: types.UpdateViewerReq{
			Namespace: "testns",
			Name:      "testname",
			Branch:    "main",
			RepoType:  types.DatasetRepo,
		},
		Card: dvCom.CardData{
			DatasetInfos: []dvCom.DatasetInfo{
				{ConfigName: "default", Splits: []dvCom.Split{{Name: "train"}}},
			},
		},
	})
	require.ErrorContains(t, err, "glob metacharacters")

	_, statErr := os.Stat(cacheDir)
	require.True(t, os.IsNotExist(statErr))
}

type parquetWriteCall struct {
	method      string
	objectNames []string
	path        string
}

type recordingParquetWriter struct {
	calls []parquetWriteCall
}

func (w *recordingParquetWriter) ConvertToParquet(ctx context.Context, method string, objNames []string, thread int, path string) error {
	w.calls = append(w.calls, parquetWriteCall{
		method:      method,
		objectNames: append([]string(nil), objNames...),
		path:        path,
	})
	return nil
}

func TestActivity_ConvertToParquetFiles_AcceptsLegacyCacheRoot(t *testing.T) {
	realRoot := t.TempDir()
	linkRoot := filepath.Join(t.TempDir(), "cache")
	require.NoError(t, os.Symlink(realRoot, linkRoot))

	cfg := &config.Config{}
	cfg.DataViewer.CacheDir = linkRoot
	req := types.UpdateViewerReq{
		Namespace: "testns",
		Name:      "testname",
		Branch:    "main",
		RepoType:  types.DatasetRepo,
		RepoID:    int64(1),
	}
	content := `{"id":1}`
	mockGitServer := mockGit.NewMockGitServer(t)
	mockGitServer.EXPECT().GetRepoFileReader(mock.Anything, gitserver.GetRepoInfoByPathReq{
		Namespace: req.Namespace,
		Name:      req.Name,
		Ref:       req.Branch,
		Path:      "data/a.json",
		RepoType:  req.RepoType,
	}).Return(io.NopCloser(strings.NewReader(content)), int64(len(content)), nil)

	writer := &recordingParquetWriter{}
	activity := &dataViewerActivityImpl{
		cfg:       cfg,
		gitServer: mockGitServer,
		newParquetWriter: func(context.Context, *config.Config) (parquet.Writer, error) {
			return writer, nil
		},
	}

	suite := &testsuite.WorkflowTestSuite{}
	env := suite.NewTestActivityEnvironment()
	env.RegisterActivity(activity.DownloadSplitFiles)
	env.RegisterActivity(activity.ConvertToParquetFiles)

	value, err := env.ExecuteActivity(activity.DownloadSplitFiles, dvCom.DownloadFileReq{
		Req: req,
		Card: dvCom.CardData{
			DatasetInfos: []dvCom.DatasetInfo{
				{
					ConfigName: "default",
					Splits: []dvCom.Split{{
						Name:    "train",
						Origins: []dvCom.FileObject{{RepoFile: "data/a.json"}},
					}},
				},
			},
		},
	})
	require.NoError(t, err)

	var downloadCard dvCom.DownloadCard
	require.NoError(t, value.Get(&downloadCard))
	require.Len(t, downloadCard.Subsets, 1)
	require.Len(t, downloadCard.Subsets[0].Splits, 1)

	resolvedRoot, err := resolveCacheRoot(realRoot)
	require.NoError(t, err)
	split := &downloadCard.Subsets[0].Splits[0]
	require.True(t, strings.HasPrefix(split.LocalPath, resolvedRoot+string(filepath.Separator)))
	require.True(t, strings.HasPrefix(split.ExportPath, resolvedRoot+string(filepath.Separator)))
	expectedSplitPath := split.LocalPath
	expectedExportPath := split.ExportPath
	expectedInput := filepath.Join(expectedSplitPath, split.Files[0].LocalFileName)
	for i := range split.Files {
		require.True(t, strings.HasPrefix(split.Files[i].LocalRepoPath, resolvedRoot))
		relativeRepoPath, err := filepath.Rel(resolvedRoot, split.Files[i].LocalRepoPath)
		require.NoError(t, err)
		split.Files[i].LocalRepoPath = filepath.Join(linkRoot, relativeRepoPath)
	}
	relativeSplitPath, err := filepath.Rel(resolvedRoot, split.LocalPath)
	require.NoError(t, err)
	split.LocalPath = filepath.Join(linkRoot, relativeSplitPath)
	relativeExportPath, err := filepath.Rel(resolvedRoot, split.ExportPath)
	require.NoError(t, err)
	split.ExportPath = filepath.Join(linkRoot, relativeExportPath)

	_, err = env.ExecuteActivity(activity.ConvertToParquetFiles, dvCom.ConvertReq{
		Req:          req,
		DownloadCard: downloadCard,
		RepoDataType: RepoCsvData,
	})
	require.NoError(t, err)
	require.Len(t, writer.calls, 1)
	require.Equal(t, "read_csv_auto", writer.calls[0].method)
	require.Equal(t, expectedExportPath+string(filepath.Separator), writer.calls[0].path)
	require.NotContains(t, writer.calls[0].path, linkRoot)
	require.NotContains(t, writer.calls[0].path, "*")

	require.Equal(t, []string{expectedInput}, writer.calls[0].objectNames)
	require.NotContains(t, expectedInput, linkRoot)
}
