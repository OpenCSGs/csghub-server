//go:build !ee && !saas

package deploy

import (
	"time"

	"opencsg.com/csghub-server/builder/store/database"
)

func (d *deployer) startAcctMeteringSubstrate(_ map[string]string, _ map[string]database.ClusterInfo, _ time.Time) {
}
