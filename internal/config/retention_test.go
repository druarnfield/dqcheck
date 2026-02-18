package config

import (
	"testing"
	"time"
)

func TestParseRetention(t *testing.T) {
	tests := []struct {
		input   string
		want    time.Duration
		wantErr bool
	}{
		{"30d", 30 * 24 * time.Hour, false},
		{"1d", 24 * time.Hour, false},
		{"365d", 365 * 24 * time.Hour, false},
		{"24h", 24 * time.Hour, false},
		{"1h", time.Hour, false},
		{"168h", 168 * time.Hour, false},
		{"", 0, false},
		{"  ", 0, false},
		{"0d", 0, true},
		{"0h", 0, true},
		{"-1d", 0, true},
		{"-24h", 0, true},
		{"30m", 0, true},
		{"30s", 0, true},
		{"30", 0, true},
		{"d", 0, true},
		{"abc", 0, true},
		{"30.5d", 0, true},
	}

	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := ParseRetention(tt.input)
			if (err != nil) != tt.wantErr {
				t.Errorf("ParseRetention(%q) error = %v, wantErr %v", tt.input, err, tt.wantErr)
				return
			}
			if got != tt.want {
				t.Errorf("ParseRetention(%q) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}
