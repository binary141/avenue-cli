package main

import "testing"

func TestNormalizeServer(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name          string
		in            string
		defaultScheme string
		want          string
		wantErr       bool
	}{
		{name: "https with host", in: "https://avenue.example.com", defaultScheme: schemeHTTPS, want: "https://avenue.example.com"},
		{name: "http with port", in: "http://localhost:8080", defaultScheme: schemeHTTPS, want: "http://localhost:8080"},
		{name: "explicit http wins over https default", in: "http://avenue.example.com", defaultScheme: schemeHTTPS, want: "http://avenue.example.com"},
		{name: "explicit https wins over http default", in: "https://avenue.example.com", defaultScheme: schemeHTTP, want: "https://avenue.example.com"},
		{name: "trailing slash removed", in: "https://avenue.example.com/", defaultScheme: schemeHTTPS, want: "https://avenue.example.com"},
		{name: "path prefix kept", in: "https://example.com/avenue/", defaultScheme: schemeHTTPS, want: "https://example.com/avenue"},
		{name: "bare host defaults to https", in: "avenue.example.com", defaultScheme: schemeHTTPS, want: "https://avenue.example.com"},
		{name: "bare host with port defaults to https", in: "avenue.example.com:8080", defaultScheme: schemeHTTPS, want: "https://avenue.example.com:8080"},
		{name: "bare host with --http uses http", in: "localhost:8080", defaultScheme: schemeHTTP, want: "http://localhost:8080"},
		{name: "unsupported scheme", in: "ftp://avenue.example.com", defaultScheme: schemeHTTPS, wantErr: true},
		{name: "missing host", in: "https://", defaultScheme: schemeHTTPS, wantErr: true},
		{name: "empty", in: "", defaultScheme: schemeHTTPS, wantErr: true},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := normalizeServer(tc.in, tc.defaultScheme)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("normalizeServer(%q) = %q, want error", tc.in, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("normalizeServer(%q): %v", tc.in, err)
			}
			if got != tc.want {
				t.Errorf("normalizeServer(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
