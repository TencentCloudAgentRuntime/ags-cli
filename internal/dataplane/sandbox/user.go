package sandbox

import (
	"bytes"
	"encoding/json"
	"strings"
)

// UnknownDefaultUserMessage is the canonical envd rejection for the default user.
const UnknownDefaultUserMessage = "invalid username: 'user'"

// IsUnknownDefaultUserBody recognizes only envd's missing default account errors.
func IsUnknownDefaultUserBody(body []byte) bool {
	body = bytes.TrimSpace(body)
	message := string(body)
	if len(body) > 0 && body[0] == '{' {
		var response struct{ Message string }
		if json.Unmarshal(body, &response) != nil {
			return false
		}
		message = strings.TrimSpace(response.Message)
	}
	return message == UnknownDefaultUserMessage || message == "error looking up user 'user': user: unknown user user"
}
