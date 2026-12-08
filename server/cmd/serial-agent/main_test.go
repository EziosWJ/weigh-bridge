package main

import "testing"

func TestSupportedMobileCode(t *testing.T) {
	tests := []struct {
		code string
		want bool
	}{
		{"fc-handoff:token", true},
		{"fc-admit:token", true},
		{"fc-print:token", true},
		{"fc-print:", true},
		{"", false},
		{"fc-reprint:token", false},
		{"FC-PRINT:token", false},
		{"prefix fc-print:token", false},
	}
	for _, tt := range tests {
		if got := supportedMobileCode(tt.code); got != tt.want {
			t.Errorf("supportedMobileCode(%q)=%v want %v", tt.code, got, tt.want)
		}
	}
}
