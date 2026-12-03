//go:build !ee && !saas

package handler

import "opencsg.com/csghub-server/common/config"

func (h *OpenAIHandlerImpl) configureUpstreamLoadRouter(_ *config.Config) {}
