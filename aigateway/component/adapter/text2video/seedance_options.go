package text2video

type seedanceOptions struct {
	Content             seedanceContent `json:"content"`
	GenerateAudio       *bool           `json:"generate_audio"`
	Watermark           *bool           `json:"watermark"`
	Seed                *int64          `json:"seed"`
	adaptiveRatio       bool
	containsInlineMedia bool
}

type seedanceContent []seedanceReference

type seedanceMediaURL struct {
	URL string `json:"url"`
}

type seedanceReference struct {
	Type     string            `json:"type"`
	Role     string            `json:"role,omitempty"`
	ImageURL *seedanceMediaURL `json:"image_url,omitempty"`
	AudioURL *seedanceMediaURL `json:"audio_url,omitempty"`
	VideoURL *seedanceMediaURL `json:"video_url,omitempty"`
}

func (o seedanceOptions) apply(payload map[string]any) {
	if o.GenerateAudio != nil {
		payload["generate_audio"] = *o.GenerateAudio
	}
	if o.Watermark != nil {
		payload["watermark"] = *o.Watermark
	}
	if o.Seed != nil {
		payload["seed"] = *o.Seed
	}
}
