package main

import (
	"os"
	"testing"
)

func TestEvaluate(t *testing.T) {
	cases := []struct {
		name   string
		files  []string
		labels []string
		ok     bool
	}{
		{"unrelated", []string{"internal/store/store.go"}, nil, true},
		{"reviewgate without docs", []string{"internal/reviewgate/gate.go"}, nil, false},
		{"reviewgate with readme", []string{"internal/reviewgate/gate.go", "README.md"}, nil, true},
		{"webhook with pipeline", []string{"internal/webhook/server.go", "docs/pipeline.yaml"}, nil, true},
		{"label override", []string{"internal/reviewgate/gate.go"}, []string{"docs-not-needed"}, true},
		{"other label", []string{"internal/classify/classify.go"}, []string{"bug"}, false},
	}
	for _, tc := range cases {
		ok, msg := evaluate(tc.files, tc.labels)
		if ok != tc.ok {
			t.Errorf("%s: ok=%v msg=%s", tc.name, ok, msg)
		}
	}
}

func TestLabelsFromEvent(t *testing.T) {
	dir := t.TempDir()
	path := dir + "/event.json"
	if err := os.WriteFile(path, []byte(`{"pull_request":{"labels":[{"name":"docs-not-needed"}]}}`), 0o644); err != nil {
		t.Fatal(err)
	}
	labels, err := labelsFromEvent(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(labels) != 1 || labels[0] != "docs-not-needed" {
		t.Fatalf("labels=%v", labels)
	}
}
