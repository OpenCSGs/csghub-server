package types

import (
	"bytes"
	"encoding/json"
	"errors"
	"unicode/utf8"

	"github.com/buger/jsonparser"
)

var errNotPlainResponsesDelta = errors.New("not a plain Responses text delta")

// PlainResponsesTextDelta recognizes the common event shape with no fields
// that require ID rewriting, usage processing, or response capture.
func PlainResponsesTextDelta(data []byte) (string, bool) {
	if !bytes.Contains(data, []byte("response.output_text.delta")) || !json.Valid(data) || !utf8.Valid(data) {
		return "", false
	}
	var delta string
	var seen uint8
	err := jsonparser.ObjectEach(data, func(key, value []byte, kind jsonparser.ValueType, _ int) error {
		var bit uint8
		switch string(key) {
		case "type":
			if kind != jsonparser.String || !bytes.Equal(value, []byte("response.output_text.delta")) {
				return errNotPlainResponsesDelta
			}
			bit = 1
		case "delta":
			if kind != jsonparser.String {
				return errNotPlainResponsesDelta
			}
			var err error
			delta, err = jsonparser.ParseString(value)
			if err != nil {
				return err
			}
			bit = 2
		case "item_id":
			if kind != jsonparser.String {
				return errNotPlainResponsesDelta
			}
			bit = 4
		case "output_index":
			bit = 8
		case "content_index":
			bit = 16
		case "sequence_number":
			bit = 32
		default:
			return errNotPlainResponsesDelta
		}
		if bit >= 8 {
			if kind != jsonparser.Number {
				return errNotPlainResponsesDelta
			}
			if _, err := jsonparser.ParseInt(value); err != nil {
				return err
			}
		}
		if seen&bit != 0 {
			return errNotPlainResponsesDelta
		}
		seen |= bit
		return nil
	})
	return delta, err == nil && seen&3 == 3
}
