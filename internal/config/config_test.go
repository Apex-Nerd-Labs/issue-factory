package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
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

func TestLLMPerAgentConfigAndFailClosedPricing(t *testing.T) {
	dir := t.TempDir()
	keyFile := filepath.Join(dir, "priv.pem")
	if err := os.WriteFile(keyFile, []byte("dummy-key"), 0o600); err != nil {
		t.Fatal(err)
	}
	anthKeyFile := filepath.Join(dir, "anth.key")
	if err := os.WriteFile(anthKeyFile, []byte("sk-ant-test-key\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	writeCfg := func(name, body string) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	baseGitHub := fmt.Sprintf(`github:
  app_id: 123
  private_key_file: %q
  webhook_secret: "whsec"
`, keyFile)

	t.Run("missing price fails closed and names missing key", func(t *testing.T) {
		t.Setenv("MY_OPENAI_KEY", "sk-test")
		cfgPath := writeCfg("missing-price.yaml", baseGitHub+`llm:
  coder:
    provider: openai
    api_key_env: MY_OPENAI_KEY
    model: gpt-5-unknown
  reviewer:
    provider: openai
    api_key_env: MY_OPENAI_KEY
    model: openai/gpt-4.1-mini
`)
		cfg, _, err := Load(cfgPath, nil)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		err = cfg.Validate()
		if err == nil {
			t.Fatal("expected Validate to fail closed on missing price")
		}
		if !strings.Contains(err.Error(), "openai/gpt-5-unknown") {
			t.Fatalf("expected error to name missing key openai/gpt-5-unknown, got: %v", err)
		}
	})

	t.Run("local ollama keyless with explicit price 0 passes", func(t *testing.T) {
		cfgPath := writeCfg("ollama.yaml", baseGitHub+`llm:
  coder:
    provider: openai
    base_url: http://localhost:11434/v1
    model: qwen2.5-coder:32b
    api_mode: chat_completions
  reviewer:
    provider: openai
    base_url: http://localhost:11434/v1
    model: llama3.3:70b
    api_mode: chat_completions
  pricing:
    openai/qwen2.5-coder:32b:
      price: 0
    openai/llama3.3:70b:
      price: 0
`)
		cfg, _, err := Load(cfgPath, nil)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("expected keyless local ollama with price: 0 to pass, got: %v", err)
		}
		p, ok := cfg.LookupModelPrice("openai", "qwen2.5-coder:32b")
		if !ok {
			t.Fatal("expected price lookup to succeed")
		}
		pp, cp := p.Effective()
		if pp != 0 || cp != 0 {
			t.Fatalf("expected 0/0 price, got %v/%v", pp, cp)
		}
	})

	t.Run("mixed providers anthropic coder and openai responses reviewer", func(t *testing.T) {
		t.Setenv("CUSTOM_OPENAI_KEY", "sk-openai-test")
		cfgPath := writeCfg("mixed.yaml", baseGitHub+fmt.Sprintf(`llm:
  coder:
    provider: anthropic
    base_url: https://api.anthropic.com
    api_key_file: %q
    model: claude-sonnet-4-6
    max_tokens: 4096
  reviewer:
    provider: openai
    base_url: https://api.openai.com/v1
    api_key_env: CUSTOM_OPENAI_KEY
    model: gpt-4.1-mini
    api_mode: responses
  pricing:
    anthropic/claude-sonnet-4-6:
      prompt_per_1m: 3.00
      completion_per_1m: 15.00
    openai/gpt-4.1-mini:
      prompt_per_1m: 0.40
      completion_per_1m: 1.60
`, anthKeyFile))
		cfg, _, err := Load(cfgPath, nil)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("expected mixed providers to validate without OPENROUTER_API_KEY, got: %v", err)
		}
		coder := cfg.EffectiveCoderLLM(nil)
		if coder.Provider != ProviderAnthropic || coder.APIKey != "sk-ant-test-key" || coder.MaxTokens != 4096 {
			t.Fatalf("unexpected coder config: %+v", coder)
		}
		rev := cfg.EffectiveReviewerLLM(nil)
		if rev.Provider != ProviderOpenAI || rev.APIMode != APIModeResponses || rev.APIKey != "sk-openai-test" {
			t.Fatalf("unexpected reviewer config: %+v", rev)
		}
	})

	t.Run("legacy openrouter config remains backward compatible", func(t *testing.T) {
		t.Setenv("OPENROUTER_API_KEY", "or-legacy-key")
		cfgPath := writeCfg("legacy.yaml", baseGitHub)
		cfg, _, err := Load(cfgPath, nil)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if err := cfg.Validate(); err != nil {
			t.Fatalf("legacy openrouter config should validate: %v", err)
		}
		coder := cfg.EffectiveCoderLLM(nil)
		if coder.Provider != ProviderOpenRouter || coder.Model != "qwen/qwen3-coder" || coder.BaseURL != DefaultOpenRouterBaseURL {
			t.Fatalf("unexpected legacy coder: %+v", coder)
		}
		rev := cfg.EffectiveReviewerLLM(nil)
		if rev.Provider != ProviderOpenRouter || rev.Model != "openai/gpt-4.1-mini" {
			t.Fatalf("unexpected legacy reviewer: %+v", rev)
		}
	})

	t.Run("negative price and invalid api_mode rejected", func(t *testing.T) {
		cfgPath := writeCfg("neg.yaml", baseGitHub+`llm:
  coder:
    provider: openai
    base_url: http://localhost:11434/v1
    model: local-m
    api_mode: bogus
  pricing:
    openai/local-m:
      price: -1
`)
		cfg, _, err := Load(cfgPath, nil)
		if err != nil {
			t.Fatalf("Load: %v", err)
		}
		if err := cfg.Validate(); err == nil {
			t.Fatal("expected error for negative price / invalid api_mode")
		}
	})
}
