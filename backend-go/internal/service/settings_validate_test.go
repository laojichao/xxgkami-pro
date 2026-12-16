package service

import "testing"

func TestValidateSettingsRejectsUnknownAndInvalidValues(t *testing.T) {
	cases := []struct {
		name   string
		values map[string]string
	}{
		{name: "unknown key", values: map[string]string{"unexpected_setting": "x"}},
		{name: "bad bool", values: map[string]string{"payment_enabled": "yes"}},
		{name: "int out of range", values: map[string]string{"backupRetention": "9999"}},
		{name: "payment without credentials", values: map[string]string{"payment_enabled": "true"}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if err := ValidateSettings(tc.values); err == nil {
				t.Fatalf("ValidateSettings(%v) unexpectedly succeeded", tc.values)
			}
		})
	}
}

func TestValidateSettingsAcceptsKnownValues(t *testing.T) {
	values := map[string]string{
		"site_url":        "https://example.com",
		"payment_enabled": "true",
		"epay_api_url":    "https://pay.example.com",
		"epay_pid":        "1001",
		"epay_key":        "test-key",
		"backupRetention": "7",
		"smtp_ssl":        "true",
	}
	if err := ValidateSettings(values); err != nil {
		t.Fatalf("ValidateSettings: %v", err)
	}
}

func TestSensitiveSettingKeysNeverReturnsValues(t *testing.T) {
	keys := SensitiveSettingKeys(map[string]string{"smtp_password": "super-secret", "site_url": "https://example.com"})
	if len(keys) != 1 || keys[0] != "smtp_password" {
		t.Fatalf("unexpected sensitive keys: %v", keys)
	}
}
