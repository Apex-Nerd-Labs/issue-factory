package config

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/spf13/pflag"
)

func TestPrecedenceFlagsEnvDotenvFileDefaults(t *testing.T) {
	dir := t.TempDir()
	origWD, _ := os.Getwd()
	t.Cleanup(func() { _ = os.Chdir(origWD) })
	if err := os.Chdir(dir); err != nil {
		t.Fatal(err)
	}

	yamlCfg := "server:\n  listen_addr: ':7070'\nopenrouter:\n  coding_model: 'file-model'\n  review_model: 'file-review'\n"
	if err := os.WriteFile(filepath.Join(dir, "issue-factory.yaml"), []byte(yamlCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("ISSUE_FACTORY_CODING_MODEL=dotenv-model\nISSUE_FACTORY_REVIEW_MODEL=dotenv-review\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("ISSUE_FACTORY_REVIEW_MODEL", "env-review")
	_ = os.Unsetenv("ISSUE_FACTORY_CODING_MODEL")
	t.Cleanup(func() { _ = os.Unsetenv("ISSUE_FACTORY_CODING_MODEL") })

	flags := pflag.NewFlagSet("test", pflag.ContinueOnError)
	flags.String("listen", ":8080", "")
	flags.String("coding-model", "", "")
	if err := flags.Set("listen", ":9999"); err != nil {
		t.Fatal(err)
	}

	cfg, used, err := Load("", flags)
	if err != nil {
		t.Fatal(err)
	}
	if used != "issue-factory.yaml" {
		t.Fatalf("expected issue-factory.yaml, got %q", used)
	}
	if cfg.Server.ListenAddr != ":9999" {
		t.Errorf("flag should beat file: got %q", cfg.Server.ListenAddr)
	}
	if cfg.OpenRouter.CodingModel != "dotenv-model" {
		t.Errorf(".env should beat file: got %q", cfg.OpenRouter.CodingModel)
	}
	if cfg.OpenRouter.ReviewModel != "env-review" {
		t.Errorf("real env should beat .env: got %q", cfg.OpenRouter.ReviewModel)
	}
}

func TestAuthorAndUserAllowlists(t *testing.T) {
	defaults := DefaultConfig().Security.AuthorAssociations
	if !IsAuthorAllowed("OWNER", defaults) || !IsAuthorAllowed("collaborator", defaults) {
		t.Error("expected OWNER and collaborator allowed")
	}
	if IsAuthorAllowed("NONE", defaults) || IsAuthorAllowed("FIRST_TIME_CONTRIBUTOR", defaults) {
		t.Error("expected NONE and FIRST_TIME_CONTRIBUTOR rejected by default")
	}
	if !IsAuthorAllowed("NONE", []string{"*"}) {
		t.Error("wildcard should allow everyone")
	}
	if !IsUserAllowed("CJBrown822", []string{"cjbrown822"}) {
		t.Error("expected case-insensitive user match")
	}
	if IsUserAllowed("stranger", []string{"cjbrown822"}) {
		t.Error("expected stranger rejected")
	}
}
