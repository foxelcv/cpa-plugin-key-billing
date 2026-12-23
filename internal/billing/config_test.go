package billing

import "testing"

func TestDecodeConfigDefaults(t *testing.T) {
	cfg, errDecode := DecodeConfig([]byte("enabled: true\npriority: 10\nstore:\n  id: cpa-key-billing\n  version: 0.5.1\n"))
	if errDecode != nil {
		t.Fatalf("DecodeConfig: %v", errDecode)
	}
	if !cfg.Enabled || cfg.Debug || cfg.CodexFastModeBilling || cfg.AllowUnpricedModels || cfg.AudioReferencePrices ||
		cfg.HostSupportsAudioTokens || cfg.AllowAudioReferencePrices() || !cfg.MaskAPIKeyViewEmails || cfg.AllowAPIKeyQuotaReset || cfg.APIKeyOnlyUI ||
		cfg.RequestEventRetentionDays != 365 || cfg.CNYPerUSD != 7 || cfg.StateFile != DefaultStateFile {
		t.Fatalf("config = %+v", cfg)
	}
	if cfg.Routing != DefaultConfig().Routing {
		t.Fatalf("routing defaults = %+v", cfg.Routing)
	}
	cfg, errDecode = DecodeConfig([]byte("routing:\n  strategy: WRR\n  session-affinity: true\n  session-affinity-ttl: 30m\n"))
	if errDecode != nil || cfg.Routing.Strategy != "weighted-round-robin" || !cfg.Routing.SessionAffinity || cfg.Routing.SessionAffinityTTL != "30m" {
		t.Fatalf("routing = %+v, error = %v", cfg.Routing, errDecode)
	}
	cfg, errDecode = DecodeConfig([]byte("enabled: true\ndebug: true\ncodex_fast_mode_billing: true\nallow_unpriced_models: true\n" +
		"audio_reference_prices: true\nmask_api_key_view_emails: false\nallow_api_key_quota_reset: true\napi_key_only_ui: true\ncny_per_usd: 7.2\nrequest_event_retention_days: 30\n"))
	if errDecode != nil || !cfg.Debug || !cfg.CodexFastModeBilling || !cfg.AllowUnpricedModels || !cfg.AudioReferencePrices ||
		cfg.HostSupportsAudioTokens || cfg.AllowAudioReferencePrices() || cfg.MaskAPIKeyViewEmails ||
		!cfg.AllowAPIKeyQuotaReset || !cfg.APIKeyOnlyUI || cfg.CNYPerUSD != 7.2 || cfg.RequestEventRetentionDays != 30 {
		t.Fatalf("config = %+v, error = %v", cfg, errDecode)
	}
	cfg.HostSupportsAudioTokens = true
	if !cfg.AllowAudioReferencePrices() {
		t.Fatalf("expected audio reference prices active when both switch and host support are true: %+v", cfg)
	}
	cfg.AudioReferencePrices = false
	if cfg.AllowAudioReferencePrices() || !cfg.HostSupportsAudioTokens {
		t.Fatalf("expected switch off to disable audio reference prices without altering host capability: %+v", cfg)
	}
}

func TestDecodeConfigRejectsUnknownFieldsAndExtraDocuments(t *testing.T) {
	for name, raw := range map[string]string{
		"unknown field":                  "enable: true\n",
		"extra document":                 "enabled: true\n---\nenabled: false\n",
		"unknown strategy":               "routing:\n  strategy: random\n",
		"unknown routing field":          "routing:\n  session-affinity-subagents: true\n",
		"invalid ttl":                    "routing:\n  session-affinity-ttl: tomorrow\n",
		"zero ttl":                       "routing:\n  session-affinity-ttl: 0s\n",
		"zero retention":                 "request_event_retention_days: 0\n",
		"negative retention":             "request_event_retention_days: -1\n",
		"fractional retention":           "request_event_retention_days: 1.5\n",
		"overflow retention":             "request_event_retention_days: 106752\n",
		"zero exchange rate":             "cny_per_usd: 0\n",
		"invalid audio reference prices": "audio_reference_prices: 123\n",
		"host capability field":          "host_supports_audio_tokens: true\n",
		"exported host capability field": "HostSupportsAudioTokens: true\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, errDecode := DecodeConfig([]byte(raw)); errDecode == nil {
				t.Fatal("DecodeConfig accepted invalid configuration")
			}
		})
	}
}

func TestConfigPublicBaseURL(t *testing.T) {
	for _, tc := range []struct {
		in, want string
		bad      bool
	}{
		{"", "", false},
		{" https://cpa.example.com/ ", "https://cpa.example.com", false},
		{"http://10.0.0.1:8317", "http://10.0.0.1:8317", false},
		{"cpa.example.com", "", true},
		{"ftp://cpa.example.com", "", true},
		{"https://cpa.example.com/?x=1", "", true},
	} {
		c := DefaultConfig()
		c.PublicBaseURL = tc.in
		got, err := c.normalized()
		if tc.bad != (err != nil) || (!tc.bad && got.PublicBaseURL != tc.want) {
			t.Fatalf("%q: got %q err %v", tc.in, got.PublicBaseURL, err)
		}
	}
}

func TestConfigScrubLegacyPlaintext(t *testing.T) {
	if cfg := DefaultConfig(); cfg.ScrubLegacyPlaintext != ScrubLegacyPlaintextOnce {
		t.Fatalf("default scrub_legacy_plaintext = %q, want once", cfg.ScrubLegacyPlaintext)
	}
	for raw, want := range map[string]ScrubLegacyPlaintext{
		"enabled: true\n":                     ScrubLegacyPlaintextOnce,
		"scrub_legacy_plaintext: once\n":      ScrubLegacyPlaintextOnce,
		"scrub_legacy_plaintext: \"\"\n":      ScrubLegacyPlaintextOnce,
		"scrub_legacy_plaintext: OFF\n":       ScrubLegacyPlaintextOff,
		"scrub_legacy_plaintext: \" off \"\n": ScrubLegacyPlaintextOff,
	} {
		cfg, err := DecodeConfig([]byte(raw))
		if err != nil || cfg.ScrubLegacyPlaintext != want {
			t.Errorf("DecodeConfig(%q) = %q, %v; want %q", raw, cfg.ScrubLegacyPlaintext, err, want)
		}
	}
	for _, raw := range []string{"scrub_legacy_plaintext: always\n", "scrub_legacy_plaintext: true\n", "scrub_legacy_plaintext: 1\n"} {
		if _, err := DecodeConfig([]byte(raw)); err == nil {
			t.Errorf("DecodeConfig(%q) accepted an invalid scrub_legacy_plaintext", raw)
		}
	}
}
