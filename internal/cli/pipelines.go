package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/spf13/cobra"

	pipe2 "github.com/pipe2-ai/sdk-go"
)

func newPipelinesCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "pipelines",
		Aliases: []string{"pipeline"},
		Short:   "List, inspect, estimate, and run Pipe2.ai pipelines",
	}
	c.AddCommand(newPipelinesListCmd(), newPipelinesGetCmd(), newPipelinesModelsCmd(), newPipelinesEstimateCmd(), newPipelinesRunCmd())
	return c
}

func newPipelinesListCmd() *cobra.Command {
	var limit int
	var page int
	c := &cobra.Command{
		Use:   "list",
		Short: "List available pipelines",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if page < 1 {
				return &ExitError{Code: ExitUsage, Err: fmt.Errorf("--page must be >= 1 (got %d)", page)}
			}
			if limit < 1 {
				return &ExitError{Code: ExitUsage, Err: fmt.Errorf("--limit must be >= 1 (got %d)", limit)}
			}
			client, err := MustClient()
			if err != nil {
				return err
			}
			offset := (page - 1) * limit
			resp, err := pipe2.GetPipelinesList(cmd.Context(), client, &limit, &offset)
			if err != nil {
				return classifyAPIError(err)
			}
			return Out(resp.Pipelines)
		},
	}
	c.Flags().IntVar(&limit, "limit", 20, "number of pipelines per page")
	c.Flags().IntVar(&page, "page", 1, "page number (1-based)")
	return c
}

func newPipelinesGetCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "get <slug>",
		Short: "Show a pipeline's input and output schemas",
		Args: func(cmd *cobra.Command, args []string) error {
			if err := cobra.ExactArgs(1)(cmd, args); err != nil {
				return &ExitError{Code: ExitUsage, Err: err}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := MustClient()
			if err != nil {
				return err
			}
			resp, err := pipe2.GetPipelineBySlug(cmd.Context(), client, args[0])
			if err != nil {
				return classifyAPIError(err)
			}
			if len(resp.Pipelines) == 0 {
				return &ExitError{Code: ExitNotFound, Err: fmt.Errorf("pipeline %s not found", args[0])}
			}
			return Out(resp.Pipelines[0])
		},
	}
}

func newPipelinesModelsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "models <pipeline-slug>",
		Short: "List models and input schemas attached to a pipeline",
		Args: func(cmd *cobra.Command, args []string) error {
			if err := cobra.ExactArgs(1)(cmd, args); err != nil {
				return &ExitError{Code: ExitUsage, Err: err}
			}
			return nil
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := MustClient()
			if err != nil {
				return err
			}
			resp, err := pipe2.PipelineModels(cmd.Context(), client, args[0])
			if err != nil {
				return classifyAPIError(err)
			}
			models := resp.Pipeline_models
			if models == nil {
				models = []pipe2.PipelineModelsPipeline_models{}
			}
			return Out(models)
		},
	}
}

func newPipelinesEstimateCmd() *cobra.Command {
	var slug, inputFile, inputStr string
	c := &cobra.Command{
		Use:   "estimate [PIPELINE]",
		Short: "Estimate pipeline credit cost",
		Long: `Estimate the credit reservation and expected charge for a pipeline input without dispatching a run.

Examples:
  pipe2 pipelines estimate --pipeline video-generator --input ./input.json
  pipe2 pipelines estimate --pipeline video-generator --input-json '{"prompt":"a cat"}'`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			slug, err := pipelineSlug(slug, args)
			if err != nil {
				return &ExitError{Code: ExitUsage, Err: err}
			}
			raw, err := readInput(inputFile, inputStr)
			if err != nil {
				return &ExitError{Code: ExitUsage, Err: err}
			}
			client, err := MustClient()
			if err != nil {
				return err
			}
			resp, err := pipe2.EstimatePipelineCost(cmd.Context(), client, slug, json.RawMessage(raw))
			if err != nil {
				return classifyAPIError(err)
			}
			if resp.Estimate_pipeline_cost == nil {
				return fmt.Errorf("pipeline cost estimate returned no result")
			}
			return Out(resp.Estimate_pipeline_cost)
		},
	}
	c.Flags().StringVar(&slug, "pipeline", "", "pipeline slug, unless given as the argument")
	c.Flags().StringVar(&inputFile, "input", "", `path to JSON input file, "-" for stdin, or inline JSON`)
	c.Flags().StringVar(&inputStr, "input-json", "", "inline JSON input")
	return c
}

func newPipelinesRunCmd() *cobra.Command {
	var (
		slug      string
		inputFile string
		inputStr  string
		wait      bool
		waitTO    = seconds(10 * time.Minute)
	)
	c := &cobra.Command{
		Use:   "run [PIPELINE]",
		Short: "Dispatch a pipeline run",
		Long: `Dispatch a pipeline run with the given JSON input.

Examples:
  pipe2 pipelines run --pipeline video-generator --input ./input.json
  echo '{"prompt":"a cat"}' | pipe2 pipelines run --pipeline video-generator --input -
  pipe2 pipelines run --pipeline video-generator --input-json '{"prompt":"a cat"}' --wait`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			slug, err := pipelineSlug(slug, args)
			if err != nil {
				return &ExitError{Code: ExitUsage, Err: err}
			}
			raw, err := readInput(inputFile, inputStr)
			if err != nil {
				return &ExitError{Code: ExitUsage, Err: err}
			}

			client, err := MustClient()
			if err != nil {
				return err
			}
			Status("dispatching pipeline %s...", slug)
			resp, err := pipe2.RunPipeline(cmd.Context(), client, slug, json.RawMessage(raw))
			if err != nil {
				return classifyAPIError(err)
			}
			result := map[string]any{"run": resp.Run_pipeline}

			if wait && resp.Run_pipeline != nil {
				runID := resp.Run_pipeline.Run_id
				Status("waiting for run %s...", runID)
				final, err := waitForRun(cmd.Context(), client, runID, time.Duration(waitTO))
				if err != nil {
					return err
				}
				result["final"] = final
			}
			return Out(result)
		},
	}
	c.Flags().StringVar(&slug, "pipeline", "", "pipeline slug, unless given as the argument")
	c.Flags().StringVar(&inputFile, "input", "", `path to JSON input file, "-" for stdin, or inline JSON`)
	c.Flags().StringVar(&inputStr, "input-json", "", "inline JSON input")
	c.Flags().BoolVar(&wait, "wait", false, "block until the run reaches a terminal status")
	c.Flags().Var(&waitTO, "wait-timeout", "max time to wait when --wait is set: 15m, 90s, or a number of seconds")
	return c
}

// pipelineSlug is the slug given by --pipeline or as the one argument.
func pipelineSlug(flag string, args []string) (string, error) {
	switch {
	case len(args) == 1 && flag != "" && flag != args[0]:
		return "", fmt.Errorf("two pipelines given: %q and --pipeline %q", args[0], flag)
	case len(args) == 1:
		return args[0], nil
	case flag == "":
		return "", fmt.Errorf("--pipeline is required")
	}
	return flag, nil
}

// seconds is a duration flag that also takes a plain number of seconds.
type seconds time.Duration

func (s *seconds) String() string { return time.Duration(*s).String() }
func (s *seconds) Type() string   { return "duration" }

func (s *seconds) Set(value string) error {
	if d, err := time.ParseDuration(value); err == nil && d >= 0 {
		*s = seconds(d)
		return nil
	}
	n, err := strconv.ParseFloat(value, 64)
	if err != nil || n < 0 {
		return fmt.Errorf("want a duration such as 15m or 90s, or a number of seconds")
	}
	*s = seconds(time.Duration(n * float64(time.Second)))
	return nil
}

// readInput resolves a file/stdin/inline-json combo into raw bytes. Exactly
// one source must be supplied; JSON given to --input itself counts as inline.
func readInput(file, inline string) ([]byte, error) {
	if strings.HasPrefix(strings.TrimSpace(file), "{") && inline == "" {
		file, inline = "", file
	}
	if (file == "" && inline == "") || (file != "" && inline != "") {
		return nil, fmt.Errorf("exactly one of --input or --input-json is required")
	}
	if inline != "" {
		// Validate it parses.
		var tmp any
		if err := json.Unmarshal([]byte(inline), &tmp); err != nil {
			return nil, fmt.Errorf("--input-json is not valid JSON: %w", err)
		}
		return []byte(inline), nil
	}
	var r io.Reader
	if file == "-" {
		r = os.Stdin
	} else {
		f, err := os.Open(file)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		r = f
	}
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	var tmp any
	if err := json.Unmarshal(data, &tmp); err != nil {
		return nil, fmt.Errorf("input is not valid JSON: %w", err)
	}
	return data, nil
}
