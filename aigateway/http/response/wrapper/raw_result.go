package wrapper

import "opencsg.com/csghub-server/aigateway/types"

// visionMaxRawResultBytes bounds the upstream body accepted for a vision
// response that carries raw_result. The check applies only when the client asked
// for raw_response=true; ordinary large responses (for example a png mask
// response) are not affected. The limit is approximate: it counts upstream body
// bytes, while the serialized raw_result may be slightly larger because
// json.Marshal escapes HTML characters.
//
// It is a var only so tests can lower it; production code must not change it.
var visionMaxRawResultBytes = 8 << 20 // 8MB

// checkRawResult reports whether a raw_response response exceeds the limit.
// It returns nil when the client did not ask for raw_result or the body fits.
func checkRawResult(body []byte, raw bool, limit int) *types.RawResponseTooLargeError {
	if !raw || len(body) <= limit {
		return nil
	}
	return &types.RawResponseTooLargeError{Limit: limit, Actual: len(body)}
}
