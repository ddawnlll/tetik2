package marketdata

import "encoding/json"

func unmarshalJSON(body string, value any) error {
	if err := json.Unmarshal([]byte(body), value); err != nil {
		return &decodeError{message: err.Error()}
	}
	return nil
}
