package plugin

import "testing"

func TestIsTokenCountEndpoint(t *testing.T) {
	cases := map[string]bool{
		"/v1/messages/count_tokens":  true,
		"/v1/messages/count_tokens/": true,
		"/v1/messages":               false,
		"/v1/responses":              false,
		"":                           false,
	}
	for in, want := range cases {
		if got := isTokenCountEndpoint(in); got != want {
			t.Errorf("isTokenCountEndpoint(%q)=%v want %v", in, got, want)
		}
	}
}
