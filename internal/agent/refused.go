package agent

import (
	"encoding/json"
	"fmt"
	"regexp"
)

// refused describes an answer that is not a success, without the text of the service.
func refused(status int, body []byte) error {
	return fmt.Errorf("model returned %d: %s", status, kind(body))
}

// kind finds the short error type in a refused answer, for example "invalid_api_key".
// The rest of the answer is dropped, because some services repeat the key or the question in it.
func kind(body []byte) string {
	var a struct {
		Error struct{ Type, Code any }
	}
	if json.Unmarshal(body, &a) == nil {
		for _, v := range []any{a.Error.Code, a.Error.Type} {
			if s, ok := v.(string); ok && kindForm.MatchString(s) {
				return s
			}
		}
	}
	return "unknown"
}

var kindForm = regexp.MustCompile(`^[a-z]+(_[a-z]+){0,5}$`)
