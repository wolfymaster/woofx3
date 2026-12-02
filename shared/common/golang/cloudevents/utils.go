package cloudevents

import (
	"encoding/json"
	"strconv"

	ce "github.com/cloudevents/sdk-go/v2"
)

func Encode(event interface{}) ([]byte, error) {
	return json.Marshal(event)
}

// Decode decodes JSON data into the destination.
// dst must be a pointer to the target type (e.g., &myStruct, &mySlice).
func Decode[T any](data []byte, dst *T) error {
	return json.Unmarshal(data, dst)
}

// wireSpecVersion is the specversion the bus contracts and the db outbox emit.
// The SDK only knows the CloudEvents value sdkSpecVersion, so it rejects the
// wire value on decode.
const (
	wireSpecVersion = "1.0.0"
	sdkSpecVersion  = "1.0"
)

// DecodeEvent decodes a bus envelope into an SDK event, mapping the contracts'
// specversion onto the one the SDK accepts. Every decoder of bus CloudEvents
// goes through it.
func DecodeEvent(data []byte, evt *ce.Event) error {
	var envelope map[string]json.RawMessage
	if err := json.Unmarshal(data, &envelope); err != nil {
		return err
	}
	if string(envelope["specversion"]) == strconv.Quote(wireSpecVersion) {
		envelope["specversion"] = json.RawMessage(strconv.Quote(sdkSpecVersion))
		var err error
		if data, err = json.Marshal(envelope); err != nil {
			return err
		}
	}
	return evt.UnmarshalJSON(data)
}
