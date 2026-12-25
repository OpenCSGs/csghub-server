package types

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

func TestModerationConfigInputPreservesOmittedSections(t *testing.T) {
	current := ModerationAliyunConfig{
		Region: "cn-shanghai", Endpoint: "green-cip.cn-shanghai.aliyuncs.com",
		OSSBucket: "bucket", CredentialConfigured: true,
	}
	var legacy ModerationConfigInput
	require.NoError(t, json.Unmarshal([]byte(`{"revision":2,"enabled":true,"check_chain":["aliyun_green"],"static_dict":null}`), &legacy))
	require.Nil(t, legacy.Aliyun)
	require.Nil(t, legacy.StaticDict)
	cfg := legacy.Config(current, "dict_a")
	require.Equal(t, current, cfg.Aliyun)
	require.Equal(t, "dict_a", cfg.StaticDict)
	require.EqualValues(t, 2, cfg.Revision)

	var currentVersion ModerationConfigInput
	require.NoError(t, json.Unmarshal([]byte(`{"aliyun":{"region":"","credential_configured":false},"static_dict":""}`), &currentVersion))
	require.NotNil(t, currentVersion.Aliyun)
	require.NotNil(t, currentVersion.StaticDict)
	cfg = currentVersion.Config(current, "dict_a")
	require.Empty(t, cfg.Aliyun.Region)
	require.Empty(t, cfg.StaticDict)
}
