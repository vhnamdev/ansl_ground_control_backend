package objstore

import (
	"strings"
	"testing"
)

func TestCheckKey(t *testing.T) {
	good := []string{"recordings/ugv-201/2026-11-20/cam-front.mp4", "a", "field/ugv-201/field-20261120-101500.tar.gz"}
	for _, k := range good {
		if err := CheckKey(k); err != nil {
			t.Errorf("%q rejected: %v", k, err)
		}
	}
	bad := []string{"", "/etc/passwd", "a/../b", "../x", "a//b", "a/./b", "a\\b", "a\nb", "trailing/", strings.Repeat("x", 1025)}
	for _, k := range bad {
		if err := CheckKey(k); err == nil {
			t.Errorf("%q accepted", k)
		}
	}
}

func TestNewValidates(t *testing.T) {
	if _, err := New(Config{}); err == nil {
		t.Fatal("empty config accepted")
	}
	if _, err := New(Config{Endpoint: "s3:8333"}); err == nil {
		t.Fatal("missing credentials accepted")
	}
	if _, err := New(Config{Endpoint: "s3:8333", AccessKey: "a", SecretKey: "b", PublicEndpoint: "::bad"}); err == nil {
		t.Fatal("bad public endpoint accepted")
	}
	if _, err := New(Config{Endpoint: "s3:8333", AccessKey: "a", SecretKey: "b", PublicEndpoint: "https://files.example.org"}); err != nil {
		t.Fatal(err)
	}
}
