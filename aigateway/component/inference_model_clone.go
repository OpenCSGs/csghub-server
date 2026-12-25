package component

import (
	"maps"
	"slices"

	"opencsg.com/csghub-server/aigateway/types"
	common "opencsg.com/csghub-server/common/types"
)

func copyPointer[T any](value *T) *T {
	if value == nil {
		return nil
	}
	clone := *value
	return &clone
}

func cloneInferenceModel(model types.Model) types.Model {
	model.Metadata = cloneModelMetadata(model.Metadata)
	model.IsPinned = copyPointer(model.IsPinned)
	model.RateLimit = copyPointer(model.RateLimit)
	model.RoutingPolicy.WeightedRendezvous = copyPointer(model.RoutingPolicy.WeightedRendezvous)
	hw := &model.Hardware
	for _, cpu := range []*common.Processor{&hw.Gpu, &hw.Npu, &hw.Gcu, &hw.Mlu, &hw.Dcu, &hw.GPGpu, &hw.Tpu} {
		cpu.Labels = maps.Clone(cpu.Labels)
	}
	hw.Cpu.Labels = maps.Clone(hw.Cpu.Labels)
	model.Upstreams = slices.Clone(model.Upstreams)
	for i := range model.Upstreams {
		u := &model.Upstreams[i]
		u.SupportedEndpoints = maps.Clone(u.SupportedEndpoints)
		u.Tags = maps.Clone(u.Tags)
		u.CapacityPolicy = copyPointer(u.CapacityPolicy)
		if reasoning := copyPointer(u.ReasoningConfig); reasoning != nil {
			reasoning.Levels = slices.Clone(reasoning.Levels)
			reasoning.Requests = maps.Clone(reasoning.Requests)
			for protocol, levels := range reasoning.Requests {
				reasoning.Requests[protocol] = maps.Clone(levels)
				for level, fields := range levels {
					reasoning.Requests[protocol][level] = cloneModelMetadata(fields)
				}
			}
			u.ReasoningConfig = reasoning
		}
		u.Metadata = cloneInferenceUpstreamMetadata(u.Metadata)
	}
	return model
}

func cloneInferenceUpstreamMetadata(metadata *common.UpstreamMetadata) *common.UpstreamMetadata {
	clone := copyPointer(metadata)
	if clone == nil {
		return nil
	}
	if model := copyPointer(clone.InternalModelInfo); model != nil {
		model.Tasks = slices.Clone(model.Tasks)
		clone.InternalModelInfo = model
	}
	if adapter := copyPointer(clone.ResponsesChatAdapter); adapter != nil {
		if reasoning := copyPointer(adapter.ReasoningRequest); reasoning != nil {
			reasoning.EnableExtra = cloneModelMetadata(reasoning.EnableExtra)
			reasoning.DisableExtra = cloneModelMetadata(reasoning.DisableExtra)
			adapter.ReasoningRequest = reasoning
		}
		clone.ResponsesChatAdapter = adapter
	}
	return clone
}

func cloneModelMetadata(metadata map[string]any) map[string]any {
	cloned := maps.Clone(metadata)
	for key, value := range cloned {
		cloned[key] = cloneModelMetadataValue(value)
	}
	return cloned
}

func cloneModelMetadataValue(value any) any {
	switch v := value.(type) {
	case map[string]any:
		return cloneModelMetadata(v)
	case []any:
		result := slices.Clone(v)
		for i, item := range result {
			result[i] = cloneModelMetadataValue(item)
		}
		return result
	case []string:
		return slices.Clone(v)
	case types.ModelScenePrice:
		// Inference carries base pricing only.
		v.InputTokenPrice = cloneModelTokenPrice(v.InputTokenPrice)
		v.OutputTokenPrice = cloneModelTokenPrice(v.OutputTokenPrice)
		v.TokenPrice = cloneModelTokenPrice(v.TokenPrice)
		v.ModalPrices = slices.Clone(v.ModalPrices)
		for i, p := range v.ModalPrices {
			v.ModalPrices[i] = copyPointer(p)
		}
		return v
	default:
		return value
	}
}

func cloneModelTokenPrice(price *types.ModelTokenPrice) *types.ModelTokenPrice {
	p := copyPointer(price)
	if p != nil {
		p.CachedPricePerMillion = copyPointer(p.CachedPricePerMillion)
	}
	return p
}
