package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestReplaceSection(t *testing.T) {
	in := "before\n" + startMarker + "\nold\n" + endMarker + "\nafter\n"
	got, err := replaceSection(in, "1. **One.** First.\n")
	if err != nil {
		t.Fatal(err)
	}
	want := "before\n" + startMarker + "\n1. **One.** First.\n" + endMarker + "\nafter\n"
	if got != want {
		t.Fatalf("got %q want %q", got, want)
	}
}

func TestReplaceSectionMissingMarkers(t *testing.T) {
	if _, err := replaceSection("no markers", "x"); err == nil {
		t.Fatal("expected error")
	}
}

func TestRenderStepsAndAlt(t *testing.T) {
	pipe := Pipeline{Title: "How the factory runs", Stages: []Stage{
		{ID: "a", Title: "An issue arrives", Description: "Starts.", Actor: "human", Icon: "inbox"},
		{ID: "b", Title: "Merge.", Description: "Done.", Actor: "human", Icon: "merge"},
	}}
	steps := renderSteps(pipe)
	if !strings.Contains(steps, "1. **An issue arrives.** Starts.") || !strings.Contains(steps, "2. **Merge.** Done.") {
		t.Fatalf("steps: %s", steps)
	}
	svg := renderSVG(pipe, light)
	if !strings.Contains(svg, "prefers-reduced-motion: reduce") {
		t.Fatal("missing reduced motion rule")
	}
	if strings.Contains(svg, "<script") || strings.Contains(svg, "href=") {
		t.Fatal("svg is not self-contained")
	}
	again := renderSVG(pipe, light)
	if svg != again {
		t.Fatal("render is not deterministic")
	}
}

func TestLoadPipelineRejectsBadActor(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "pipeline.yaml")
	if err := os.WriteFile(path, []byte("stages:\n  - id: a\n    title: A\n    description: D\n    actor: robot\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadPipeline(path); err == nil {
		t.Fatal("expected actor error")
	}
}

func TestGoldenSVG(t *testing.T) {
	pipe, err := loadPipeline(filepath.Join("..", "..", "docs", "pipeline.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		theme theme
	}{
		{"pipeline-light.svg", light},
		{"pipeline-dark.svg", dark},
	} {
		got := renderSVG(pipe, tc.theme)
		want, err := os.ReadFile(filepath.Join("testdata", tc.name))
		if err != nil {
			t.Fatal(err)
		}
		if got != string(want) {
			t.Fatalf("%s differs from golden file", tc.name)
		}
	}
}

func TestCheckDetectsDrift(t *testing.T) {
	root := t.TempDir()
	if err := os.MkdirAll(filepath.Join(root, "docs"), 0o755); err != nil {
		t.Fatal(err)
	}
	src, err := os.ReadFile(filepath.Join("..", "..", "docs", "pipeline.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "docs", "pipeline.yaml"), src, 0o644); err != nil {
		t.Fatal(err)
	}
	readme := "# x\n\n" + startMarker + "\n" + endMarker + "\n"
	if err := os.WriteFile(filepath.Join(root, "README.md"), []byte(readme), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run(root, false); err != nil {
		t.Fatal(err)
	}
	if err := run(root, true); err != nil {
		t.Fatalf("check after generate: %v", err)
	}
	changed := strings.Replace(string(src), "An issue arrives", "An issue shows up", 1)
	if err := os.WriteFile(filepath.Join(root, "docs", "pipeline.yaml"), []byte(changed), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := run(root, true); err == nil {
		t.Fatal("expected drift")
	}
}
