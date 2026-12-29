package server

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCheckForUpdate(t *testing.T) {
	for _, tc := range []struct {
		name, current string
		status        int
		body, want    string
	}{
		{"patch", "v1.0.9", 200, `{"tag_name":"v1.0.10"}`, "v1.0.10"},
		{"minor", "v1.9.99", 200, `{"tag_name":"v1.10.0"}`, "v1.10.0"},
		{"major", "v1.99.99", 200, `{"tag_name":"v2.0.0"}`, "v2.0.0"},
		{"current", "v1.0.1", 200, `{"tag_name":"v1.0.1"}`, ""},
		{"ahead", "v1.10.0", 200, `{"tag_name":"v1.9.9"}`, ""},
		{"draft", "v1.0.1", 200, `{"tag_name":"v2.0.0","draft":true}`, ""},
		{"prerelease", "v1.0.1", 200, `{"tag_name":"v2.0.0","prerelease":true}`, ""},
		{"unstable tag", "v1.0.1", 200, `{"tag_name":"v2.0.0-rc1"}`, ""},
		{"invalid tag", "v1.0.1", 200, `{"tag_name":"v2.0"}`, ""},
		{"bad response", "v1.0.1", 200, `<html>offline</html>`, ""},
		{"rate limited", "v1.0.1", 403, `{"tag_name":"v2.0.0"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			api := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method != http.MethodGet || r.UserAgent() != "StreamServer" {
					t.Errorf("unexpected request: %s, user agent %q", r.Method, r.UserAgent())
				}
				w.WriteHeader(tc.status)
				io.WriteString(w, tc.body)
			}))
			defer api.Close()
			var out strings.Builder
			checkForUpdate(t.Context(), tc.current, api.URL, &out)
			if tc.want == "" {
				if out.Len() != 0 {
					t.Errorf("unexpected update notice: %q", out.String())
				}
				return
			}
			for _, want := range []string{
				tc.current + " → " + tc.want,
				"StreamServer-Web-Windows-x64.zip",
				"https://github.com/leolulu/StreamServer/releases/tag/" + tc.want,
			} {
				if !strings.Contains(out.String(), want) {
					t.Errorf("notice %q missing %q", out.String(), want)
				}
			}
		})
	}
}

func TestDevelopmentBuildSkipsUpdateRequest(t *testing.T) {
	api := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		t.Error("development build contacted the release API")
	}))
	defer api.Close()
	checkForUpdate(t.Context(), "dev", api.URL, io.Discard)
}
