package main

import (
	"flag"
	"testing"
)

func TestManualReverseFlag(t *testing.T) {
	for _, tc := range []struct {
		name, env string
		args      []string
		want      bool
	}{
		{name: "default"},
		{name: "environment", env: "true", want: true},
		{name: "flag", args: []string{"--manual-reverse"}, want: true},
		{name: "override", env: "true", args: []string{"--manual-reverse=false"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Setenv("ORGCS_EDGE_MANUAL_REVERSE", tc.env)
			fs := flag.NewFlagSet("test", flag.ContinueOnError)
			got := manualReverseFlag(fs)
			if err := fs.Parse(tc.args); err != nil {
				t.Fatal(err)
			}
			if *got != tc.want {
				t.Fatalf("got %v want %v", *got, tc.want)
			}
		})
	}
}
