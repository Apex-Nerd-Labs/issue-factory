package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"
)

const (
	startMarker = "<!-- pipeline:start -->"
	endMarker   = "<!-- pipeline:end -->"
)

type Pipeline struct {
	Title    string  `yaml:"title"`
	Subtitle string  `yaml:"subtitle"`
	Stages   []Stage `yaml:"stages"`
}

type Stage struct {
	ID          string `yaml:"id"`
	Title       string `yaml:"title"`
	Description string `yaml:"description"`
	Short       string `yaml:"short"`
	Icon        string `yaml:"icon"`
	Actor       string `yaml:"actor"`
}

func main() {
	if err := newRoot().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func newRoot() *cobra.Command {
	v := viper.New()
	cmd := &cobra.Command{
		Use:           "readmegen",
		Short:         "Render the pipeline animation and the README How it works section",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			v.SetDefault("root", ".")
			v.SetDefault("check", false)
			_ = v.BindPFlag("root", cmd.Flags().Lookup("root"))
			_ = v.BindPFlag("check", cmd.Flags().Lookup("check"))
			v.SetEnvPrefix("READMEGEN")
			v.SetEnvKeyReplacer(strings.NewReplacer("-", "_"))
			v.AutomaticEnv()
			return run(v.GetString("root"), v.GetBool("check"))
		},
	}
	cmd.Flags().String("root", ".", "repository root")
	cmd.Flags().Bool("check", false, "exit non-zero if generated files differ from disk")
	return cmd
}

func run(root string, check bool) error {
	pipe, err := loadPipeline(filepath.Join(root, "docs", "pipeline.yaml"))
	if err != nil {
		return err
	}
	readmePath := filepath.Join(root, "README.md")
	readme, err := os.ReadFile(readmePath)
	if err != nil {
		return err
	}
	next, err := replaceSection(string(readme), renderSteps(pipe))
	if err != nil {
		return err
	}
	outputs := []struct {
		path string
		data []byte
	}{
		{filepath.Join(root, "docs", "assets", "pipeline-light.svg"), []byte(renderSVG(pipe, light))},
		{filepath.Join(root, "docs", "assets", "pipeline-dark.svg"), []byte(renderSVG(pipe, dark))},
		{readmePath, []byte(next)},
	}
	var drift []string
	for _, out := range outputs {
		current, err := os.ReadFile(out.path)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if !bytes.Equal(current, out.data) {
			drift = append(drift, rel(root, out.path))
		}
		if check {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(out.path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(out.path, out.data, 0o644); err != nil {
			return err
		}
	}
	if check && len(drift) > 0 {
		return fmt.Errorf("generated docs are out of date: %s (run go run ./tools/readmegen)", strings.Join(drift, ", "))
	}
	return nil
}

func rel(root, path string) string {
	r, err := filepath.Rel(root, path)
	if err != nil {
		return path
	}
	return filepath.ToSlash(r)
}

func loadPipeline(path string) (Pipeline, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return Pipeline{}, err
	}
	var pipe Pipeline
	if err := yaml.Unmarshal(data, &pipe); err != nil {
		return Pipeline{}, err
	}
	if len(pipe.Stages) == 0 {
		return Pipeline{}, fmt.Errorf("%s: no stages", path)
	}
	seen := map[string]bool{}
	for i, s := range pipe.Stages {
		if s.ID == "" || s.Title == "" || s.Description == "" {
			return Pipeline{}, fmt.Errorf("stage %d: id, title, and description are required", i+1)
		}
		if seen[s.ID] {
			return Pipeline{}, fmt.Errorf("duplicate stage id %q", s.ID)
		}
		seen[s.ID] = true
		switch s.Actor {
		case "ai", "human", "system":
		default:
			return Pipeline{}, fmt.Errorf("stage %s: actor must be ai, human, or system", s.ID)
		}
	}
	return pipe, nil
}

func replaceSection(readme, section string) (string, error) {
	start := strings.Index(readme, startMarker)
	end := strings.Index(readme, endMarker)
	if start < 0 || end < 0 || end < start {
		return "", fmt.Errorf("README.md must contain %s before %s", startMarker, endMarker)
	}
	var b strings.Builder
	b.WriteString(readme[:start+len(startMarker)])
	b.WriteString("\n")
	b.WriteString(strings.TrimRight(section, "\n"))
	b.WriteString("\n")
	b.WriteString(readme[end:])
	return b.String(), nil
}

func renderSteps(pipe Pipeline) string {
	var b strings.Builder
	for i, s := range pipe.Stages {
		fmt.Fprintf(&b, "%d. **%s.** %s\n", i+1, strings.TrimRight(s.Title, "."), strings.TrimSpace(s.Description))
	}
	return b.String()
}
