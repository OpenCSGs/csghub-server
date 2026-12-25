package dashscope

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"opencsg.com/csghub-server/aigateway/types"
)

// qwen3TTSVoices is the static preset voice list shared by Qwen3-TTS Flash
// (non-realtime) and Qwen3-TTS Flash Realtime. Bailian exposes no HTTP voice
// listing endpoint for these models, so the gateway serves the documented
// preset names directly.
var qwen3TTSVoices = []string{
	"Cherry", "Serena", "Ethan", "Chelsie", "Momo", "Vivian", "Moon", "Maia",
	"Kai", "Nofish", "Bella", "Jennifer", "Ryan", "Katerina", "Aiden",
	"Eldric Sage", "Mia", "Mochi", "Bellona", "Vincent", "Bunny", "Neil",
	"Elias", "Arthur", "Nini", "Seren", "Pip", "Stella", "Bodega", "Sonrisa",
	"Alek", "Dolce", "Sohee", "Ono Anna", "Lenn", "Emilien", "Andre",
	"Radio Gol", "Jada", "Dylan", "Li", "Marcus", "Roy", "Peter", "Sunny",
	"Eric", "Rocky", "Kiki",
}

type speechVoiceEntry struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
}

type speechVoicesResponse struct {
	Voices []speechVoiceEntry `json:"voices"`
}

// VoicesResponse returns the static Qwen3-TTS preset voice list for Bailian
// TTS models.
func VoicesResponse() speechVoicesResponse {
	voices := make([]speechVoiceEntry, 0, len(qwen3TTSVoices))
	for _, name := range qwen3TTSVoices {
		voices = append(voices, speechVoiceEntry{
			Name:        name,
			Description: "Qwen3-TTS preset voice " + name,
		})
	}
	return speechVoicesResponse{Voices: voices}
}

// RejectVoiceManagement answers voice create/update/delete requests for
// Bailian TTS models, which do not support custom voice management.
func RejectVoiceManagement(c *gin.Context) {
	c.JSON(http.StatusBadRequest, gin.H{"error": types.Error{
		Code:    types.ErrCodeUnsupportedFeature,
		Message: "voice management is not supported for this model",
		Type:    types.ErrTypeInvalidRequest,
	}})
}
