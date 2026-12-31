package main

import (
	"bytes"
	"strings"
	"testing"
)

func TestVersionCommandAndFlag(t *testing.T) {
	for _, args := range [][]string{{"version"}, {"--version"}} {
		root := newRootCmd()
		var out bytes.Buffer
		root.SetOut(&out)
		root.SetErr(&out)
		root.SetArgs(args)
		if err := root.Execute(); err != nil {
			t.Fatalf("%v: %v", args, err)
		}
		got := out.String()
		for _, want := range []string{"issue-factory ", "commit:", "built:", "go:", "platform:"} {
			if !strings.Contains(got, want) {
				t.Errorf("%v output %q missing %q", args, got, want)
			}
		}
	}
}
