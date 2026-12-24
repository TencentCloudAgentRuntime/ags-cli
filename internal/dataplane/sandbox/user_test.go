package sandbox

import "testing"

func TestIsUnknownDefaultUserBody(t *testing.T) {
	for _, tc := range []struct {
		body string
		want bool
	}{
		{" \tinvalid username: 'user'\n", true},
		{"error looking up user 'user': user: unknown user user", true},
		{` {"message":"  invalid username: 'user'\n"} `, true},
		{`{"code":401,"message":"error looking up user 'user': user: unknown user user"}`, true},
		{"", false},
		{"invalid username: 'other'", false},
		{"token rejected: invalid username: 'user'", false},
		{`{"message":"invalid username: 'user'"} trailing`, false},
		{`{"error":"invalid username: 'user'"}`, false},
		{`{"message":401}`, false},
	} {
		if got := IsUnknownDefaultUserBody([]byte(tc.body)); got != tc.want {
			t.Errorf("IsUnknownDefaultUserBody(%q) = %v, want %v", tc.body, got, tc.want)
		}
	}
}
