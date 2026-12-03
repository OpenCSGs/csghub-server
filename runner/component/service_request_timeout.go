package component

import (
	"opencsg.com/csghub-server/common/config"
	"opencsg.com/csghub-server/common/types"
)

// requestTimeoutSeconds selects the total Knative request limit for new services.
// DeployType also identifies legacy Space requests without a RepoType.
func (s *serviceComponentImpl) requestTimeoutSeconds(req types.SVCRequest) int64 {
	timeout := s.env.Model.RequestTimeoutSeconds
	if req.RepoType == string(types.SpaceRepo) || (req.RepoType == "" && req.DeployType == types.SpaceType) {
		timeout = s.env.Space.RequestTimeoutSeconds
	}
	if timeout <= 0 {
		return config.DefaultServiceRequestTimeoutSeconds
	}
	return timeout
}
