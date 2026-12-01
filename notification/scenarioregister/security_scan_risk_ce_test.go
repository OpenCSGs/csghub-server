//go:build !ee && !saas

package scenarioregister

import (
	"testing"

	"github.com/stretchr/testify/require"
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
	"opencsg.com/csghub-server/notification/scenariomgr"
)

func TestSecurityScanRiskScenarioAbsentInCE(t *testing.T) {
	Register(scenariomgr.NewDataProvider(nil, &config.Config{}))
	_, registered := scenariomgr.GetScenario(types.MessageScenarioSecurityScanRisk)
	require.False(t, registered)
}
