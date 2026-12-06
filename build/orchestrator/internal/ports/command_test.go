package ports

import (
	"errors"
	"testing"
)

func TestPortCommandText(t *testing.T) {
	tests := []struct {
		text    string
		want    PortCommand
		wantErr error
	}{
		{text: "retry", want: CommandRetry},
		{text: "change_port", want: CommandChangePort},
		{text: "Retry", wantErr: errUnknownPortCommand},
		{text: "", wantErr: errUnknownPortCommand},
	}
	for _, test := range tests {
		t.Run(test.text, func(t *testing.T) {
			var got PortCommand
			err := got.UnmarshalText([]byte(test.text))
			if !errors.Is(err, test.wantErr) || got != test.want {
				t.Fatalf("UnmarshalText(%q) = %v, %v; want %v, %v", test.text, got, err, test.want, test.wantErr)
			}
			if err != nil {
				return
			}
			text, err := got.MarshalText()
			if err != nil || string(text) != test.text {
				t.Errorf("MarshalText = %q, %v; want %q", text, err, test.text)
			}
		})
	}
}
