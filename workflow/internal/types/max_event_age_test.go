package types

import (
	"testing"
	"time"
)

func TestParseMaxEventAge(t *testing.T) {
	tests := []struct {
		name    string
		text    string
		want    *MaxEventAge
		wantErr bool
	}{
		{name: "empty is no override", text: "", want: nil},
		{name: "never", text: "never", want: &MaxEventAge{Never: true}},
		{name: "minutes", text: "PT5M", want: &MaxEventAge{Limit: 5 * time.Minute}},
		{name: "one minute", text: "PT1M", want: &MaxEventAge{Limit: time.Minute}},
		{name: "days and hours", text: "P1DT12H", want: &MaxEventAge{Limit: 36 * time.Hour}},
		{name: "seconds", text: "PT30S", want: &MaxEventAge{Limit: 30 * time.Second}},
		{name: "garbage", text: "soon", wantErr: true},
		{name: "plain number", text: "60", wantErr: true},
		{name: "bare P", text: "P", wantErr: true},
		{name: "dangling T", text: "P1DT", wantErr: true},
		{name: "months", text: "P1M", wantErr: true},
		{name: "zero", text: "PT0S", wantErr: true},
		{name: "negative", text: "-PT5M", wantErr: true},
		{name: "overflow", text: "P999999999999D", wantErr: true},
		{name: "wrong case never", text: "Never", wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseMaxEventAge(tc.text)
			if (err != nil) != tc.wantErr {
				t.Fatalf("ParseMaxEventAge(%q) error = %v; want error %v", tc.text, err, tc.wantErr)
			}
			switch {
			case got == nil && tc.want == nil:
			case got == nil || tc.want == nil:
				t.Fatalf("ParseMaxEventAge(%q) = %v; want %v", tc.text, got, tc.want)
			case *got != *tc.want:
				t.Fatalf("ParseMaxEventAge(%q) = %+v; want %+v", tc.text, *got, *tc.want)
			}
		})
	}
}
