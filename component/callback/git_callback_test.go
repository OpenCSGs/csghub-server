package callback

import (
	"context"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	mockcomponent "opencsg.com/csghub-server/_mocks/opencsg.com/csghub-server/component"
	"opencsg.com/csghub-server/builder/git/gitserver"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/types"
)

func TestGitCallbackComponent_SetRepoVisibility(t *testing.T) {
	ctx := context.TODO()
	gc := initializeTestGitCallbackComponent(ctx, t)

	require.False(t, gc.setRepoVisibility)
	gc.SetRepoVisibility(true)
	require.True(t, gc.setRepoVisibility)
}

func TestGitCallbackComponent_UpdateDatasetTagsMultipleFrameworks(t *testing.T) {
	ctx := context.Background()
	gc := initializeTestGitCallbackComponent(ctx, t)
	repo := &database.Repository{
		ID:             1,
		Path:           "evalscope/aime25",
		RepositoryType: types.DatasetRepo,
	}
	evaluationTag := database.Tag{ID: 10, Name: "examination", Category: "evaluation"}
	evalscopeTag := &database.Tag{ID: 11, Name: "evalscope", Category: "runtime_framework"}
	amdEvalscopeTag := &database.Tag{ID: 12, Name: "amd-evalscope", Category: "runtime_framework"}

	gc.mocks.stores.RepoMock().
		EXPECT().
		FindByPath(ctx, types.DatasetRepo, "evalscope", "aime25").
		Return(repo, nil)
	gc.mocks.stores.TagRuleMock().
		EXPECT().
		FindAllByRepo(ctx, "evaluation", "evalscope", "aime25", "dataset").
		Return([]database.TagRule{
			{Tag: evaluationTag, RuntimeFramework: "evalscope"},
			{Tag: evaluationTag, RuntimeFramework: "amd-evalscope"},
		}, nil)
	gc.mocks.stores.TagRuleMock().
		EXPECT().
		FindByRepo(ctx, "task", "evalscope", "aime25", "dataset").
		Return(&database.TagRule{}, nil)
	gc.mocks.stores.TagMock().
		EXPECT().
		FindTag(ctx, "evalscope", "dataset", "runtime_framework").
		Return(evalscopeTag, nil)
	gc.mocks.stores.TagMock().
		EXPECT().
		FindTag(ctx, "amd-evalscope", "dataset", "runtime_framework").
		Return(amdEvalscopeTag, nil)
	gc.mocks.stores.TagMock().
		EXPECT().
		UpsertRepoTags(ctx, int64(1), []int64{}, []int64{10, 11, 12}).
		Return(nil)

	require.NoError(t, gc.updateDatasetTags(ctx, "evalscope", "aime25", nil))
}

func TestGetPipelineTaskFromTags_ASR(t *testing.T) {
	tests := []struct {
		name string
		tags []database.Tag
	}{
		{
			name: "canonical hf task",
			tags: []database.Tag{{Name: string(types.AutomaticSpeechRecognition)}},
		},
		{
			name: "legacy auto speech recognition tag",
			tags: []database.Tag{{Name: string(types.AutoSpeechRecognition)}},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, types.AutomaticSpeechRecognition, GetPipelineTaskFromTags(tt.tags))
		})
	}
}

func TestGetPipelineTaskFromTags_Image2Image(t *testing.T) {
	task := GetPipelineTaskFromTags([]database.Tag{{Name: string(types.Image2Image)}})

	require.Equal(t, types.Image2Image, task)
}

func TestGetPipelineTaskFromTags_TextToAudio(t *testing.T) {
	task := GetPipelineTaskFromTags([]database.Tag{{Name: string(types.TextToAudio)}})

	require.Equal(t, types.TextToAudio, task)
}

func TestGetPipelineTaskFromTags_AudioDrivenVideo(t *testing.T) {
	tasks := []types.PipelineTask{
		types.AudioText2Video,
		types.AudioImageText2Video,
		types.AudioDrivenVideoContinuation,
	}
	for _, task := range tasks {
		t.Run(string(task), func(t *testing.T) {
			tags := []database.Tag{{Name: string(task)}}

			require.Equal(t, task, GetPipelineTaskFromTags(tags))
		})
	}
}

func TestGetPipelineTaskFromTags_OCR(t *testing.T) {
	task := GetPipelineTaskFromTags([]database.Tag{{Name: string(types.OpticalCharacterRecognition)}})

	require.Equal(t, types.OpticalCharacterRecognition, task)
}

func TestWatchSpaceChangeSkipsMalformedRepository(t *testing.T) {
	for _, name := range []string{"spaces_team", "spaces_team/", "spaces_team/demo/extra"} {
		t.Run(name, func(t *testing.T) {
			gc := initializeTestGitCallbackComponent(t.Context(), t)
			err := gc.WatchSpaceChange(t.Context(), &types.GiteaCallbackPushReq{
				Repository: types.GiteaCallbackPushReq_Repository{FullName: name},
				Commits:    []types.GiteaCallbackPushReq_Commit{{Modified: []string{"app.py"}}},
			})
			require.NoError(t, err)
			gc.mocks.stores.SpaceMock().AssertNotCalled(t, "FindByPath", mock.Anything, mock.Anything, mock.Anything)
		})
	}
}

func TestGitCallbackComponent_WatchSpaceChange(t *testing.T) {
	ctx := mock.Anything
	gc := initializeTestGitCallbackComponent(context.TODO(), t)

	space := &database.Space{
		HasAppFile: true,
		Repository: &database.Repository{User: database.User{Username: "b"}},
	}
	gc.mocks.stores.SpaceMock().EXPECT().FindByPath(ctx, "b", "c").Return(space, nil)
	gc.mocks.spaceComponent.EXPECT().FixHasEntryFile(ctx, space).Return(nil)
	gc.mocks.spaceComponent.EXPECT().Deploy(ctx, "b", "c", "b").Return(100, nil)

	err := gc.WatchSpaceChange(context.TODO(), &types.GiteaCallbackPushReq{
		Ref: "main",
		Repository: types.GiteaCallbackPushReq_Repository{
			FullName: "spaces_b/c",
		},
		Commits: []types.GiteaCallbackPushReq_Commit{
			{Modified: []string{types.ReadmeFileName, "main.py"}},
		},
	})
	require.Nil(t, err)
}

func TestGitCallbackComponent_WatchRepoRelation(t *testing.T) {
	ctx := mock.Anything
	gc := initializeTestGitCallbackComponent(context.TODO(), t)

	gc.mocks.gitServer.EXPECT().GetRepoFileRaw(ctx, gitserver.GetRepoInfoByPathReq{
		Namespace: "b",
		Name:      "c",
		Ref:       "refs/heads/main",
		Path:      "README.md",
		RepoType:  types.SpaceRepo,
	}).Return("", nil)
	gc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.SpaceRepo, "b", "c").Return(
		&database.Repository{ID: 1}, nil,
	)
	gc.mocks.stores.RepoRelationMock().EXPECT().Override(ctx, int64(1)).Return(nil)

	err := gc.WatchRepoRelation(context.TODO(), &types.GiteaCallbackPushReq{
		Ref: "refs/heads/main",
		Repository: types.GiteaCallbackPushReq_Repository{
			FullName: "spaces_b/c/d",
		},
		Commits: []types.GiteaCallbackPushReq_Commit{
			{Modified: []string{types.ReadmeFileName}},
		},
	})
	require.Nil(t, err)
}

func TestGitCallbackComponent_GenSyncVersion(t *testing.T) {
	ctx := context.TODO()
	gc := initializeTestGitCallbackComponent(context.TODO(), t)

	req := &types.GiteaCallbackPushReq{}
	gc.mocks.syncVersionGenerator.EXPECT().GenSyncVersion(req).Return(nil).Once()

	err := gc.GenSyncVersion(ctx, req)
	require.Nil(t, err)
	req.Repository.Private = true
	err = gc.GenSyncVersion(ctx, req)
	require.Nil(t, err)
}

func TestGitCallbackComponent_SetRepoUpdateTime(t *testing.T) {
	for _, mirror := range []bool{false, true} {
		t.Run(fmt.Sprintf("mirror %v", mirror), func(t *testing.T) {
			dt := time.Date(2022, 2, 2, 2, 0, 0, 0, time.UTC)
			ctx := mock.Anything
			gc := initializeTestGitCallbackComponent(context.TODO(), t)

			gc.mocks.stores.RepoMock().EXPECT().IsMirrorRepo(
				ctx, types.ModelRepo, "ns", "n",
			).Return(mirror, nil)

			if mirror {
				gc.mocks.stores.RepoMock().EXPECT().SetUpdateTimeByPath(
					ctx, types.ModelRepo, "ns", "n", dt,
				).Return(nil)
				gc.mocks.stores.MirrorMock().EXPECT().FindByRepoPath(
					ctx, types.ModelRepo, "ns", "n",
				).Return(&database.Mirror{}, nil)
				gc.mocks.stores.MirrorMock().EXPECT().Update(
					ctx, mock.Anything,
				).RunAndReturn(func(ctx context.Context, m *database.Mirror) error {
					require.GreaterOrEqual(t, m.LastUpdatedAt, time.Now().Add(-5*time.Second))
					return nil
				})
			} else {
				gc.mocks.stores.RepoMock().EXPECT().SetUpdateTimeByPath(
					ctx, types.ModelRepo, "ns", "n", mock.Anything,
				).RunAndReturn(func(ctx context.Context, rt types.RepositoryType, s1, s2 string, tt time.Time) error {
					require.GreaterOrEqual(t, tt, time.Now().Add(-5*time.Second))
					return nil
				})
			}

			err := gc.SetRepoUpdateTime(context.TODO(), &types.GiteaCallbackPushReq{
				Repository: types.GiteaCallbackPushReq_Repository{
					FullName: "models_ns/n",
				},
				HeadCommit: types.GiteaCallbackPushReq_HeadCommit{
					Timestamp: dt.Format(time.RFC3339),
				},
			})
			require.Nil(t, err)
		})
	}
}

func TestGitCallbackComponentImpl_UpdateRepoInfos(t *testing.T) {
	ctx := mock.Anything

	req := &types.GiteaCallbackPushReq{
		Ref: "refs/heads/main",
		Repository: types.GiteaCallbackPushReq_Repository{
			FullName: "models_namespace/repo",
		},
		Commits: []types.GiteaCallbackPushReq_Commit{
			{
				Added:    []string{"README.md", "new_file.txt"},
				Removed:  []string{"old_file.txt"},
				Modified: []string{"config.json"},
			},
		},
	}
	repo := &database.Repository{ID: 1, Path: "namespace/repo", DefaultBranch: "main"}

	t.Run("should update repo infos successfully", func(t *testing.T) {
		gc := initializeTestGitCallbackComponent(context.Background(), t)
		// Expectations for modifyFiles
		gc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "repo").Return(repo, nil)
		modelInfo := &types.ModelInfo{}
		gc.mocks.runtimeArchComponent.EXPECT().UpdateModelMetadata(ctx, repo).Return(modelInfo, nil)
		gc.mocks.runtimeArchComponent.EXPECT().UpdateRuntimeFrameworkTag(ctx, modelInfo, repo).Return(nil)

		// Expectations for removeFiles
		gc.mocks.tagComponent.EXPECT().UpdateLibraryTags(ctx, types.ModelTagScope, "namespace", "repo", "old_file.txt", "").Return(nil)

		// Expectations for addFiles
		gc.mocks.tagComponent.EXPECT().UpdateLibraryTags(ctx, types.ModelTagScope, "namespace", "repo", "", "new_file.txt").Return(nil)

		getFileRawReq := gitserver.GetRepoInfoByPathReq{
			Namespace: "namespace",
			Name:      "repo",
			Ref:       "refs/heads/main",
			Path:      "README.md",
			RepoType:  types.ModelRepo,
		}
		gc.mocks.gitServer.EXPECT().GetRepoFileRaw(ctx, getFileRawReq).Return("---\nlicense: apache-2.0\nlanguage:\n  - zh\n---\nreadme content", nil).Once()
		gc.mocks.tagComponent.EXPECT().UpdateMetaTags(ctx, types.ModelTagScope, "namespace", "repo", "---\nlicense: apache-2.0\nlanguage:\n  - zh\n---\nreadme content").Return(nil, nil)
		gc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "repo").Return(repo, nil)
		gc.mocks.runtimeArchComponent.EXPECT().UpdateModelMetadata(ctx, repo).Return(modelInfo, nil)
		gc.mocks.runtimeArchComponent.EXPECT().UpdateRuntimeFrameworkTag(ctx, modelInfo, repo).Return(nil)

		err := gc.UpdateRepoInfos(context.Background(), req)
		assert.NoError(t, err)
	})

	t.Run("should skip model metadata update failure", func(t *testing.T) {
		gc := initializeTestGitCallbackComponent(context.Background(), t)
		req := &types.GiteaCallbackPushReq{
			Ref: "refs/heads/main",
			Repository: types.GiteaCallbackPushReq_Repository{
				FullName: "models_namespace/repo",
			},
			Commits: []types.GiteaCallbackPushReq_Commit{
				{
					Modified: []string{"config.json"},
					Removed:  []string{"old_file.txt"},
				},
			},
		}

		gc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "repo").Return(repo, nil)
		gc.mocks.runtimeArchComponent.EXPECT().UpdateModelMetadata(ctx, repo).Return(nil, errors.New("unsupported model format unknown"))
		gc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "repo").Return(repo, nil)
		gc.mocks.tagComponent.EXPECT().UpdateLibraryTags(ctx, types.ModelTagScope, "namespace", "repo", "old_file.txt", "").Return(nil)

		err := gc.UpdateRepoInfos(context.Background(), req)
		assert.NoError(t, err)
	})

	t.Run("should mark root license document changes for review", func(t *testing.T) {
		gc := initializeTestGitCallbackComponent(context.Background(), t)
		req := &types.GiteaCallbackPushReq{
			Ref: "refs/heads/main",
			Repository: types.GiteaCallbackPushReq_Repository{
				FullName: "models_namespace/repo",
			},
			Commits: []types.GiteaCallbackPushReq_Commit{
				{Modified: []string{"LICENSE"}},
			},
		}

		gc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "repo").Return(repo, nil)
		gc.mocks.stores.RepoMock().EXPECT().UpdateLicenseCompliance(
			ctx,
			int64(1),
			(*string)(nil),
			types.ComplianceStatusPendingReview,
			types.CommercialPermissionCustomTerms,
		).Return(nil).Once()

		err := gc.UpdateRepoInfos(context.Background(), req)
		assert.NoError(t, err)
	})

	t.Run("should keep root license changes pending when readme also changes", func(t *testing.T) {
		gc := initializeTestGitCallbackComponent(context.Background(), t)
		req := &types.GiteaCallbackPushReq{
			Ref: "refs/heads/main",
			Repository: types.GiteaCallbackPushReq_Repository{
				FullName: "models_namespace/repo",
			},
			Commits: []types.GiteaCallbackPushReq_Commit{
				{Modified: []string{"readme.md", "LICENSE"}},
			},
		}
		content := "---\nlicense: apache-2.0\n---\nreadme content"

		gc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "repo").Return(repo, nil)
		gc.mocks.stores.RepoMock().EXPECT().UpdateLicenseCompliance(
			ctx,
			int64(1),
			(*string)(nil),
			types.ComplianceStatusPendingReview,
			types.CommercialPermissionCustomTerms,
		).Return(nil).Twice()
		gc.mocks.gitServer.EXPECT().GetRepoFileRaw(ctx, gitserver.GetRepoInfoByPathReq{
			Namespace: "namespace",
			Name:      "repo",
			Ref:       "refs/heads/main",
			Path:      "readme.md",
			RepoType:  types.ModelRepo,
		}).Return(content, nil).Once()
		gc.mocks.tagComponent.EXPECT().UpdateMetaTags(ctx, types.ModelTagScope, "namespace", "repo", content).Return(nil, nil)

		err := gc.UpdateRepoInfos(context.Background(), req)
		assert.NoError(t, err)
	})

	t.Run("should update lowercase root readme metadata", func(t *testing.T) {
		gc := initializeTestGitCallbackComponent(context.Background(), t)
		req := &types.GiteaCallbackPushReq{
			Ref: "refs/heads/main",
			Repository: types.GiteaCallbackPushReq_Repository{
				FullName: "models_namespace/repo",
			},
			Commits: []types.GiteaCallbackPushReq_Commit{
				{Modified: []string{"readme.md"}},
			},
		}
		content := "---\nlicense: mit\n---\nreadme content"

		gc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "repo").Return(repo, nil)
		gc.mocks.gitServer.EXPECT().GetRepoFileRaw(ctx, gitserver.GetRepoInfoByPathReq{
			Namespace: "namespace",
			Name:      "repo",
			Ref:       "refs/heads/main",
			Path:      "readme.md",
			RepoType:  types.ModelRepo,
		}).Return(content, nil).Once()
		gc.mocks.tagComponent.EXPECT().UpdateMetaTags(ctx, types.ModelTagScope, "namespace", "repo", content).Return(nil, nil)

		err := gc.UpdateRepoInfos(context.Background(), req)
		assert.NoError(t, err)
	})

}

func TestContainsLicenseComplianceChange(t *testing.T) {
	require.True(t, containsLicenseComplianceChange([]types.GiteaCallbackPushReq_Commit{{Added: []string{"LICENSE"}}}))
	require.True(t, containsLicenseComplianceChange([]types.GiteaCallbackPushReq_Commit{{Modified: []string{"README.md"}}}))
	require.False(t, containsLicenseComplianceChange([]types.GiteaCallbackPushReq_Commit{{Modified: []string{"docs/README.md"}}}))
	require.True(t, containsRootLicenseDocumentChange([]types.GiteaCallbackPushReq_Commit{{Modified: []string{"LICENSE.txt"}}}))
	require.False(t, containsRootLicenseDocumentChange([]types.GiteaCallbackPushReq_Commit{{Modified: []string{"README.md"}}}))
	require.True(t, containsRootReadmeChange([]types.GiteaCallbackPushReq_Commit{{Modified: []string{"readme.md"}}}))
	require.False(t, containsRootReadmeChange([]types.GiteaCallbackPushReq_Commit{{Modified: []string{"docs/README.md"}}}))
}

func TestSyncPublishedPackageResolvesCurrentPathByID(t *testing.T) {
	ctx := context.Background()
	gc := initializeTestGitCallbackComponent(ctx, t)
	syncer := mockcomponent.NewMockRepositoryPackageSyncer(t)
	gc.repositoryPackageSyncer = syncer
	pub := types.PublishedPackage{RepoID: 7, Branch: "release", BaseSHA: "base", CommitSHA: "published"}
	gc.mocks.stores.RepoMock().EXPECT().FindById(ctx, pub.RepoID).Return(&database.Repository{ID: 7, RepositoryType: types.CodeRepo, Path: "renamed/repo"}, nil).Once()
	syncer.EXPECT().SyncPublishedCommit(ctx, types.CodeRepo, "renamed/repo", pub).Return(nil).Once()
	require.NoError(t, gc.SyncPublishedPackage(ctx, pub))
}

func TestGitCallbackComponentImpl_SyncRepositoryPackage(t *testing.T) {
	for _, tt := range []struct {
		name     string
		fullName string
		repoType types.RepositoryType
	}{
		{
			name:     "skill repo",
			fullName: "skills_namespace/repo",
			repoType: types.SkillRepo,
		},
		{
			name:     "code repo",
			fullName: "codes_namespace/repo",
			repoType: types.CodeRepo,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			gc := initializeTestGitCallbackComponent(context.Background(), t)
			syncer := mockcomponent.NewMockRepositoryPackageSyncer(t)
			gc.repositoryPackageSyncer = syncer

			syncer.EXPECT().SyncBranch(mock.Anything, tt.repoType, "namespace", "repo", "main").Return(nil)

			err := gc.SyncRepositoryPackage(context.Background(), &types.GiteaCallbackPushReq{
				Ref: "refs/heads/main",
				HeadCommit: types.GiteaCallbackPushReq_HeadCommit{
					Id: "commit-main",
				},
				Repository: types.GiteaCallbackPushReq_Repository{
					FullName: tt.fullName,
				},
			})
			require.NoError(t, err)
		})
	}

	t.Run("finalize owns the published package", func(t *testing.T) {
		gc := initializeTestGitCallbackComponent(context.Background(), t)
		gc.repositoryPackageSyncer = mockcomponent.NewMockRepositoryPackageSyncer(t)
		require.NoError(t, gc.SyncRepositoryPackage(context.Background(), &types.GiteaCallbackPushReq{
			Publication: &types.PublishedPackage{},
			Ref:         "refs/heads/main",
			HeadCommit:  types.GiteaCallbackPushReq_HeadCommit{Id: "published"},
			Repository:  types.GiteaCallbackPushReq_Repository{FullName: "skills_namespace/repo"},
		}))
	})

	t.Run("skips branch delete callback", func(t *testing.T) {
		gc := initializeTestGitCallbackComponent(context.Background(), t)
		gc.repositoryPackageSyncer = mockcomponent.NewMockRepositoryPackageSyncer(t)

		err := gc.SyncRepositoryPackage(context.Background(), &types.GiteaCallbackPushReq{
			Ref: "refs/heads/main",
			Repository: types.GiteaCallbackPushReq_Repository{
				FullName: "skills_namespace/repo",
			},
		})
		require.NoError(t, err)
	})
}

func TestGitCallbackComponentImpl_CalculateRepoSize(t *testing.T) {
	ctx := mock.Anything

	repo := &database.Repository{ID: 1, Path: "namespace/repo"}
	branchName := "main"

	t.Run("should calculate repo size successfully", func(t *testing.T) {
		req := &types.GiteaCallbackPushReq{
			Ref: "refs/heads/" + branchName,
			Repository: types.GiteaCallbackPushReq_Repository{
				FullName: "models_namespace/repo",
			},
		}
		gc := initializeTestGitCallbackComponent(context.Background(), t)

		// Expectations for repo lookup
		gc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "repo").Return(repo, nil)

		// Expectations for repo size calculation for the modified branch
		repoInfoReq := gitserver.GetRepoInfoByPathReq{
			Namespace: "namespace",
			Name:      "repo",
			Ref:       branchName,
			Path:      "",
			RepoType:  types.ModelRepo,
			File:      false,
		}
		gc.mocks.gitServer.EXPECT().GetRepoSize(ctx, repoInfoReq).Return(int64(1024), nil)
		gc.mocks.gitServer.EXPECT().GetRepoLfsSize(ctx, repoInfoReq).Return(int64(2048), nil)
		gc.mocks.gitServer.EXPECT().GetLastCommitSize(ctx, repoInfoReq).Return(int64(512), nil)

		// Expectations for repository statistics
		gc.mocks.stores.RepositoryStatisticsMock().EXPECT().FindByRepositoryIDAndBranch(ctx, repo.ID, branchName).Return(nil, nil)
		gc.mocks.stores.RepositoryStatisticsMock().EXPECT().Create(ctx, mock.Anything).Return(nil)

		err := gc.CalculateRepoSize(context.Background(), req)
		assert.NoError(t, err)
	})

	t.Run("should update existing repo statistics", func(t *testing.T) {
		req := &types.GiteaCallbackPushReq{
			Ref: "refs/heads/" + branchName,
			Repository: types.GiteaCallbackPushReq_Repository{
				FullName: "models_namespace/repo",
			},
		}
		gc := initializeTestGitCallbackComponent(context.Background(), t)

		// Expectations for repo lookup
		gc.mocks.stores.RepoMock().EXPECT().FindByPath(ctx, types.ModelRepo, "namespace", "repo").Return(repo, nil)

		// Expectations for repo size calculation for the modified branch
		repoInfoReq := gitserver.GetRepoInfoByPathReq{
			Namespace: "namespace",
			Name:      "repo",
			Ref:       branchName,
			Path:      "",
			RepoType:  types.ModelRepo,
			File:      false,
		}
		gc.mocks.gitServer.EXPECT().GetRepoSize(ctx, repoInfoReq).Return(int64(1024), nil)
		gc.mocks.gitServer.EXPECT().GetRepoLfsSize(ctx, repoInfoReq).Return(int64(2048), nil)
		gc.mocks.gitServer.EXPECT().GetLastCommitSize(ctx, repoInfoReq).Return(int64(512), nil)

		// Expectations for repository statistics
		existingStats := &database.RepositoryStatistics{
			RepositoryID:   repo.ID,
			Branch:         branchName,
			TotalSize:      1000,
			NonLfsSize:     500,
			LfsSize:        500,
			LastCommitSize: 256,
		}
		gc.mocks.stores.RepositoryStatisticsMock().EXPECT().FindByRepositoryIDAndBranch(ctx, repo.ID, branchName).Return(existingStats, nil)
		gc.mocks.stores.RepositoryStatisticsMock().EXPECT().Update(ctx, mock.Anything).Return(nil)

		err := gc.CalculateRepoSize(context.Background(), req)
		assert.NoError(t, err)
	})
}
