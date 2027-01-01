package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/spf13/cobra"

	"github.com/apex-nerd-labs/issue-factory/internal/config"
	"github.com/apex-nerd-labs/issue-factory/internal/github"
	"github.com/apex-nerd-labs/issue-factory/internal/metrics"
	"github.com/apex-nerd-labs/issue-factory/internal/openrouter"
	"github.com/apex-nerd-labs/issue-factory/internal/orchestrator"
	"github.com/apex-nerd-labs/issue-factory/internal/runner"
	"github.com/apex-nerd-labs/issue-factory/internal/store"
	"github.com/apex-nerd-labs/issue-factory/internal/version"
	"github.com/apex-nerd-labs/issue-factory/internal/webhook"
)

var cfgFile string

func main() {
	if err := newRootCmd().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:     "issue-factory",
		Short:   "GitHub App service turning issues into AI-reviewed, human-gated pull requests",
		Version: version.Get().Version,
	}
	root.SetVersionTemplate(version.Get().String())
	root.PersistentFlags().StringVarP(&cfgFile, "config", "c", "", "path to YAML config file (default: ./issue-factory.yaml if present)")
	root.PersistentFlags().String("listen", "", "webhook HTTP listen address (overrides config/env)")
	root.PersistentFlags().String("metrics-listen", "", "metrics HTTP listen address (overrides config/env)")
	root.PersistentFlags().String("db", "", "SQLite database path (overrides config/env)")
	root.PersistentFlags().String("coding-model", "", "OpenRouter coding model (overrides config/env)")
	root.PersistentFlags().String("review-model", "", "OpenRouter review model (overrides config/env)")
	root.PersistentFlags().String("runner", "", "agent runner kind: adk or openrouter (overrides config/env)")

	root.AddCommand(newServeCmd(), newConfigCmd(), newJobsCmd(), newLLMCmd(), newVersionCmd())
	return root
}

func newServeCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "serve",
		Short: "Run the webhook server, metrics server, and durable job workers",
		RunE: func(cmd *cobra.Command, args []string) error {
			logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
			cfg, loadedFrom, err := config.Load(cfgFile, cmd.Flags())
			if err != nil {
				return err
			}
			if err := cfg.Validate(); err != nil {
				return fmt.Errorf("invalid config: %w", err)
			}
			privKey, err := github.LoadPrivateKeyFile(cfg.GitHub.PrivateKeyFile)
			if err != nil {
				return err
			}
			st, err := store.Open(cfg.Database.Path)
			if err != nil {
				return err
			}
			defer st.Close()

			reg := metrics.New()
			ghClient := github.NewClient(cfg.GitHub.AppID, privKey, cfg.GitHub.APIBaseURL, nil)
			orClient := openrouter.NewClient(cfg.OpenRouter.APIKey, cfg.OpenRouter.BaseURL, cfg.OpenRouter.ModelPricing, nil)
			agentRunner, err := runner.NewFromConfig(cfg, orClient)
			if err != nil {
				return err
			}
			orch := orchestrator.New(cfg, st, ghClient, agentRunner, reg, logger)

			mux := http.NewServeMux()
			mux.Handle(cfg.Server.WebhookPath, webhook.NewHandler(cfg, st, reg, logger))
			mux.Handle("/healthz", webhook.HealthHandler())

			srv := &http.Server{
				Addr:              cfg.Server.ListenAddr,
				Handler:           mux,
				ReadHeaderTimeout: 10 * time.Second,
			}

			var metricsSrv *http.Server
			if cfg.Server.MetricsListenAddr != "" {
				mMux := http.NewServeMux()
				mMux.Handle(cfg.Server.MetricsPath, reg.Handler())
				mMux.Handle("/healthz", webhook.HealthHandler())
				metricsSrv = &http.Server{
					Addr:              cfg.Server.MetricsListenAddr,
					Handler:           mMux,
					ReadHeaderTimeout: 5 * time.Second,
				}
			}

			ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
			defer stop()

			go orch.Run(ctx)

			if metricsSrv != nil {
				go func() {
					logger.Info("metrics server listening", "addr", metricsSrv.Addr, "path", cfg.Server.MetricsPath)
					if err := metricsSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
						logger.Error("metrics server error", "err", err)
					}
				}()
			}

			go func() {
				<-ctx.Done()
				shutCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
				defer cancel()
				_ = srv.Shutdown(shutCtx)
				if metricsSrv != nil {
					_ = metricsSrv.Shutdown(shutCtx)
				}
			}()

			logger.Info("issue-factory serving",
				"addr", cfg.Server.ListenAddr,
				"webhook_path", cfg.Server.WebhookPath,
				"config_file", loadedFrom,
				"coding_model", cfg.OpenRouter.CodingModel,
				"review_model", cfg.OpenRouter.ReviewModel,
				"repos_configured", len(cfg.Repos))

			if err := srv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
				return err
			}
			return nil
		},
	}
}

func newConfigCmd() *cobra.Command {
	cfgCmd := &cobra.Command{
		Use:   "config",
		Short: "Inspect and validate configuration",
	}
	cfgCmd.AddCommand(&cobra.Command{
		Use:   "check",
		Short: "Validate resolved configuration without printing secrets",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, loadedFrom, err := config.Load(cfgFile, cmd.Flags())
			if err != nil {
				return err
			}
			if err := cfg.Validate(); err != nil {
				return fmt.Errorf("config invalid: %w", err)
			}
			fmt.Printf("Config OK (source: %s)\n", loadedFrom)
			fmt.Printf("  listen_addr:         %s\n", cfg.Server.ListenAddr)
			fmt.Printf("  metrics_listen_addr: %s\n", cfg.Server.MetricsListenAddr)
			fmt.Printf("  database:            %s\n", cfg.Database.Path)
			coder := cfg.EffectiveCoderLLM(nil)
			reviewer := cfg.EffectiveReviewerLLM(nil)
			fmt.Printf("  coder_llm:           %s/%s (%s)\n", coder.Provider, coder.Model, coder.BaseURL)
			fmt.Printf("  reviewer_llm:        %s/%s (%s)\n", reviewer.Provider, reviewer.Model, reviewer.BaseURL)
			fmt.Printf("  trigger_label:       %s (users: %v)\n", cfg.Security.TriggerLabel, cfg.Security.TriggerLabelUsers)
			fmt.Printf("  repos:               %d configured\n", len(cfg.Repos))
			return nil
		},
	})
	return cfgCmd
}

func newJobsCmd() *cobra.Command {
	jobsCmd := &cobra.Command{
		Use:   "jobs",
		Short: "Inspect and retry durable queue jobs",
	}
	var statusFilter string
	var limit int
	listCmd := &cobra.Command{
		Use:   "list",
		Short: "List recent jobs from SQLite",
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, _, err := config.Load(cfgFile, cmd.Flags())
			if err != nil {
				return err
			}
			st, err := store.Open(cfg.Database.Path)
			if err != nil {
				return err
			}
			defer st.Close()
			jobs, err := st.ListJobs(context.Background(), statusFilter, limit)
			if err != nil {
				return err
			}
			tw := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
			fmt.Fprintln(tw, "ID\tKIND\tSTATUS\tREPO\tISSUE\tPR\tATTEMPTS\tLAST_ERROR")
			for _, j := range jobs {
				fmt.Fprintf(tw, "%d\t%s\t%s\t%s\t%d\t%d\t%d/%d\t%s\n",
					j.ID, j.Kind, j.Status, j.Repo, j.IssueNumber, j.PRNumber, j.Attempts, j.MaxAttempts, j.LastError)
			}
			return tw.Flush()
		},
	}
	listCmd.Flags().StringVar(&statusFilter, "status", "", "filter by status (queued, running, completed, dead_letter)")
	listCmd.Flags().IntVar(&limit, "limit", 50, "maximum rows to return")

	retryCmd := &cobra.Command{
		Use:   "retry <job-id>",
		Short: "Re-queue a dead-letter job",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			id, err := strconv.ParseInt(args[0], 10, 64)
			if err != nil {
				return fmt.Errorf("invalid job id: %w", err)
			}
			cfg, _, err := config.Load(cfgFile, cmd.Flags())
			if err != nil {
				return err
			}
			st, err := store.Open(cfg.Database.Path)
			if err != nil {
				return err
			}
			defer st.Close()
			if err := st.RetryDeadLetter(context.Background(), id); err != nil {
				return err
			}
			fmt.Printf("Re-queued dead-letter job %d\n", id)
			return nil
		},
	}

	jobsCmd.AddCommand(listCmd, retryCmd)
	return jobsCmd
}
