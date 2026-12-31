package main

import (
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var watched = []string{
	"internal/orchestrator/",
	"internal/reviewgate/",
	"internal/classify/",
	"internal/config/",
	"internal/webhook/",
}

var docsFiles = []string{"README.md", "docs/pipeline.yaml"}

const overrideLabel = "docs-not-needed"

func main() {
	if err := newRoot().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func newRoot() *cobra.Command {
	v := viper.New()
	cmd := &cobra.Command{
		Use:           "docsimpact",
		Short:         "Fail when pipeline behavior changes without a README or pipeline.yaml update",
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, args []string) error {
			v.SetEnvPrefix("DOCSIMPACT")
			v.AutomaticEnv()
			_ = v.BindPFlag("base", cmd.Flags().Lookup("base"))
			_ = v.BindPFlag("head", cmd.Flags().Lookup("head"))
			_ = v.BindPFlag("event", cmd.Flags().Lookup("event"))
			_ = v.BindEnv("event", "GITHUB_EVENT_PATH")
			base := v.GetString("base")
			head := v.GetString("head")
			event := v.GetString("event")
			if base == "" || head == "" {
				return fmt.Errorf("base and head are required")
			}
			files, err := changedFiles(base, head)
			if err != nil {
				return err
			}
			labels, err := labelsFromEvent(event)
			if err != nil {
				return err
			}
			ok, msg := evaluate(files, labels)
			fmt.Println(msg)
			if !ok {
				return fmt.Errorf("docs impact check failed")
			}
			return nil
		},
	}
	cmd.Flags().String("base", "", "base commit of the pull request")
	cmd.Flags().String("head", "", "head commit of the pull request")
	cmd.Flags().String("event", "", "path to the GitHub event payload (defaults to GITHUB_EVENT_PATH)")
	return cmd
}

func changedFiles(base, head string) ([]string, error) {
	cmd := exec.Command("git", "diff", "--name-only", base+"..."+head)
	out, err := cmd.Output()
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			return nil, fmt.Errorf("git diff %s...%s: %s", base, head, strings.TrimSpace(string(ee.Stderr)))
		}
		return nil, err
	}
	var files []string
	for _, line := range strings.Split(string(out), "\n") {
		line = strings.TrimSpace(line)
		if line != "" {
			files = append(files, line)
		}
	}
	return files, nil
}

type eventPayload struct {
	PullRequest *struct {
		Labels []struct {
			Name string `json:"name"`
		} `json:"labels"`
	} `json:"pull_request"`
}

func labelsFromEvent(path string) ([]string, error) {
	if path == "" {
		return nil, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var payload eventPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, err
	}
	if payload.PullRequest == nil {
		return nil, nil
	}
	var labels []string
	for _, l := range payload.PullRequest.Labels {
		labels = append(labels, l.Name)
	}
	return labels, nil
}

func evaluate(files, labels []string) (bool, string) {
	var hits []string
	docsChanged := false
	for _, f := range files {
		for _, d := range docsFiles {
			if f == d {
				docsChanged = true
			}
		}
		for _, prefix := range watched {
			if strings.HasPrefix(f, prefix) {
				hits = append(hits, f)
				break
			}
		}
	}
	if len(hits) == 0 {
		return true, "docs impact: no watched pipeline files changed"
	}
	if docsChanged {
		return true, "docs impact: pipeline files changed and README.md or docs/pipeline.yaml changed"
	}
	for _, l := range labels {
		if l == overrideLabel {
			return true, "docs impact: overridden by the docs-not-needed label"
		}
	}
	return false, "docs impact: these files changed without README.md or docs/pipeline.yaml: " + strings.Join(hits, ", ") + ". Update the docs, or add the docs-not-needed label."
}
