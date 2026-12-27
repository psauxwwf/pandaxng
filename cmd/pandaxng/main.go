package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"

	"charm.land/fang/v2"
	"github.com/spf13/cobra"

	"pandaxng/internal/pandaxng"
)

var (
	version = "dev"
	commit  = "none"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := fang.Execute(ctx, rootCmd(), fang.WithVersion(version), fang.WithCommit(commit)); err != nil {
		os.Exit(1)
	}
}

func rootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:           "pandaxng",
		Short:         "Web search and page fetching through Lightpanda",
		SilenceUsage:  true,
		SilenceErrors: true,
		Args:          cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return cmd.Help()
		},
		CompletionOptions: cobra.CompletionOptions{DisableDefaultCmd: true},
	}
	root.SetHelpCommand(&cobra.Command{Hidden: true})
	root.AddCommand(searchCmd(), fetchCmd(), mcpCmd())
	return root
}

type searchConfig struct {
	query       string
	listEngines bool
	options     pandaxng.Options
}

func searchCmd() *cobra.Command {
	var options pandaxng.Options
	var listEngines bool
	cmd := &cobra.Command{
		Use:   "search QUERY",
		Short: "Web metasearch through Lightpanda PandaScript",
		Args: func(cmd *cobra.Command, args []string) error {
			if listEngines {
				return cobra.NoArgs(cmd, args)
			}
			return cobra.ExactArgs(1)(cmd, args)
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg := searchConfig{listEngines: listEngines, options: options}
			if !listEngines {
				cfg.query = args[0]
			}
			return runSearch(cmd.Context(), cfg, cmd.OutOrStdout())
		},
	}
	cmd.Flags().StringSliceVar(&options.Engines, "engines", pandaxng.Engines(), "comma-separated search engines")
	cmd.Flags().IntVar(&options.Limit, "limit", 10, "results per engine (1–50)")
	cmd.Flags().DurationVar(&options.Timeout, "timeout", pandaxng.DefaultSearchTimeout, "timeout per engine (1s–2m)")
	waitUntilFlag(cmd, &options.WaitUntil, pandaxng.DefaultSearchWaitUntil)
	cmd.Flags().IntVar(&options.Jobs, "jobs", 4, "parallel browsers (1–4)")
	cmd.Flags().StringVar(&options.Language, "language", "en-US", "browser locale")
	cmd.Flags().StringVar(&options.Binary, "lightpanda", "lightpanda", "Lightpanda executable")
	cmd.Flags().BoolVar(&options.DisableAdblock, "disable-adblock", false, "disable EasyList and EasyPrivacy filtering")
	cmd.Flags().BoolVar(&listEngines, "list-engines", false, "list supported engines")
	return cmd
}

func runSearch(ctx context.Context, cfg searchConfig, output io.Writer) error {
	if cfg.listEngines {
		for _, engine := range pandaxng.Engines() {
			if _, err := fmt.Fprintln(output, engine); err != nil {
				return fmt.Errorf("list engines: %w", err)
			}
		}
		return nil
	}
	report, err := pandaxng.Search(ctx, cfg.query, cfg.options)
	if err != nil {
		return fmt.Errorf("search: %w", err)
	}
	encoder := json.NewEncoder(output)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(report); err != nil {
		return fmt.Errorf("encode search report: %w", err)
	}
	for _, engine := range report {
		if engine.Status == "ok" || engine.Status == "empty" {
			return nil
		}
	}
	return errors.New("search: no search engine returned a successful response")
}

func fetchCmd() *cobra.Command {
	var options pandaxng.FetchOptions
	cmd := &cobra.Command{
		Use:   "fetch URL",
		Short: "Fetch a page through Lightpanda as Markdown, HTML or a text semantic tree",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			return runFetch(cmd.Context(), args[0], options, cmd.OutOrStdout())
		},
	}
	cmd.Flags().DurationVar(&options.Timeout, "timeout", pandaxng.DefaultFetchTimeout, "fetch timeout (1s–2m)")
	cmd.Flags().StringVar(&options.Format, "format", pandaxng.DefaultFetchFormat, "output format: md, html, semantic_tree_text (markdown is an alias for md)")
	waitUntilFlag(cmd, &options.WaitUntil, pandaxng.DefaultFetchWaitUntil)
	cmd.Flags().StringVar(&options.Language, "language", "en-US", "browser locale")
	cmd.Flags().StringVar(&options.Binary, "lightpanda", "lightpanda", "Lightpanda executable")
	cmd.Flags().BoolVar(&options.DisableAdblock, "disable-adblock", false, "disable EasyList and EasyPrivacy filtering")
	return cmd
}

func runFetch(ctx context.Context, rawURL string, options pandaxng.FetchOptions, output io.Writer) error {
	content, err := pandaxng.FetchContent(ctx, rawURL, options)
	if err != nil {
		return fmt.Errorf("fetch: %w", err)
	}
	if _, err := fmt.Fprint(output, content); err != nil {
		return fmt.Errorf("write fetch output: %w", err)
	}
	return nil
}

func waitUntilFlag(cmd *cobra.Command, mode *string, fallback string) {
	cmd.Flags().StringVar(mode, "wait-until", fallback,
		"wait state: load, domcontentloaded, networkalmostidle, networkidle, done")
}
