package config

import (
	"bufio"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/pflag"
	"github.com/spf13/viper"
	"gopkg.in/yaml.v3"
)

// Config holds the full issue-factory configuration.
type Config struct {
	Server     ServerConfig     `yaml:"server"`
	Database   DatabaseConfig   `yaml:"database"`
	GitHub     GitHubConfig     `yaml:"github"`
	OpenRouter OpenRouterConfig `yaml:"openrouter"`
	LLM        LLMConfig        `yaml:"llm"`
	Runner     RunnerConfig     `yaml:"runner"`
	Limits     LimitsConfig     `yaml:"limits"`
	Security   SecurityConfig   `yaml:"security"`
	Review     ReviewConfig     `yaml:"review"`
	Workspace  WorkspaceConfig  `yaml:"workspace"`
	Repos      []RepoConfig     `yaml:"repos"`
}

type ServerConfig struct {
	ListenAddr        string `yaml:"listen_addr"`
	WebhookPath       string `yaml:"webhook_path"`
	MetricsListenAddr string `yaml:"metrics_listen_addr"`
	MetricsPath       string `yaml:"metrics_path"`
}

type DatabaseConfig struct {
	Path string `yaml:"path"`
}

type GitHubConfig struct {
	AppID             int64  `yaml:"app_id"`
	PrivateKeyFile    string `yaml:"private_key_file"`
	WebhookSecret     string `yaml:"webhook_secret"`
	WebhookSecretFile string `yaml:"webhook_secret_file"`
	BotLogin          string `yaml:"bot_login"`
	APIBaseURL        string `yaml:"api_base_url"`
	GitBaseURL        string `yaml:"git_base_url"`
}

type ModelPrice struct {
	// Price is an optional shorthand that sets both prompt and completion per-1M USD price (e.g., price: 0 for local models).
	Price           *float64 `yaml:"price,omitempty"`
	PromptPer1M     float64  `yaml:"prompt_per_1m"`
	CompletionPer1M float64  `yaml:"completion_per_1m"`
}

// Effective returns the resolved prompt and completion per-1M USD prices.
func (p ModelPrice) Effective() (promptPer1M, completionPer1M float64) {
	if p.Price != nil && p.PromptPer1M == 0 && p.CompletionPer1M == 0 {
		return *p.Price, *p.Price
	}
	return p.PromptPer1M, p.CompletionPer1M
}

// AgentLLMConfig configures the provider, endpoint, credentials, and model for a single agent (coder or reviewer).
type AgentLLMConfig struct {
	Provider   string            `yaml:"provider"`     // "openrouter" (default preset of openai), "openai", or "anthropic"
	BaseURL    string            `yaml:"base_url"`     // optional custom endpoint URL
	APIKey     string            `yaml:"api_key"`      // resolved API key (never logged)
	APIKeyEnv  string            `yaml:"api_key_env"`  // env var name containing API key
	APIKeyFile string            `yaml:"api_key_file"` // file containing API key
	Model      string            `yaml:"model"`        // model ID
	APIMode    string            `yaml:"api_mode"`     // openai/openrouter: "chat_completions" (default) | "responses"
	MaxTokens  int               `yaml:"max_tokens"`   // optional max output tokens (used by anthropicmodel)
	Headers    map[string]string `yaml:"headers"`      // optional extra HTTP headers
}

// LLMConfig configures per-agent providers and per-provider+model pricing.
type LLMConfig struct {
	Coder    AgentLLMConfig        `yaml:"coder"`
	Reviewer AgentLLMConfig        `yaml:"reviewer"`
	Pricing  map[string]ModelPrice `yaml:"pricing"`
}

type OpenRouterConfig struct {
	APIKey          string                `yaml:"api_key"`
	APIKeyFile      string                `yaml:"api_key_file"`
	BaseURL         string                `yaml:"base_url"`
	CodingModel     string                `yaml:"coding_model"`
	ReviewModel     string                `yaml:"review_model"`
	ClassifierModel string                `yaml:"classifier_model"`
	ModelPricing    map[string]ModelPrice `yaml:"model_pricing"`
}

type RunnerConfig struct {
	// Kind selects the coding/review runner implementation: "adk" (default) or "openrouter".
	Kind string `yaml:"kind"`
}

type LimitsConfig struct {
	MaxIterations       int           `yaml:"max_iterations"`
	MaxSteps            int           `yaml:"max_steps"`
	MaxTokens           int           `yaml:"max_tokens"`
	MaxCostUSD          float64       `yaml:"max_cost_usd"`
	WallTimeout         time.Duration `yaml:"wall_timeout"`
	GlobalConcurrency   int           `yaml:"global_concurrency"`
	PerRepoConcurrency  int           `yaml:"per_repo_concurrency"`
	MaxReviewIterations int           `yaml:"max_review_iterations"`
	MaxRetries          int           `yaml:"max_retries"`
	RetryBaseBackoff    time.Duration `yaml:"retry_base_backoff"`
}

type SecurityConfig struct {
	AuthorAssociations         []string `yaml:"author_associations"`
	TriggerLabel               string   `yaml:"trigger_label"`
	TriggerLabelUsers          []string `yaml:"trigger_label_users"`
	TriggerLabelRejectComment  bool     `yaml:"trigger_label_reject_comment"`
	TriggerLabelColor          string   `yaml:"trigger_label_color"`
	TriggerLabelDescription    string   `yaml:"trigger_label_description"`
	NeedsHumanLabel            string   `yaml:"needs_human_label"`
	NeedsHumanLabelColor       string   `yaml:"needs_human_label_color"`
	NeedsHumanLabelDescription string   `yaml:"needs_human_label_description"`
	ClassificationLLMFallback  bool     `yaml:"classification_llm_fallback"`
}

type ReviewConfig struct {
	HumanReviewers          []string `yaml:"human_reviewers"`
	CheckRunName            string   `yaml:"check_run_name"`
	OrderCheckName          string   `yaml:"order_check_name"`
	IterateOnRequestChanges bool     `yaml:"iterate_on_request_changes"`
	// FlagMissingDocs asks the AI reviewer to flag behavior changes that do not update README.md or docs/pipeline.yaml.
	// Nil means enabled.
	FlagMissingDocs *bool `yaml:"flag_missing_docs"`
}

// FlagMissingDocsEnabled reports whether the AI review prompt includes the documentation rule.
func (c ReviewConfig) FlagMissingDocsEnabled() bool {
	return c.FlagMissingDocs == nil || *c.FlagMissingDocs
}

type WorkspaceConfig struct {
	BaseDir        string `yaml:"base_dir"`
	Mode           string `yaml:"mode"`
	ContainerImage string `yaml:"container_image"`
	GoModCache     string `yaml:"go_mod_cache"`
	OfflineGoFlags bool   `yaml:"offline_go_flags"`
}

type RepoConfig struct {
	Name               string     `yaml:"name"`
	Enabled            bool       `yaml:"enabled"`
	DefaultBranch      string     `yaml:"default_branch"`
	AllowedCommands    [][]string `yaml:"allowed_commands"`
	HumanReviewers     []string   `yaml:"human_reviewers"`
	AuthorAssociations []string   `yaml:"author_associations"`
	TriggerLabelUsers  []string   `yaml:"trigger_label_users"`
	CodingModel        string     `yaml:"coding_model"`
	ReviewModel        string     `yaml:"review_model"`
}

// DefaultConfig returns built-in defaults.
func DefaultConfig() *Config {
	return &Config{
		Server: ServerConfig{
			ListenAddr:        ":8080",
			WebhookPath:       "/webhooks/github",
			MetricsListenAddr: "127.0.0.1:9090",
			MetricsPath:       "/metrics",
		},
		Database: DatabaseConfig{
			Path: "./data/issue-factory.db",
		},
		GitHub: GitHubConfig{
			BotLogin:   "issue-factory[bot]",
			APIBaseURL: "https://api.github.com",
			GitBaseURL: "https://github.com",
		},
		OpenRouter: OpenRouterConfig{
			BaseURL:     "https://openrouter.ai/api/v1",
			CodingModel: "qwen/qwen3-coder",
			ReviewModel: "openai/gpt-4.1-mini",
			ModelPricing: map[string]ModelPrice{
				"anthropic/claude-sonnet-4.5": {PromptPer1M: 3.00, CompletionPer1M: 15.00},
				"openai/gpt-4.1-mini":         {PromptPer1M: 0.40, CompletionPer1M: 1.60},
				"qwen/qwen3-coder":            {PromptPer1M: 0.30, CompletionPer1M: 1.00},
			},
		},
		LLM: LLMConfig{
			Pricing: map[string]ModelPrice{
				"openrouter/qwen/qwen3-coder":    {PromptPer1M: 0.30, CompletionPer1M: 1.00},
				"openrouter/openai/gpt-4.1-mini": {PromptPer1M: 0.40, CompletionPer1M: 1.60},
			},
		},
		Runner: RunnerConfig{
			Kind: "adk",
		},
		Limits: LimitsConfig{
			MaxIterations:       5,
			MaxSteps:            25,
			MaxTokens:           150000,
			MaxCostUSD:          2.00,
			WallTimeout:         15 * time.Minute,
			GlobalConcurrency:   4,
			PerRepoConcurrency:  1,
			MaxReviewIterations: 2,
			MaxRetries:          3,
			RetryBaseBackoff:    10 * time.Second,
		},
		Security: SecurityConfig{
			AuthorAssociations:         []string{"OWNER", "MEMBER", "COLLABORATOR"},
			TriggerLabel:               "factory:run",
			TriggerLabelUsers:          []string{"cjbrown822"},
			TriggerLabelRejectComment:  false,
			TriggerLabelColor:          "6f42c1",
			TriggerLabelDescription:    "Only maintainers listed in issue-factory config can trigger",
			NeedsHumanLabel:            "factory:needs-human",
			NeedsHumanLabelColor:       "d93f0b",
			NeedsHumanLabelDescription: "Automated factory loop stopped before resolving; human attention needed",
			ClassificationLLMFallback:  false,
		},
		Review: ReviewConfig{
			HumanReviewers:          []string{"cjbrown822"},
			CheckRunName:            "ai-review",
			OrderCheckName:          "review-order",
			IterateOnRequestChanges: true,
		},
		Workspace: WorkspaceConfig{
			BaseDir:        "./workdirs",
			Mode:           "local",
			ContainerImage: "golang:1.27.3-bookworm",
			OfflineGoFlags: true,
		},
	}
}

// LoadDotenv reads KEY=VALUE pairs from path without overriding existing env vars.
func LoadDotenv(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	defer f.Close()
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		k = strings.TrimSpace(strings.TrimPrefix(k, "export "))
		v = strings.TrimSpace(v)
		if len(v) >= 2 && (v[0] == '"' || v[0] == '\'') && v[len(v)-1] == v[0] {
			v = v[1 : len(v)-1]
		}
		if _, exists := os.LookupEnv(k); !exists {
			_ = os.Setenv(k, v)
		}
	}
}

// Load resolves configuration using precedence:
// flags > environment > .env (unset vars only) > config file > defaults.
func Load(explicitPath string, flags *pflag.FlagSet) (*Config, string, error) {
	LoadDotenv(".env")
	cfg := DefaultConfig()

	path := explicitPath
	if path == "" {
		if _, err := os.Stat("issue-factory.yaml"); err == nil {
			path = "issue-factory.yaml"
		}
	}

	v := viper.New()
	if path != "" {
		b, err := os.ReadFile(path)
		if err != nil {
			return nil, "", fmt.Errorf("read config %s: %w", path, err)
		}
		if err := yaml.Unmarshal(b, cfg); err != nil {
			return nil, "", fmt.Errorf("parse config %s: %w", path, err)
		}
		v.SetConfigType(strings.TrimPrefix(filepath.Ext(path), "."))
		_ = v.ReadConfig(strings.NewReader(string(b)))
	}

	applyEnv(cfg)
	applyFlags(cfg, flags)

	if err := cfg.ResolveSecretFiles(); err != nil {
		return nil, path, err
	}
	return cfg, path, nil
}

func applyEnv(c *Config) {
	setStr := func(env string, dst *string) {
		if val, ok := os.LookupEnv(env); ok && val != "" {
			*dst = val
		}
	}
	setStr("ISSUE_FACTORY_LISTEN_ADDR", &c.Server.ListenAddr)
	setStr("ISSUE_FACTORY_WEBHOOK_PATH", &c.Server.WebhookPath)
	setStr("ISSUE_FACTORY_METRICS_LISTEN_ADDR", &c.Server.MetricsListenAddr)
	setStr("ISSUE_FACTORY_DB_PATH", &c.Database.Path)

	if v, ok := os.LookupEnv("GITHUB_APP_ID"); ok && v != "" {
		if id, err := strconv.ParseInt(strings.TrimSpace(v), 10, 64); err == nil {
			c.GitHub.AppID = id
		}
	}
	setStr("GITHUB_APP_PRIVATE_KEY_FILE", &c.GitHub.PrivateKeyFile)
	setStr("GITHUB_WEBHOOK_SECRET", &c.GitHub.WebhookSecret)
	setStr("GITHUB_WEBHOOK_SECRET_FILE", &c.GitHub.WebhookSecretFile)
	setStr("GITHUB_BOT_LOGIN", &c.GitHub.BotLogin)
	setStr("GITHUB_API_BASE_URL", &c.GitHub.APIBaseURL)
	setStr("GITHUB_GIT_BASE_URL", &c.GitHub.GitBaseURL)

	setStr("OPENROUTER_API_KEY", &c.OpenRouter.APIKey)
	setStr("OPENROUTER_API_KEY_FILE", &c.OpenRouter.APIKeyFile)
	setStr("OPENROUTER_BASE_URL", &c.OpenRouter.BaseURL)
	setStr("ISSUE_FACTORY_CODING_MODEL", &c.OpenRouter.CodingModel)
	setStr("ISSUE_FACTORY_REVIEW_MODEL", &c.OpenRouter.ReviewModel)
	setStr("ISSUE_FACTORY_RUNNER_KIND", &c.Runner.Kind)
	if raw := strings.TrimSpace(os.Getenv("ISSUE_FACTORY_MAX_ITERATIONS")); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			c.Limits.MaxIterations = n
		}
	}
	setStr("ISSUE_FACTORY_WORKSPACE_DIR", &c.Workspace.BaseDir)
	setStr("ISSUE_FACTORY_WORKSPACE_MODE", &c.Workspace.Mode)
}

func applyFlags(c *Config, flags *pflag.FlagSet) {
	if flags == nil {
		return
	}
	flagStr := func(name string, dst *string) {
		if f := flags.Lookup(name); f != nil && f.Changed {
			*dst = f.Value.String()
		}
	}
	flagStr("listen", &c.Server.ListenAddr)
	flagStr("metrics-listen", &c.Server.MetricsListenAddr)
	flagStr("db", &c.Database.Path)
	flagStr("coding-model", &c.OpenRouter.CodingModel)
	flagStr("review-model", &c.OpenRouter.ReviewModel)
	flagStr("runner", &c.Runner.Kind)
}

// ResolveSecretFiles loads secrets from *_file fields if direct values are empty.
func (c *Config) ResolveSecretFiles() error {
	if c.GitHub.WebhookSecret == "" && c.GitHub.WebhookSecretFile != "" {
		b, err := os.ReadFile(c.GitHub.WebhookSecretFile)
		if err != nil {
			return fmt.Errorf("read webhook secret file: %w", err)
		}
		c.GitHub.WebhookSecret = strings.TrimSpace(string(b))
	}
	if c.OpenRouter.APIKey == "" && c.OpenRouter.APIKeyFile != "" {
		b, err := os.ReadFile(c.OpenRouter.APIKeyFile)
		if err != nil {
			return fmt.Errorf("read openrouter api key file: %w", err)
		}
		c.OpenRouter.APIKey = strings.TrimSpace(string(b))
	}
	if err := resolveAgentKey(&c.LLM.Coder, "llm.coder"); err != nil {
		return err
	}
	if err := resolveAgentKey(&c.LLM.Reviewer, "llm.reviewer"); err != nil {
		return err
	}
	return nil
}

// Validate checks required settings and bounds.
func (c *Config) Validate() error {
	if c.Server.ListenAddr == "" {
		return errors.New("server.listen_addr is required")
	}
	if c.Database.Path == "" {
		return errors.New("database.path is required")
	}
	if c.GitHub.AppID <= 0 {
		return errors.New("github.app_id must be a positive integer")
	}
	if c.GitHub.PrivateKeyFile == "" {
		return errors.New("github.private_key_file is required")
	}
	if c.GitHub.WebhookSecret == "" {
		return errors.New("github.webhook_secret (or webhook_secret_file) is required")
	}
	if err := c.validateLLM(); err != nil {
		return err
	}
	c.Runner.Kind = strings.ToLower(strings.TrimSpace(c.Runner.Kind))
	if c.Runner.Kind == "" {
		c.Runner.Kind = "adk"
	}
	if c.Runner.Kind != "adk" && c.Runner.Kind != "openrouter" {
		return fmt.Errorf("runner.kind must be 'adk' or 'openrouter' (got %q)", c.Runner.Kind)
	}
	if c.Limits.MaxIterations <= 0 {
		return errors.New("limits.max_iterations must be positive")
	}
	if c.Limits.MaxSteps <= 0 || c.Limits.MaxTokens <= 0 || c.Limits.MaxCostUSD <= 0 {
		return errors.New("limits max_steps, max_tokens, and max_cost_usd must be positive")
	}
	if c.Limits.GlobalConcurrency <= 0 || c.Limits.PerRepoConcurrency <= 0 {
		return errors.New("limits global_concurrency and per_repo_concurrency must be positive")
	}
	if c.Workspace.Mode != "local" && c.Workspace.Mode != "container" {
		return fmt.Errorf("workspace.mode must be local or container, got %q", c.Workspace.Mode)
	}
	return nil
}

// Repo returns the RepoConfig for owner/name if enabled.
func (c *Config) Repo(fullName string) (*RepoConfig, bool) {
	for i := range c.Repos {
		if strings.EqualFold(c.Repos[i].Name, fullName) && c.Repos[i].Enabled {
			return &c.Repos[i], true
		}
	}
	return nil, false
}

// EffectiveAuthorAssociations returns repo-specific or global author associations.
func (c *Config) EffectiveAuthorAssociations(r *RepoConfig) []string {
	if r != nil && len(r.AuthorAssociations) > 0 {
		return r.AuthorAssociations
	}
	return c.Security.AuthorAssociations
}

// EffectiveTriggerLabelUsers returns repo-specific or global trigger label users.
func (c *Config) EffectiveTriggerLabelUsers(r *RepoConfig) []string {
	if r != nil && len(r.TriggerLabelUsers) > 0 {
		return r.TriggerLabelUsers
	}
	return c.Security.TriggerLabelUsers
}

// EffectiveHumanReviewers returns repo-specific or global human reviewers.
func (c *Config) EffectiveHumanReviewers(r *RepoConfig) []string {
	if r != nil && len(r.HumanReviewers) > 0 {
		return r.HumanReviewers
	}
	return c.Review.HumanReviewers
}

// EffectiveCodingModel returns repo-specific or global coding model.
func (c *Config) EffectiveCodingModel(r *RepoConfig) string {
	if r != nil && r.CodingModel != "" {
		return r.CodingModel
	}
	return c.OpenRouter.CodingModel
}

// EffectiveReviewModel returns repo-specific or global review model.
func (c *Config) EffectiveReviewModel(r *RepoConfig) string {
	if r != nil && r.ReviewModel != "" {
		return r.ReviewModel
	}
	return c.OpenRouter.ReviewModel
}

// IsAuthorAllowed checks if association is in the allowlist (case-insensitive; "*" allows all).
func IsAuthorAllowed(association string, allowlist []string) bool {
	for _, a := range allowlist {
		if a == "*" || strings.EqualFold(strings.TrimSpace(a), strings.TrimSpace(association)) {
			return true
		}
	}
	return false
}

// IsUserAllowed checks if login is in the allowlist (case-insensitive).
func IsUserAllowed(login string, allowlist []string) bool {
	if strings.TrimSpace(login) == "" {
		return false
	}
	for _, u := range allowlist {
		if strings.EqualFold(strings.TrimSpace(u), strings.TrimSpace(login)) {
			return true
		}
	}
	return false
}

const (
	ProviderOpenRouter = "openrouter"
	ProviderOpenAI     = "openai"
	ProviderAnthropic  = "anthropic"

	APIModeChatCompletions = "chat_completions"
	APIModeResponses       = "responses"

	DefaultOpenRouterBaseURL = "https://openrouter.ai/api/v1"
	DefaultOpenAIBaseURL     = "https://api.openai.com/v1"
	DefaultAnthropicBaseURL  = "https://api.anthropic.com"
)

func resolveAgentKey(a *AgentLLMConfig, label string) error {
	if a.APIKey == "" && strings.TrimSpace(a.APIKeyEnv) != "" {
		a.APIKey = strings.TrimSpace(os.Getenv(strings.TrimSpace(a.APIKeyEnv)))
	}
	if a.APIKey == "" && strings.TrimSpace(a.APIKeyFile) != "" {
		b, err := os.ReadFile(strings.TrimSpace(a.APIKeyFile))
		if err != nil {
			return fmt.Errorf("read %s.api_key_file: %w", label, err)
		}
		a.APIKey = strings.TrimSpace(string(b))
	}
	return nil
}

// EffectiveCoderLLM returns the resolved AgentLLMConfig for the coder agent,
// falling back to legacy openrouter.* settings when llm.coder fields are omitted.
func (c *Config) EffectiveCoderLLM(r *RepoConfig) AgentLLMConfig {
	return c.resolveAgentLLM(c.LLM.Coder, c.EffectiveCodingModel(r))
}

// EffectiveReviewerLLM returns the resolved AgentLLMConfig for the reviewer agent,
// falling back to legacy openrouter.* settings when llm.reviewer fields are omitted.
func (c *Config) EffectiveReviewerLLM(r *RepoConfig) AgentLLMConfig {
	return c.resolveAgentLLM(c.LLM.Reviewer, c.EffectiveReviewModel(r))
}

func (c *Config) resolveAgentLLM(in AgentLLMConfig, fallbackModel string) AgentLLMConfig {
	out := in
	out.Provider = strings.ToLower(strings.TrimSpace(out.Provider))
	if out.Provider == "" {
		out.Provider = ProviderOpenRouter
	}
	if strings.TrimSpace(out.Model) == "" {
		out.Model = fallbackModel
	}
	out.BaseURL = strings.TrimSpace(out.BaseURL)
	if out.BaseURL == "" {
		switch out.Provider {
		case ProviderOpenRouter:
			if strings.TrimSpace(c.OpenRouter.BaseURL) != "" {
				out.BaseURL = strings.TrimSpace(c.OpenRouter.BaseURL)
			} else {
				out.BaseURL = DefaultOpenRouterBaseURL
			}
		case ProviderOpenAI:
			out.BaseURL = DefaultOpenAIBaseURL
		case ProviderAnthropic:
			out.BaseURL = DefaultAnthropicBaseURL
		}
	}
	if out.APIKey == "" && strings.TrimSpace(out.APIKeyEnv) != "" {
		out.APIKey = strings.TrimSpace(os.Getenv(strings.TrimSpace(out.APIKeyEnv)))
	}
	if out.APIKey == "" {
		switch out.Provider {
		case ProviderOpenRouter:
			out.APIKey = c.OpenRouter.APIKey
		case ProviderOpenAI:
			if isHostedEndpoint(out.Provider, out.BaseURL) {
				out.APIKey = strings.TrimSpace(os.Getenv("OPENAI_API_KEY"))
			}
		case ProviderAnthropic:
			if isHostedEndpoint(out.Provider, out.BaseURL) {
				out.APIKey = strings.TrimSpace(os.Getenv("ANTHROPIC_API_KEY"))
			}
		}
	}
	out.APIMode = strings.ToLower(strings.TrimSpace(out.APIMode))
	if out.APIMode == "" && (out.Provider == ProviderOpenRouter || out.Provider == ProviderOpenAI) {
		out.APIMode = APIModeChatCompletions
	}
	return out
}

func isHostedEndpoint(provider, baseURL string) bool {
	u := strings.TrimRight(strings.ToLower(strings.TrimSpace(baseURL)), "/")
	switch provider {
	case ProviderOpenRouter:
		return u == "" || u == strings.TrimRight(DefaultOpenRouterBaseURL, "/")
	case ProviderOpenAI:
		return u == "" || u == strings.TrimRight(DefaultOpenAIBaseURL, "/")
	case ProviderAnthropic:
		return u == "" || u == strings.TrimRight(DefaultAnthropicBaseURL, "/")
	default:
		return false
	}
}

// PricingKey returns the canonical "<provider>/<model>" key used in llm.pricing.
func PricingKey(provider, modelName string) string {
	return strings.ToLower(strings.TrimSpace(provider)) + "/" + strings.TrimSpace(modelName)
}

// LookupModelPrice finds the configured price for provider+model.
// Checks llm.pricing["<provider>/<model>"], llm.pricing["<model>"], then openrouter.model_pricing["<model>"].
func (c *Config) LookupModelPrice(provider, modelName string) (ModelPrice, bool) {
	key := PricingKey(provider, modelName)
	if p, ok := c.LLM.Pricing[key]; ok {
		return p, true
	}
	if p, ok := c.LLM.Pricing[modelName]; ok {
		return p, true
	}
	if p, ok := c.OpenRouter.ModelPricing[modelName]; ok {
		return p, true
	}
	return ModelPrice{}, false
}

// EffectivePricingMap returns a merged map of all configured prices (both <provider>/<model> and bare <model>).
func (c *Config) EffectivePricingMap() map[string]ModelPrice {
	out := make(map[string]ModelPrice, len(c.OpenRouter.ModelPricing)+len(c.LLM.Pricing))
	for k, v := range c.OpenRouter.ModelPricing {
		out[k] = v
	}
	for k, v := range c.LLM.Pricing {
		out[k] = v
	}
	return out
}

func (c *Config) validateLLM() error {
	for k, p := range c.LLM.Pricing {
		pp, cp := p.Effective()
		if pp < 0 || cp < 0 {
			return fmt.Errorf("llm.pricing[%q] cannot have negative prices", k)
		}
	}
	for k, p := range c.OpenRouter.ModelPricing {
		pp, cp := p.Effective()
		if pp < 0 || cp < 0 {
			return fmt.Errorf("openrouter.model_pricing[%q] cannot have negative prices", k)
		}
	}

	coder := c.EffectiveCoderLLM(nil)
	reviewer := c.EffectiveReviewerLLM(nil)

	for _, pair := range []struct {
		name string
		cfg  AgentLLMConfig
	}{
		{"coder", coder},
		{"reviewer", reviewer},
	} {
		if err := c.ValidateAgentLLM(pair.name, pair.cfg); err != nil {
			return err
		}
	}

	// Also check per-repo model overrides so we fail closed at startup / config check.
	for _, r := range c.Repos {
		rCopy := r
		if r.CodingModel != "" {
			cc := c.EffectiveCoderLLM(&rCopy)
			if err := c.ValidateAgentLLM("repo "+r.Name+" coder", cc); err != nil {
				return err
			}
		}
		if r.ReviewModel != "" {
			rc := c.EffectiveReviewerLLM(&rCopy)
			if err := c.ValidateAgentLLM("repo "+r.Name+" reviewer", rc); err != nil {
				return err
			}
		}
	}

	if strings.EqualFold(strings.TrimSpace(c.Runner.Kind), "openrouter") && c.OpenRouter.APIKey == "" {
		return errors.New("openrouter.api_key (or OPENROUTER_API_KEY) is required when runner.kind is openrouter")
	}
	return nil
}

func (c *Config) ValidateAgentLLM(name string, a AgentLLMConfig) error {
	switch a.Provider {
	case ProviderOpenRouter, ProviderOpenAI, ProviderAnthropic:
	default:
		return fmt.Errorf("llm.%s.provider must be 'openrouter', 'openai', or 'anthropic' (got %q)", name, a.Provider)
	}
	if strings.TrimSpace(a.Model) == "" {
		return fmt.Errorf("llm.%s.model is required", name)
	}
	if a.Provider == ProviderOpenRouter || a.Provider == ProviderOpenAI {
		switch a.APIMode {
		case "", APIModeChatCompletions, APIModeResponses:
		default:
			return fmt.Errorf("llm.%s.api_mode must be 'chat_completions' or 'responses' (got %q)", name, a.APIMode)
		}
	}
	if isHostedEndpoint(a.Provider, a.BaseURL) && strings.TrimSpace(a.APIKey) == "" {
		return fmt.Errorf("API key is required for %s (%s at %s); set api_key_env, api_key_file, or provider env var", name, a.Provider, a.BaseURL)
	}
	if _, ok := c.LookupModelPrice(a.Provider, a.Model); !ok {
		return fmt.Errorf("missing model pricing for %s: add %q under llm.pricing (use price: 0 for local/free models)", name, PricingKey(a.Provider, a.Model))
	}
	return nil
}
