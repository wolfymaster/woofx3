package repository

import "testing"

func TestSettingRepositoryGetSettingByKey(t *testing.T) {
	settings := NewSettingRepository(openFactDb(t))
	if err := settings.UpsertSetting("present", "value", nil); err != nil {
		t.Fatalf("seed setting: %v", err)
	}

	tests := []struct {
		name    string
		key     string
		present bool
	}{
		{"stored key", "present", true},
		{"unset key is nil, not an error", "absent", false},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := settings.GetSettingByKey(tc.key)
			if err != nil || (got != nil) != tc.present {
				t.Errorf("GetSettingByKey(%q) = %v, %v; want present=%v, no error", tc.key, got, err, tc.present)
			}
		})
	}
}
