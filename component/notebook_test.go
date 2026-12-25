package component

import (
	"context"
	"errors"
	"testing"

	"github.com/stretchr/testify/require"
	deployer "opencsg.com/csghub-server/builder/deploy"
	"opencsg.com/csghub-server/builder/rebac"
	"opencsg.com/csghub-server/builder/store/database"
	"opencsg.com/csghub-server/common/errorx"
	"opencsg.com/csghub-server/common/types"

	corev1 "k8s.io/api/core/v1"
)

// --- Test ---

func TestNotebookComponentImpl_CreateNotebook(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	username := "testuser"
	nc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, username, types.UserWithAdminPermissions).Return(database.User{ID: 1, Username: username, RoleAssignments: superAdminRoleAssignments()}, nil)
	nc.mocks.stores.RuntimeFrameworkMock().EXPECT().FindEnabledByID(ctx, int64(1)).Return(&database.RuntimeFramework{ID: 1, FrameName: "rf1", FrameImage: "abc/notebook:latest"}, nil)
	nc.mocks.stores.SpaceResourceMock().EXPECT().FindByID(ctx, int64(1)).Return(&database.SpaceResource{ID: 1, ClusterID: "1", Name: "sr1", Resources: `{"memory": "foo"}`}, nil)
	nc.mocks.components.repo.EXPECT().CheckAccountAndResource(ctx, types.CheckResourceAndAccountReq{UserName: "testuser", ClusterID: "1", OrderDetailID: 0, CurrentUser: "testuser"}, &database.SpaceResource{ID: 1, ClusterID: "1", Name: "sr1", Resources: `{"memory": "foo"}`}).Return(&types.CheckExclusiveResp{
		NodeAffinity: &corev1.NodeAffinity{
			RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
				NodeSelectorTerms: []corev1.NodeSelectorTerm{
					{
						MatchExpressions: []corev1.NodeSelectorRequirement{
							{
								Key:      "foo",
								Operator: corev1.NodeSelectorOpIn,
								Values:   []string{"bar"},
							},
						},
					},
				},
			},
		},
		Tolerations: []types.Toleration{
			{
				Key:      "foo",
				Operator: "Equal",
				Value:    "bar",
				Effect:   "NoSchedule",
			},
		},
	}, nil)

	nc.mocks.deployer.EXPECT().Deploy(ctx, types.DeployRequest{
		DeployName:       "notebook-deploy",
		Hardware:         "{\"memory\": \"foo\"}",
		ClusterID:        "1",
		SKU:              "1",
		Type:             types.NotebookType,
		ImageID:          "abc/notebook:latest",
		RuntimeFramework: "rf1",
		UserID:           1,
		Annotation:       `{"hub-deploy-user":"testuser"}`,
		MinReplica:       0,
		MaxReplica:       1,
		SecureLevel:      2,
		OwnerNamespace:   username,
		DeployExtend: types.DeployExtend{
			NodeAffinity: &corev1.NodeAffinity{
				RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
					NodeSelectorTerms: []corev1.NodeSelectorTerm{
						{
							MatchExpressions: []corev1.NodeSelectorRequirement{
								{
									Key:      "foo",
									Operator: corev1.NodeSelectorOpIn,
									Values:   []string{"bar"},
								},
							},
						},
					},
				},
			},
			Tolerations: []types.Toleration{
				{
					Key:      "foo",
					Operator: "Equal",
					Value:    "bar",
					Effect:   "NoSchedule",
				},
			},
		},
	}).Return(int64(123), nil)

	nc.mocks.components.repo.EXPECT().CheckCurrentUserPermission(ctx, "testuser", "testuser", rebac.NamespaceCanWrite).Return(true, nil).Once()
	res, err := nc.CreateNotebook(ctx, &types.CreateNotebookReq{
		CurrentUser:        username,
		DeployName:         "notebook-deploy",
		ResourceID:         1,
		RuntimeFrameworkID: 1,
	})
	require.Nil(t, err)
	require.Equal(t, int64(123), res.ID)
}

// TestNotebookComponentImpl_CreateNotebook_DeviceSeriesMismatch rejects an
// image built for one Ascend series when the selected resource is another one.
func TestNotebookComponentImpl_CreateNotebook_DeviceSeriesMismatch(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	resource := &database.SpaceResource{
		ID:        1,
		ClusterID: "1",
		Name:      "Ascend 910B",
		Resources: `{"npu":{"type":"Ascend910B4","num":"1"},"replicas":1}`,
	}
	nc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "testuser", types.UserWithAdminPermissions).Return(database.User{ID: 1, Username: "testuser"}, nil)
	nc.mocks.components.repo.EXPECT().CheckCurrentUserPermission(ctx, "testuser", "testuser", rebac.NamespaceCanWrite).Return(true, nil).Once()
	nc.mocks.stores.RuntimeFrameworkMock().EXPECT().FindEnabledByID(ctx, int64(1)).Return(&database.RuntimeFramework{
		ID:          1,
		FrameName:   "notebook",
		FrameImage:  "opencsghq/notebook:ubuntu-22.04-cann9.0.1-py311-torch2.7.1-npu-310p",
		ComputeType: string(types.ResourceTypeNPU),
	}, nil)
	nc.mocks.stores.SpaceResourceMock().EXPECT().FindByID(ctx, int64(1)).Return(resource, nil)
	nc.mocks.components.repo.EXPECT().CheckAccountAndResource(ctx, types.CheckResourceAndAccountReq{
		UserName:    "testuser",
		ClusterID:   "1",
		CurrentUser: "testuser",
	}, resource).Return(&types.CheckExclusiveResp{}, nil)

	_, err := nc.CreateNotebook(ctx, &types.CreateNotebookReq{
		CurrentUser:        "testuser",
		DeployName:         "notebook-deploy",
		ResourceID:         1,
		RuntimeFrameworkID: 1,
	})
	require.ErrorIs(t, err, errorx.ErrNotebookDeviceSeriesMismatch)
}

// TestNotebookComponentImpl_CreateNotebook_DeviceSeriesMismatchByResourceName
// covers a SKU whose npu.type is generic and whose device series is only in the
// extended resource name the runner requests.
func TestNotebookComponentImpl_CreateNotebook_DeviceSeriesMismatchByResourceName(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	resource := &database.SpaceResource{
		ID:        1,
		ClusterID: "1",
		Name:      "Ascend 910B",
		Resources: `{"npu":{"type":"ascend","resource_name":"huawei.com/Ascend910","num":"1"},"replicas":1}`,
	}
	nc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "testuser", types.UserWithAdminPermissions).Return(database.User{ID: 1, Username: "testuser"}, nil)
	nc.mocks.components.repo.EXPECT().CheckCurrentUserPermission(ctx, "testuser", "testuser", rebac.NamespaceCanWrite).Return(true, nil).Once()
	nc.mocks.stores.RuntimeFrameworkMock().EXPECT().FindEnabledByID(ctx, int64(1)).Return(&database.RuntimeFramework{
		ID:          1,
		FrameName:   "notebook",
		FrameImage:  "opencsghq/notebook:ubuntu-22.04-cann9.0.1-py311-torch2.7.1-npu-310p",
		ComputeType: string(types.ResourceTypeNPU),
	}, nil)
	nc.mocks.stores.SpaceResourceMock().EXPECT().FindByID(ctx, int64(1)).Return(resource, nil)
	nc.mocks.components.repo.EXPECT().CheckAccountAndResource(ctx, types.CheckResourceAndAccountReq{
		UserName:    "testuser",
		ClusterID:   "1",
		CurrentUser: "testuser",
	}, resource).Return(&types.CheckExclusiveResp{}, nil)

	_, err := nc.CreateNotebook(ctx, &types.CreateNotebookReq{
		CurrentUser:        "testuser",
		DeployName:         "notebook-deploy",
		ResourceID:         1,
		RuntimeFrameworkID: 1,
	})
	require.ErrorIs(t, err, errorx.ErrNotebookDeviceSeriesMismatch)
}

func TestNotebookImageSupportsHardware(t *testing.T) {
	image310P := "opencsghq/notebook:ubuntu-22.04-cann9.0.1-py311-torch2.7.1-npu-310p"
	image910B := "opencsghq/notebook:ubuntu-22.04-cann9.0.1-py311-torch2.7.1-npu-910b"
	npuFrame := func(image string) *database.RuntimeFramework {
		return &database.RuntimeFramework{FrameImage: image, ComputeType: string(types.ResourceTypeNPU)}
	}

	tests := []struct {
		name      string
		frame     *database.RuntimeFramework
		hardware  types.HardWare
		supported bool
	}{
		{
			name:      "310p image on 310p resource",
			frame:     npuFrame(image310P),
			hardware:  types.HardWare{Npu: types.Processor{Type: "Ascend310P3", Num: "1"}},
			supported: true,
		},
		{
			name:      "310p image on 910b resource",
			frame:     npuFrame(image310P),
			hardware:  types.HardWare{Npu: types.Processor{Type: "Ascend910B4", Num: "1"}},
			supported: false,
		},
		{
			name:      "910b image on 310p resource",
			frame:     npuFrame(image910B),
			hardware:  types.HardWare{Npu: types.Processor{Type: "Ascend310P3", Num: "1"}},
			supported: false,
		},
		{
			name:      "310p image on resource with unknown npu type",
			frame:     npuFrame(image310P),
			hardware:  types.HardWare{Npu: types.Processor{Type: "ascend", Num: "1"}},
			supported: true,
		},
		{
			name:      "310p image on resource without npu type",
			frame:     npuFrame(image310P),
			hardware:  types.HardWare{Npu: types.Processor{Num: "1"}},
			supported: true,
		},
		{
			name:      "310p image on 910b resource identified by label only",
			frame:     npuFrame(image310P),
			hardware:  types.HardWare{Npu: types.Processor{Num: "1", Labels: map[string]string{"ascend.com/npu-name": "Ascend910B4"}}},
			supported: false,
		},
		{
			name:      "310p image on 910b resource identified by resource name only",
			frame:     npuFrame(image310P),
			hardware:  types.HardWare{Npu: types.Processor{Type: "ascend", Num: "1", ResourceName: "huawei.com/Ascend910"}},
			supported: false,
		},
		{
			name:      "310p image on 310p resource identified by resource name only",
			frame:     npuFrame(image310P),
			hardware:  types.HardWare{Npu: types.Processor{Type: "ascend", Num: "1", ResourceName: "huawei.com/Ascend310P"}},
			supported: true,
		},
		{
			name:      "310p image on resource with generic resource name",
			frame:     npuFrame(image310P),
			hardware:  types.HardWare{Npu: types.Processor{Type: "ascend", Num: "1", ResourceName: "huawei.com/npu"}},
			supported: true,
		},
		{
			name:      "cpu image on 310p resource",
			frame:     &database.RuntimeFramework{FrameImage: "opencsghq/notebook:ubuntu-22.04-py311-torch2.3.1", ComputeType: "cpu"},
			hardware:  types.HardWare{Npu: types.Processor{Type: "Ascend310P3", Num: "1"}},
			supported: true,
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			require.Equal(t, tt.supported, notebookImageSupportsHardware(tt.frame, tt.hardware))
		})
	}
}

// TestNotebookComponentImpl_CreateNotebook_NonAdminOwnerNamespace checks the expected user query options.
func TestNotebookComponentImpl_CreateNotebook_NonAdminOwnerNamespace(t *testing.T) {
	ctx := context.TODO()

	t.Run("owner_namespace_permission_error", func(t *testing.T) {
		nc := initializeTestNotebookComponent(ctx, t)
		nc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "testuser", types.UserWithAdminPermissions).Return(database.User{ID: 1, Username: "testuser", RoleMask: ""}, nil)
		nc.mocks.components.repo.EXPECT().CheckCurrentUserPermission(ctx, "testuser", "org1", rebac.NamespaceCanWrite).Return(false, errors.New("rpc error"))
		_, err := nc.CreateNotebook(ctx, &types.CreateNotebookReq{
			CurrentUser:        "testuser",
			OwnerNamespace:     "org1",
			DeployName:         "nb",
			ResourceID:         1,
			RuntimeFrameworkID: 1,
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "failed to check namespace permission")
	})
	t.Run("owner_namespace_forbidden", func(t *testing.T) {
		nc := initializeTestNotebookComponent(ctx, t)
		nc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "testuser", types.UserWithAdminPermissions).Return(database.User{ID: 1, Username: "testuser", RoleMask: ""}, nil)
		nc.mocks.components.repo.EXPECT().CheckCurrentUserPermission(ctx, "testuser", "org1", rebac.NamespaceCanWrite).Return(false, nil)
		_, err := nc.CreateNotebook(ctx, &types.CreateNotebookReq{
			CurrentUser:        "testuser",
			OwnerNamespace:     "org1",
			DeployName:         "nb",
			ResourceID:         1,
			RuntimeFrameworkID: 1,
		})
		require.Error(t, err)
		require.Contains(t, err.Error(), "do not have permission to create notebook in this namespace")
	})
}

func TestNotebookComponentImpl_GetNotebookByID(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	deploy := &database.Deploy{
		ID:         1,
		Type:       types.NotebookType,
		DeployName: "notebook-deploy",
		SvcName:    "notebook-svc",
		ClusterID:  "1",
		Status:     23,
	}
	nc.mocks.deployer.EXPECT().GetReplica(ctx, types.DeployRequest{
		ClusterID: "1",
		SvcName:   "notebook-svc",
		DeployID:  1,
	}).Return(1, 2, []types.Instance{{Name: "i1"}}, nil)
	nc.mocks.components.repo.EXPECT().CheckDeployPermissionForUser(ctx, types.DeployActReq{
		DeployID:    1,
		CurrentUser: "user",
	}).Return(&database.User{}, deploy, nil)
	nc.mocks.components.repo.EXPECT().GenerateEndpoint(ctx, deploy).Return("endpoint", "")
	req := &types.GetNotebookReq{
		ID:          1,
		CurrentUser: "user",
	}
	res, err := nc.GetNotebook(ctx, req)
	require.Nil(t, err)
	require.Equal(t, int64(1), res.ID)
	require.Equal(t, "notebook-deploy", res.DeployName)
	require.Equal(t, "notebook-svc", res.SvcName)
	require.Equal(t, "1", res.ClusterID)
	require.Equal(t, "Running", res.Status)
}
func TestNotebookComponentImpl_DeleteNotebook_Success(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:        10,
		Type:      types.NotebookType,
		SvcName:   "notebook-svc",
		ClusterID: "1",
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    10,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	nc.mocks.deployer.EXPECT().
		Purge(ctx, types.DeployRequest{
			SpaceID:   0,
			DeployID:  deploy.ID,
			SvcName:   deploy.SvcName,
			ClusterID: deploy.ClusterID,
		}).
		Return(nil)

	nc.mocks.stores.DeployTaskMock().EXPECT().
		DeleteDeployByID(ctx, deploy.ID).
		Return(nil)

	err := nc.DeleteNotebook(ctx, &types.DeleteNotebookReq{
		ID:          10,
		CurrentUser: "testuser",
	})
	require.NoError(t, err)
}

func TestNotebookComponentImpl_DeleteNotebook_PermissionDenied(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    10,
			CurrentUser: "testuser",
		}).
		Return(nil, nil, errors.New("permission denied"))

	err := nc.DeleteNotebook(ctx, &types.DeleteNotebookReq{
		ID:          10,
		CurrentUser: "testuser",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "permission denied")
}

func TestNotebookComponentImpl_DeleteNotebook_PurgeFails(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:        10,
		Type:      types.NotebookType,
		SvcName:   "notebook-svc",
		ClusterID: "1",
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    10,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	nc.mocks.deployer.EXPECT().
		Purge(ctx, types.DeployRequest{
			SpaceID:   0,
			DeployID:  deploy.ID,
			SvcName:   deploy.SvcName,
			ClusterID: deploy.ClusterID,
		}).
		Return(errors.New("purge error"))

	nc.mocks.stores.DeployTaskMock().EXPECT().
		DeleteDeployByID(ctx, deploy.ID).
		Return(nil)

	err := nc.DeleteNotebook(ctx, &types.DeleteNotebookReq{
		ID:          10,
		CurrentUser: "testuser",
	})
	require.NoError(t, err)
}

func TestNotebookComponentImpl_DeleteNotebook_DeleteDeployFails(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:        10,
		Type:      types.NotebookType,
		SvcName:   "notebook-svc",
		ClusterID: "1",
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    10,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	nc.mocks.deployer.EXPECT().
		Purge(ctx, types.DeployRequest{
			SpaceID:   0,
			DeployID:  deploy.ID,
			SvcName:   deploy.SvcName,
			ClusterID: deploy.ClusterID,
		}).
		Return(nil)

	nc.mocks.stores.DeployTaskMock().EXPECT().
		DeleteDeployByID(ctx, deploy.ID).
		Return(errors.New("delete error"))

	err := nc.DeleteNotebook(ctx, &types.DeleteNotebookReq{
		ID:          10,
		CurrentUser: "testuser",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "cannot delete notebook")
}
func TestNotebookComponentImpl_UpdateNotebook_Success(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	ResourceID := int64(2)
	deploy := &database.Deploy{
		ID:            20,
		SvcName:       "notebook-svc",
		ClusterID:     "1",
		OrderDetailID: 0,
	}
	resource := &database.SpaceResource{
		ID:        ResourceID,
		ClusterID: "1",
		Resources: `{"memory": "2Gi", "replicas": 1}`,
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    20,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	nc.mocks.deployer.EXPECT().
		Exist(ctx, types.DeployRequest{
			DeployID:  deploy.ID,
			SvcName:   deploy.SvcName,
			ClusterID: deploy.ClusterID,
		}).
		Return(false, nil)

	nc.mocks.stores.SpaceResourceMock().EXPECT().
		FindByID(ctx, int64(ResourceID)).
		Return(resource, nil)

	nc.mocks.components.repo.EXPECT().
		CheckAccountAndResource(ctx, types.CheckResourceAndAccountReq{UserName: "testuser", ClusterID: "1", OrderDetailID: 0, CurrentUser: "testuser"}, resource).
		Return(&types.CheckExclusiveResp{
			NodeAffinity: &corev1.NodeAffinity{
				RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
					NodeSelectorTerms: []corev1.NodeSelectorTerm{
						{
							MatchExpressions: []corev1.NodeSelectorRequirement{
								{
									Key:      "foo",
									Operator: corev1.NodeSelectorOpIn,
									Values:   []string{"bar"},
								},
							},
						},
					},
				},
			},
			Tolerations: []types.Toleration{
				{
					Key:      "foo",
					Operator: "Equal",
					Value:    "bar",
					Effect:   "NoSchedule",
				},
			},
		}, nil)

	nc.mocks.deployer.EXPECT().
		UpdateDeploy(ctx, &types.DeployUpdateReq{
			ResourceID: &ResourceID,
			ClusterID:  &resource.ClusterID,
			DeployExtend: types.DeployExtend{
				NodeAffinity: &corev1.NodeAffinity{
					RequiredDuringSchedulingIgnoredDuringExecution: &corev1.NodeSelector{
						NodeSelectorTerms: []corev1.NodeSelectorTerm{
							{
								MatchExpressions: []corev1.NodeSelectorRequirement{
									{
										Key:      "foo",
										Operator: corev1.NodeSelectorOpIn,
										Values:   []string{"bar"},
									},
								},
							},
						},
					},
				},
				Tolerations: []types.Toleration{
					{
						Key:      "foo",
						Operator: "Equal",
						Value:    "bar",
						Effect:   "NoSchedule",
					},
				},
			},
		}, deploy).
		Return(nil)

	err := nc.UpdateNotebook(ctx, &types.UpdateNotebookReq{
		ID:          20,
		CurrentUser: "testuser",
		ResourceID:  ResourceID,
	})
	require.NoError(t, err)
}

func TestNotebookComponentImpl_UpdateNotebook_PermissionDenied(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    21,
			CurrentUser: "testuser",
		}).
		Return(nil, nil, errors.New("permission denied"))

	err := nc.UpdateNotebook(ctx, &types.UpdateNotebookReq{
		ID:          21,
		CurrentUser: "testuser",
		ResourceID:  2,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "cannot find deploy for notebook")
}

func TestNotebookComponentImpl_UpdateNotebook_DeployRunning(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:        22,
		SvcName:   "notebook-svc",
		ClusterID: "1",
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    22,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	nc.mocks.deployer.EXPECT().
		Exist(ctx, types.DeployRequest{
			DeployID:  deploy.ID,
			SvcName:   deploy.SvcName,
			ClusterID: deploy.ClusterID,
		}).
		Return(true, nil)

	err := nc.UpdateNotebook(ctx, &types.UpdateNotebookReq{
		ID:          22,
		CurrentUser: "testuser",
		ResourceID:  2,
	})
	require.Error(t, err)
	require.ErrorIs(t, err, errorx.ErrDeployStopFirst)
}

func TestNotebookComponentImpl_UpdateNotebook_ResourceNotFound(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:        23,
		SvcName:   "notebook-svc",
		ClusterID: "1",
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    23,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	nc.mocks.deployer.EXPECT().
		Exist(ctx, types.DeployRequest{
			DeployID:  deploy.ID,
			SvcName:   deploy.SvcName,
			ClusterID: deploy.ClusterID,
		}).
		Return(false, nil)

	nc.mocks.stores.SpaceResourceMock().EXPECT().
		FindByID(ctx, int64(2)).
		Return(nil, errors.New("resource not found"))

	err := nc.UpdateNotebook(ctx, &types.UpdateNotebookReq{
		ID:          23,
		CurrentUser: "testuser",
		ResourceID:  2,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "cannot find resource")
}

func TestNotebookComponentImpl_UpdateNotebook_ResourceUnavailable(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:            24,
		SvcName:       "notebook-svc",
		ClusterID:     "1",
		OrderDetailID: 0,
	}
	resource := &database.SpaceResource{
		ID:        2,
		ClusterID: "1",
		Resources: `{"memory": "2Gi", "replicas": 1}`,
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    24,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	nc.mocks.deployer.EXPECT().
		Exist(ctx, types.DeployRequest{
			DeployID:  deploy.ID,
			SvcName:   deploy.SvcName,
			ClusterID: deploy.ClusterID,
		}).
		Return(false, nil)

	nc.mocks.stores.SpaceResourceMock().EXPECT().
		FindByID(ctx, int64(2)).
		Return(resource, nil)

	nc.mocks.components.repo.EXPECT().
		CheckAccountAndResource(ctx, types.CheckResourceAndAccountReq{UserName: "testuser", ClusterID: "1", OrderDetailID: 0, CurrentUser: "testuser"}, resource).
		Return(nil, errors.New("resource unavailable"))

	err := nc.UpdateNotebook(ctx, &types.UpdateNotebookReq{
		ID:          24,
		CurrentUser: "testuser",
		ResourceID:  2,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "resource is not available")
}

func TestNotebookComponentImpl_UpdateNotebook_MultiHostNotSupported(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:            25,
		SvcName:       "notebook-svc",
		ClusterID:     "1",
		OrderDetailID: 0,
	}
	resource := &database.SpaceResource{
		ID:        2,
		ClusterID: "1",
		Resources: `{"memory": "2Gi", "replicas": 2}`,
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    25,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	nc.mocks.deployer.EXPECT().
		Exist(ctx, types.DeployRequest{
			DeployID:  deploy.ID,
			SvcName:   deploy.SvcName,
			ClusterID: deploy.ClusterID,
		}).
		Return(false, nil)

	nc.mocks.stores.SpaceResourceMock().EXPECT().
		FindByID(ctx, int64(2)).
		Return(resource, nil)

	nc.mocks.components.repo.EXPECT().
		CheckAccountAndResource(ctx, types.CheckResourceAndAccountReq{UserName: "testuser", ClusterID: "1", OrderDetailID: 0, CurrentUser: "testuser"}, resource).
		Return(&types.CheckExclusiveResp{}, nil)

	err := nc.UpdateNotebook(ctx, &types.UpdateNotebookReq{
		ID:          25,
		CurrentUser: "testuser",
		ResourceID:  2,
	})
	require.Error(t, err)
}

func TestNotebookComponentImpl_UpdateNotebook_DeviceSeriesMismatch(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:            27,
		SvcName:       "notebook-svc",
		ClusterID:     "1",
		OrderDetailID: 0,
		ImageID:       "opencsghq/notebook:ubuntu-22.04-cann9.0.1-py311-torch2.7.1-npu-310p",
	}
	resource := &database.SpaceResource{
		ID:        2,
		ClusterID: "1",
		Resources: `{"npu":{"type":"Ascend910B4","num":"1"},"replicas":1}`,
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    27,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	nc.mocks.deployer.EXPECT().
		Exist(ctx, types.DeployRequest{
			DeployID:  deploy.ID,
			SvcName:   deploy.SvcName,
			ClusterID: deploy.ClusterID,
		}).
		Return(false, nil)

	nc.mocks.stores.SpaceResourceMock().EXPECT().
		FindByID(ctx, int64(2)).
		Return(resource, nil)

	nc.mocks.components.repo.EXPECT().
		CheckAccountAndResource(ctx, types.CheckResourceAndAccountReq{UserName: "testuser", ClusterID: "1", OrderDetailID: 0, CurrentUser: "testuser"}, resource).
		Return(&types.CheckExclusiveResp{}, nil)

	err := nc.UpdateNotebook(ctx, &types.UpdateNotebookReq{
		ID:          27,
		CurrentUser: "testuser",
		ResourceID:  2,
	})
	require.ErrorIs(t, err, errorx.ErrNotebookDeviceSeriesMismatch)
}

// TestNotebookComponentImpl_UpdateNotebook_DeviceSeriesMismatchByResourceName
// covers a SKU whose npu.type is generic and whose device series is only in the
// extended resource name the runner requests.
func TestNotebookComponentImpl_UpdateNotebook_DeviceSeriesMismatchByResourceName(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:            28,
		SvcName:       "notebook-svc",
		ClusterID:     "1",
		OrderDetailID: 0,
		ImageID:       "opencsghq/notebook:ubuntu-22.04-cann9.0.1-py311-torch2.7.1-npu-310p",
	}
	resource := &database.SpaceResource{
		ID:        2,
		ClusterID: "1",
		Resources: `{"npu":{"type":"ascend","resource_name":"huawei.com/Ascend910","num":"1"},"replicas":1}`,
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    28,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	nc.mocks.deployer.EXPECT().
		Exist(ctx, types.DeployRequest{
			DeployID:  deploy.ID,
			SvcName:   deploy.SvcName,
			ClusterID: deploy.ClusterID,
		}).
		Return(false, nil)

	nc.mocks.stores.SpaceResourceMock().EXPECT().
		FindByID(ctx, int64(2)).
		Return(resource, nil)

	nc.mocks.components.repo.EXPECT().
		CheckAccountAndResource(ctx, types.CheckResourceAndAccountReq{UserName: "testuser", ClusterID: "1", OrderDetailID: 0, CurrentUser: "testuser"}, resource).
		Return(&types.CheckExclusiveResp{}, nil)

	err := nc.UpdateNotebook(ctx, &types.UpdateNotebookReq{
		ID:          28,
		CurrentUser: "testuser",
		ResourceID:  2,
	})
	require.ErrorIs(t, err, errorx.ErrNotebookDeviceSeriesMismatch)
}

func TestNotebookComponentImpl_UpdateNotebook_UpdateDeployFails(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:            26,
		SvcName:       "notebook-svc",
		ClusterID:     "1",
		OrderDetailID: 0,
	}
	resource := &database.SpaceResource{
		ID:        2,
		ClusterID: "1",
		Resources: `{"memory": "2Gi", "replicas": 1}`,
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    26,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	nc.mocks.deployer.EXPECT().
		Exist(ctx, types.DeployRequest{
			DeployID:  deploy.ID,
			SvcName:   deploy.SvcName,
			ClusterID: deploy.ClusterID,
		}).
		Return(false, nil)

	nc.mocks.stores.SpaceResourceMock().EXPECT().
		FindByID(ctx, int64(2)).
		Return(resource, nil)

	nc.mocks.components.repo.EXPECT().
		CheckAccountAndResource(ctx, types.CheckResourceAndAccountReq{UserName: "testuser", ClusterID: "1", OrderDetailID: 0, CurrentUser: "testuser"}, resource).
		Return(&types.CheckExclusiveResp{}, nil)

	nc.mocks.deployer.EXPECT().
		UpdateDeploy(ctx, &types.DeployUpdateReq{
			ResourceID: &resource.ID,
			ClusterID:  &resource.ClusterID,
		}, deploy).
		Return(errors.New("update failed"))

	err := nc.UpdateNotebook(ctx, &types.UpdateNotebookReq{
		ID:          26,
		CurrentUser: "testuser",
		ResourceID:  2,
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "update failed")
}
func TestNotebookComponentImpl_StartNotebook_Success(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:        30,
		SvcName:   "notebook-svc",
		ClusterID: "1",
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    30,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	nc.mocks.deployer.EXPECT().
		Exist(ctx, types.DeployRequest{
			DeployID:  deploy.ID,
			SvcName:   deploy.SvcName,
			ClusterID: deploy.ClusterID,
		}).
		Return(false, nil)

	nc.mocks.deployer.EXPECT().
		StartDeploy(ctx, deploy).
		Return(nil)

	err := nc.StartNotebook(ctx, &types.StartNotebookReq{
		ID:          30,
		CurrentUser: "testuser",
	})
	require.NoError(t, err)
}

func TestNotebookComponentImpl_StartNotebook_PermissionDenied(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    31,
			CurrentUser: "testuser",
		}).
		Return(nil, nil, errors.New("permission denied"))

	err := nc.StartNotebook(ctx, &types.StartNotebookReq{
		ID:          31,
		CurrentUser: "testuser",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "cannot find deploy for notebook")
}

func TestNotebookComponentImpl_StartNotebook_AlreadyStarted(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:        32,
		SvcName:   "notebook-svc",
		ClusterID: "1",
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    32,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	nc.mocks.deployer.EXPECT().
		Exist(ctx, types.DeployRequest{
			DeployID:  deploy.ID,
			SvcName:   deploy.SvcName,
			ClusterID: deploy.ClusterID,
		}).
		Return(true, nil)

	err := nc.StartNotebook(ctx, &types.StartNotebookReq{
		ID:          32,
		CurrentUser: "testuser",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "deploy already started")
}

func TestNotebookComponentImpl_StartNotebook_ExistCheckFails(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:        33,
		SvcName:   "notebook-svc",
		ClusterID: "1",
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    33,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	nc.mocks.deployer.EXPECT().
		Exist(ctx, types.DeployRequest{
			DeployID:  deploy.ID,
			SvcName:   deploy.SvcName,
			ClusterID: deploy.ClusterID,
		}).
		Return(false, errors.New("exist check error"))

	err := nc.StartNotebook(ctx, &types.StartNotebookReq{
		ID:          33,
		CurrentUser: "testuser",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "check notebook exists")
}

func TestNotebookComponentImpl_StartNotebook_StartDeployFails(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:        34,
		SvcName:   "notebook-svc",
		ClusterID: "1",
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    34,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	nc.mocks.deployer.EXPECT().
		Exist(ctx, types.DeployRequest{
			DeployID:  deploy.ID,
			SvcName:   deploy.SvcName,
			ClusterID: deploy.ClusterID,
		}).
		Return(false, nil)

	nc.mocks.deployer.EXPECT().
		StartDeploy(ctx, deploy).
		Return(errors.New("start error"))

	err := nc.StartNotebook(ctx, &types.StartNotebookReq{
		ID:          34,
		CurrentUser: "testuser",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "fail to start notebook")
}
func TestNotebookComponentImpl_StopNotebook_Success(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:        40,
		SvcName:   "notebook-svc",
		ClusterID: "1",
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    40,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	deployRepo := types.DeployRequest{
		DeployID:  deploy.ID,
		SvcName:   deploy.SvcName,
		ClusterID: deploy.ClusterID,
	}

	nc.mocks.deployer.EXPECT().
		Stop(ctx, deployRepo).
		Return(nil)

	nc.mocks.deployer.EXPECT().
		Exist(ctx, deployRepo).
		Return(false, nil)

	nc.mocks.stores.DeployTaskMock().EXPECT().
		StopDeployByID(ctx, deploy.ID).
		Return(nil)

	err := nc.StopNotebook(ctx, &types.StopNotebookReq{
		ID:          40,
		CurrentUser: "testuser",
	})
	require.NoError(t, err)
}

func TestNotebookComponentImpl_StopNotebook_PermissionDenied(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    41,
			CurrentUser: "testuser",
		}).
		Return(nil, nil, errors.New("permission denied"))

	err := nc.StopNotebook(ctx, &types.StopNotebookReq{
		ID:          41,
		CurrentUser: "testuser",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "permission denied")
}

func TestNotebookComponentImpl_StopNotebook_StopFails(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:        42,
		SvcName:   "notebook-svc",
		ClusterID: "1",
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    42,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	deployRepo := types.DeployRequest{
		DeployID:  deploy.ID,
		SvcName:   deploy.SvcName,
		ClusterID: deploy.ClusterID,
	}

	nc.mocks.deployer.EXPECT().
		Stop(ctx, deployRepo).
		Return(errors.New("stop error"))

	err := nc.StopNotebook(ctx, &types.StopNotebookReq{
		ID:          42,
		CurrentUser: "testuser",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "fail to stop notebook")
}

func TestNotebookComponentImpl_StopNotebook_ExistCheckFails(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:        43,
		SvcName:   "notebook-svc",
		ClusterID: "1",
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    43,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	deployRepo := types.DeployRequest{
		DeployID:  deploy.ID,
		SvcName:   deploy.SvcName,
		ClusterID: deploy.ClusterID,
	}

	nc.mocks.deployer.EXPECT().
		Stop(ctx, deployRepo).
		Return(nil)

	nc.mocks.deployer.EXPECT().
		Exist(ctx, deployRepo).
		Return(false, errors.New("exist check error"))

	err := nc.StopNotebook(ctx, &types.StopNotebookReq{
		ID:          43,
		CurrentUser: "testuser",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "exist check error")
}

func TestNotebookComponentImpl_StopNotebook_StillExistsAfterStop(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:        44,
		SvcName:   "notebook-svc",
		ClusterID: "1",
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    44,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	deployRepo := types.DeployRequest{
		DeployID:  deploy.ID,
		SvcName:   deploy.SvcName,
		ClusterID: deploy.ClusterID,
	}

	nc.mocks.deployer.EXPECT().
		Stop(ctx, deployRepo).
		Return(nil)

	nc.mocks.deployer.EXPECT().
		Exist(ctx, deployRepo).
		Return(true, nil)

	err := nc.StopNotebook(ctx, &types.StopNotebookReq{
		ID:          44,
		CurrentUser: "testuser",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "fail to stop notebook instance")
}

func TestNotebookComponentImpl_StopNotebook_StopDeployByIDFails(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:        45,
		SvcName:   "notebook-svc",
		ClusterID: "1",
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    45,
			CurrentUser: "testuser",
		}).
		Return(user, deploy, nil)

	deployRepo := types.DeployRequest{
		DeployID:  deploy.ID,
		SvcName:   deploy.SvcName,
		ClusterID: deploy.ClusterID,
	}

	nc.mocks.deployer.EXPECT().
		Stop(ctx, deployRepo).
		Return(nil)

	nc.mocks.deployer.EXPECT().
		Exist(ctx, deployRepo).
		Return(false, nil)

	nc.mocks.stores.DeployTaskMock().EXPECT().
		StopDeployByID(ctx, deploy.ID).
		Return(errors.New("db error"))

	err := nc.StopNotebook(ctx, &types.StopNotebookReq{
		ID:          45,
		CurrentUser: "testuser",
	})
	require.Error(t, err)
	require.Contains(t, err.Error(), "fail to stop notebook instance")
}

func TestNotebookComponentImpl_StatusNotebook(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:        46,
		Type:      types.NotebookType,
		SvcName:   "notebook-svc",
		ClusterID: "1",
	}

	nc.mocks.components.repo.EXPECT().CheckDeployPermissionForUser(ctx, types.DeployActReq{
		DeployID:    46,
		CurrentUser: "testuser",
	}).Return(user, deploy, nil)

	status, err := nc.StatusNotebook(ctx, &types.StatusNotebookReq{
		ID:          46,
		CurrentUser: "testuser",
	})
	require.NoError(t, err)
	require.Equal(t, "Pending", status)
}

func TestNotebookComponentImpl_LogsNotebook(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	user := &database.User{ID: 1, Username: "testuser"}
	deploy := &database.Deploy{
		ID:        47,
		ClusterID: "1",
	}

	m := &deployer.MultiLogReader{}
	nc.mocks.deployer.EXPECT().InstanceLogs(ctx, types.DeployRequest{
		DeployID:     deploy.ID,
		SvcName:      deploy.SvcName,
		InstanceName: "instance-name",
	}).Return(m, nil)

	nc.mocks.components.repo.EXPECT().CheckDeployPermissionForUser(ctx, types.DeployActReq{
		DeployID:    47,
		CurrentUser: "testuser",
	}).Return(user, deploy, nil)

	reader, err := nc.LogsNotebook(ctx, &types.StatusNotebookReq{
		ID:           47,
		CurrentUser:  "testuser",
		InstanceName: "instance-name",
	})
	require.NoError(t, err)
	require.NotNil(t, reader)
}

// Regression test for the org-member operate path: CheckDeployOperateAccess
// returns the OPERATOR (an org write member, not the deploy creator), and the
// store must match the deploy by id only so the delete succeeds. The old
// implementation passed the operator's user.ID into a store query filtered by
// user_id (the creator), which affected zero rows and failed the delete.
func TestNotebookComponentImpl_DeleteNotebook_OrgMemberOperator(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	// operator is an org member, not the creator (creator user.ID would be 1)
	operator := &database.User{ID: 777, Username: "orgmember"}
	deploy := &database.Deploy{
		ID:        60,
		Type:      types.NotebookType,
		SvcName:   "notebook-svc",
		ClusterID: "1",
		UserID:    1,
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    60,
			CurrentUser: "orgmember",
		}).
		Return(operator, deploy, nil)

	nc.mocks.deployer.EXPECT().
		Purge(ctx, types.DeployRequest{
			SpaceID:   0,
			DeployID:  deploy.ID,
			SvcName:   deploy.SvcName,
			ClusterID: deploy.ClusterID,
		}).
		Return(nil)

	nc.mocks.stores.DeployTaskMock().EXPECT().
		DeleteDeployByID(ctx, deploy.ID).
		Return(nil)

	err := nc.DeleteNotebook(ctx, &types.DeleteNotebookReq{
		ID:          60,
		CurrentUser: "orgmember",
	})
	require.NoError(t, err)
}

// Regression test for the org-member operate path on stop: the operator (an
// org write member, not the creator) must be able to stop the instance because
// the store matches by deploy id only.
func TestNotebookComponentImpl_StopNotebook_OrgMemberOperator(t *testing.T) {
	ctx := context.TODO()
	nc := initializeTestNotebookComponent(ctx, t)
	operator := &database.User{ID: 777, Username: "orgmember"}
	deploy := &database.Deploy{
		ID:        61,
		SvcName:   "notebook-svc",
		ClusterID: "1",
		UserID:    1,
	}

	nc.mocks.components.repo.EXPECT().
		CheckDeployOperateAccess(ctx, types.DeployActReq{
			DeployID:    61,
			CurrentUser: "orgmember",
		}).
		Return(operator, deploy, nil)

	deployRepo := types.DeployRequest{
		DeployID:  deploy.ID,
		SvcName:   deploy.SvcName,
		ClusterID: deploy.ClusterID,
	}

	nc.mocks.deployer.EXPECT().
		Stop(ctx, deployRepo).
		Return(nil)
	nc.mocks.deployer.EXPECT().
		Exist(ctx, deployRepo).
		Return(false, nil)
	nc.mocks.stores.DeployTaskMock().EXPECT().
		StopDeployByID(ctx, deploy.ID).
		Return(nil)

	err := nc.StopNotebook(ctx, &types.StopNotebookReq{
		ID:          61,
		CurrentUser: "orgmember",
	})
	require.NoError(t, err)
}

func TestSpaceResourceNotebookIsolation(t *testing.T) {
	ctx := t.Context()
	nc := initializeTestNotebookComponent(ctx, t)
	nc.mocks.stores.UserMock().EXPECT().FindByUsername(ctx, "testuser", types.UserWithAdminPermissions).Return(database.User{ID: 1, Username: "testuser"}, nil)
	nc.mocks.components.repo.EXPECT().CheckCurrentUserPermission(ctx, "testuser", "testuser", rebac.NamespaceCanWrite).Return(true, nil)
	nc.mocks.stores.RuntimeFrameworkMock().EXPECT().FindEnabledByID(ctx, int64(1)).Return(&database.RuntimeFramework{ID: 1}, nil)
	nc.mocks.stores.SpaceResourceMock().EXPECT().FindByID(ctx, int64(5)).Return(&database.SpaceResource{ID: 5, Scenarios: int64(types.ScenarioSubstrateActor)}, nil)
	_, err := nc.CreateNotebook(ctx, &types.CreateNotebookReq{CurrentUser: "testuser", ResourceID: 5, RuntimeFrameworkID: 1})
	require.ErrorIs(t, err, errorx.ErrBadRequest)
}
