package middleware

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/wolfymaster/woofx3/db/database"
)

func TestAttributeCall(t *testing.T) {
	tests := []struct {
		name   string
		header string
		want   string
	}{
		{"named caller", "connectors", "connectors"},
		{"hyphenated caller", "scene-manager", "scene-manager"},
		{"no header", "", CallerUnknown},
		{"upper case", "Connectors", CallerInvalid},
		{"log injection", "api\nlevel=ERROR", CallerInvalid},
		{"too long", strings.Repeat("a", 33), CallerInvalid},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			var got database.Call
			var ok bool
			handler := AttributeCall(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
				got, ok = database.CallFrom(r.Context())
			}))
			req := httptest.NewRequest(http.MethodPost, "/twirp/db.SettingService/GetSetting", nil)
			if tc.header != "" {
				req.Header.Set(CallerHeader, tc.header)
			}
			handler.ServeHTTP(httptest.NewRecorder(), req)

			if !ok || got.Caller != tc.want || got.RPC != "/twirp/db.SettingService/GetSetting" {
				t.Errorf("call = %+v (present=%v), want caller %q", got, ok, tc.want)
			}
		})
	}
}
