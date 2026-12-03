package component

import (
	"fmt"
	"opencsg.com/csghub-server/common/types"
)

func validateAutoRoutingConfigTransition(oldName string, oldMetadata map[string]any, name string, metadata map[string]any, upstreamCount int) error {
	oldMarked, marked := types.IsAutoRoutingConfig(oldMetadata), types.IsAutoRoutingConfig(metadata)
	invalid := func(reason string) error { return fmt.Errorf("%w: %s", ErrInvalidLLMConfig, reason) }
	if oldMarked && (!marked || name != types.AutoRoutingModelName) {
		return invalid("auto routing config name and marker are immutable")
	}
	if !marked {
		return nil
	}
	if oldName != "" && !oldMarked {
		return invalid("cannot convert a physical model into auto routing config")
	}
	if name != types.AutoRoutingModelName {
		return invalid("auto routing config requires model_name auto")
	}
	if upstreamCount != 0 {
		return invalid("auto routing config cannot have upstreams")
	}
	if _, err := types.ParseAutoRoutingConfig(metadata); err != nil {
		return invalid(err.Error())
	}
	return nil
}
