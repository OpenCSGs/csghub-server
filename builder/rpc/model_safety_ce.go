//go:build !saas

package rpc

import (
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

func NewModelSafetyScan(*config.Config) types.ModelSafetyScan { return nil }
