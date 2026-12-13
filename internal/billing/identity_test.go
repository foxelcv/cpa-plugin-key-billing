package billing

import "testing"

// Vectors come from CLIProxyAPI's session.CallerScope; regenerate them with the host implementation.
func TestCallerScopeMatchesHostVectors(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{
			name:  "api key",
			input: "sk-test-key-0001",
			want:  "6df3f70e71486751d90152257b4a86ead883a8861692be5221363c2077dd540f",
		},
		{
			name:  "short principal",
			input: "hello",
			want:  "a7db0244a3a1996a99259fd55d99ca80f57f2d41f96bb93942cdd40f2fef4cd1",
		},
		{
			name:  "empty is not attributable",
			input: "",
			want:  "",
		},
		{
			name:  "surrounding whitespace is trimmed like the host does",
			input: "  sk-test-key-0001\t",
			want:  "6df3f70e71486751d90152257b4a86ead883a8861692be5221363c2077dd540f",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := CallerScope(test.input); got != test.want {
				t.Fatalf("CallerScope(%q) = %q, want %q", test.input, got, test.want)
			}
		})
	}
}

func TestPreviewKeyDoesNotLeakShortKeys(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string
	}{
		{name: "empty", input: "", want: ""},
		{name: "short keys are fully masked", input: "sk-123", want: "******"},
		{name: "boundary length is fully masked", input: "123456789012", want: "************"},
		{name: "long keys keep head and tail", input: "sk-test-key-0001", want: "sk-tes…0001"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := PreviewKey(test.input); got != test.want {
				t.Fatalf("PreviewKey(%q) = %q, want %q", test.input, got, test.want)
			}
		})
	}
}

// TestCallerScope_GoldenVector pins CallerScope to the vectors in CLIProxyAPI's
// sdk/cliproxy/session/caller_scope_golden_test.go. The plugin writes these scopes into
// moderation.trust_policy.callers and the host compares them with its own CallerScope,
// so both sides must change together: update the host file and this one in the same step.
func TestCallerScope_GoldenVector(t *testing.T) {
	tests := []struct {
		input string
		want  string
	}{
		{"sk-test-key", "77d0733fdace02160ead9f5ff92daef6ecd5ca24362eacc0eaafb71a5e92a940"},
		{"  sk-test-key\t", "77d0733fdace02160ead9f5ff92daef6ecd5ca24362eacc0eaafb71a5e92a940"},
		{"sk-test-key-2", "7b36945081bd3f95cda72f5f396c34430a311190d47761c91ef1303a500f93f3"},
		{"key with spaces", "9fcceaab049dd6dbbd569ecca758de77e19f5224117ab287486074c3c1e73d40"},
		{"unicode-密钥-1", "1a658ed67a1fd6c4b2e9211258750dd2bac44c07d1309dbd3ca93a542d037f83"},
		{"a", "c9a947e6cfeaa58406c5e5245b2336b919635eb23bde42910e745e8bf44d3608"},
		{"", ""},
		{"   ", ""},
	}
	for _, tt := range tests {
		if got := CallerScope(tt.input); got != tt.want {
			t.Errorf("CallerScope(%q) = %q, want %q", tt.input, got, tt.want)
		}
	}
}
