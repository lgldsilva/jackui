package config

import "testing"

func TestStreamRateEnvManaged(t *testing.T) {
	for value, want := range map[string]bool{
		"": false, "10": true, "0": true, "-5": false, "fast": false, "99999999999999": false,
	} {
		t.Setenv(envStreamDownMBps, value)
		t.Setenv(envStreamUpMBps, "")
		if down, up := StreamRateEnvManaged(); down != want || up {
			t.Errorf("DOWN=%q: managed = %v/%v, want %v/false", value, down, up, want)
		}
	}
}
