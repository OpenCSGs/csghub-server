//go:build !ee && !saas

package mirror

import "opencsg.com/csghub-server/builder/store/database"

func startOrphanReconciler(*database.DB) func() { return func() {} }
