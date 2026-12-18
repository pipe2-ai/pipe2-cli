package cli

import (
	"encoding/json"
	"fmt"
	"strings"

	pipe2 "github.com/pipe2-ai/sdk-go"
	"github.com/spf13/cobra"
)

func newStylesCmd() *cobra.Command {
	c := &cobra.Command{
		Use:     "styles",
		Aliases: []string{"style"},
		Short:   "Inspect video editing Style Kits and House Style preferences",
	}
	c.AddCommand(
		newStylesListCmd(),
		newStylesGetCmd(),
		newStylesHouseStyleCmd(),
	)
	return c
}

type styleKitSummaryView struct {
	ID               string          `json:"id"`
	Slug             *string         `json:"slug,omitempty"`
	Name             string          `json:"name"`
	Summary          string          `json:"summary"`
	Category         string          `json:"category"`
	InputMode        string          `json:"input_mode"`
	PromptHint       string          `json:"prompt_hint,omitempty"`
	Tags             json.RawMessage `json:"tags,omitempty"`
	Featured         bool            `json:"featured"`
	IsBuiltin        bool            `json:"is_builtin"`
	PreviewPosterURL *string         `json:"preview_poster_url,omitempty"`
	PreviewVideoURL  *string         `json:"preview_video_url,omitempty"`
	ExampleSlug      *string         `json:"example_slug,omitempty"`
	UpdatedAt        string          `json:"updated_at"`
}

type styleKitDetailView struct {
	styleKitSummaryView
	StyleMarkdown     string          `json:"style_markdown"`
	ReferenceAssetIDs json.RawMessage `json:"reference_asset_ids,omitempty"`
	SourceProjectID   *string         `json:"source_project_id,omitempty"`
	BeforePosterURL   *string         `json:"before_poster_url,omitempty"`
	BeforeVideoURL    *string         `json:"before_video_url,omitempty"`
	CreatedAt         string          `json:"created_at"`
}

type houseStyleRuleView struct {
	ID        string `json:"id"`
	Text      string `json:"text"`
	CreatedAt string `json:"created_at"`
}

type houseStyleOutputView struct {
	MemoryEnabled bool                 `json:"memory_enabled"`
	Rules         []houseStyleRuleView `json:"rules"`
}

func newStylesListCmd() *cobra.Command {
	var (
		limit    int
		offset   int
		builtin  bool
		category string
	)
	c := &cobra.Command{
		Use:   "list",
		Short: "List available built-in Style Kits and your saved custom styles",
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := MustClient()
			if err != nil {
				return err
			}
			resp, err := pipe2.GetAvailableStyleKits(cmd.Context(), client, &limit, &offset)
			if err != nil {
				return classifyAPIError(err)
			}

			catFilter := strings.ToLower(strings.TrimSpace(category))
			items := make([]styleKitSummaryView, 0, len(resp.Style_kits))
			for _, k := range resp.Style_kits {
				if builtin && !k.Is_builtin {
					continue
				}
				if catFilter != "" && !strings.EqualFold(strings.TrimSpace(k.Category), catFilter) {
					continue
				}
				items = append(items, styleKitSummaryView{
					ID:               k.Id,
					Slug:             k.Slug,
					Name:             k.Name,
					Summary:          k.Summary,
					Category:         k.Category,
					InputMode:        k.Input_mode,
					PromptHint:       k.Prompt_hint,
					Tags:             k.Tags,
					Featured:         k.Featured,
					IsBuiltin:        k.Is_builtin,
					PreviewPosterURL: k.Preview_poster_url,
					PreviewVideoURL:  k.Preview_video_url,
					ExampleSlug:      k.Example_slug,
					UpdatedAt:        k.Updated_at,
				})
			}

			if Globals.JSON {
				return Out(items)
			}
			if len(items) == 0 {
				fmt.Println("No matching styles found.")
				return nil
			}
			for _, s := range items {
				slug := "-"
				if s.Slug != nil && *s.Slug != "" {
					slug = *s.Slug
				}
				kind := "custom"
				if s.IsBuiltin {
					kind = "builtin"
				}
				fmt.Printf("%s\t%s\t%s\t%s\t%s\n", s.ID, slug, kind, s.Category, s.Name)
			}
			return nil
		},
	}
	c.Flags().IntVar(&limit, "limit", 50, "Maximum style kits to return")
	c.Flags().IntVar(&offset, "offset", 0, "Offset for pagination")
	c.Flags().BoolVar(&builtin, "builtin", false, "Include only built-in style presets")
	c.Flags().StringVar(&category, "category", "", "Filter by style category (e.g. talking_head)")
	return c
}

func newStylesGetCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "get <id-or-slug>",
		Short: "Get full Style Kit details including creative direction markdown",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			target := strings.TrimSpace(args[0])
			client, err := MustClient()
			if err != nil {
				return err
			}

			var detail *styleKitDetailView
			if isStyleUUID(target) {
				resp, err := pipe2.GetStyleKitById(cmd.Context(), client, target)
				if err != nil {
					return classifyAPIError(err)
				}
				if k := resp.Style_kits_by_pk; k != nil {
					detail = &styleKitDetailView{
						styleKitSummaryView: styleKitSummaryView{
							ID:               k.Id,
							Slug:             k.Slug,
							Name:             k.Name,
							Summary:          k.Summary,
							Category:         k.Category,
							InputMode:        k.Input_mode,
							PromptHint:       k.Prompt_hint,
							Tags:             k.Tags,
							Featured:         k.Featured,
							IsBuiltin:        k.Is_builtin,
							PreviewPosterURL: k.Preview_poster_url,
							PreviewVideoURL:  k.Preview_video_url,
							ExampleSlug:      k.Example_slug,
							UpdatedAt:        k.Updated_at,
						},
						StyleMarkdown:     k.Style_markdown,
						ReferenceAssetIDs: k.Reference_asset_ids,
						SourceProjectID:   k.Source_project_id,
						BeforePosterURL:   k.Before_poster_url,
						BeforeVideoURL:    k.Before_video_url,
						CreatedAt:         k.Created_at,
					}
				}
			} else {
				limit := 100
				offset := 0
				resp, err := pipe2.GetAvailableStyleKits(cmd.Context(), client, &limit, &offset)
				if err != nil {
					return classifyAPIError(err)
				}
				for _, k := range resp.Style_kits {
					if k.Slug != nil && strings.EqualFold(strings.TrimSpace(*k.Slug), target) {
						detail = &styleKitDetailView{
							styleKitSummaryView: styleKitSummaryView{
								ID:               k.Id,
								Slug:             k.Slug,
								Name:             k.Name,
								Summary:          k.Summary,
								Category:         k.Category,
								InputMode:        k.Input_mode,
								PromptHint:       k.Prompt_hint,
								Tags:             k.Tags,
								Featured:         k.Featured,
								IsBuiltin:        k.Is_builtin,
								PreviewPosterURL: k.Preview_poster_url,
								PreviewVideoURL:  k.Preview_video_url,
								ExampleSlug:      k.Example_slug,
								UpdatedAt:        k.Updated_at,
							},
							StyleMarkdown:     k.Style_markdown,
							ReferenceAssetIDs: k.Reference_asset_ids,
							SourceProjectID:   k.Source_project_id,
							BeforePosterURL:   k.Before_poster_url,
							BeforeVideoURL:    k.Before_video_url,
							CreatedAt:         k.Created_at,
						}
						break
					}
				}
			}

			if detail == nil {
				return &ExitError{
					Code: ExitNotFound,
					Err:  fmt.Errorf("style kit %q not found", target),
				}
			}

			if Globals.JSON {
				return Out(detail)
			}
			fmt.Printf("ID:       %s\n", detail.ID)
			if detail.Slug != nil && *detail.Slug != "" {
				fmt.Printf("Slug:     %s\n", *detail.Slug)
			}
			fmt.Printf("Name:     %s\n", detail.Name)
			fmt.Printf("Category: %s\n", detail.Category)
			if detail.Summary != "" {
				fmt.Printf("Summary:  %s\n", detail.Summary)
			}
			if strings.TrimSpace(detail.StyleMarkdown) != "" {
				fmt.Printf("\n%s\n", detail.StyleMarkdown)
			}
			return nil
		},
	}
	return c
}

func newStylesHouseStyleCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "house-style",
		Short: "Read your saved recurring House Style preferences",
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := MustClient()
			if err != nil {
				return err
			}
			resp, err := pipe2.GetHouseStyle(cmd.Context(), client)
			if err != nil {
				return classifyAPIError(err)
			}

			memoryEnabled := true
			if len(resp.Assistant_settings) > 0 {
				memoryEnabled = resp.Assistant_settings[0].Memory_enabled
			}
			rules := make([]houseStyleRuleView, 0, len(resp.Assistant_memory))
			for _, r := range resp.Assistant_memory {
				rules = append(rules, houseStyleRuleView{
					ID:        r.Id,
					Text:      r.Text,
					CreatedAt: r.Created_at,
				})
			}
			out := houseStyleOutputView{
				MemoryEnabled: memoryEnabled,
				Rules:         rules,
			}
			if Globals.JSON {
				return Out(out)
			}
			fmt.Printf("Memory enabled: %t\n", out.MemoryEnabled)
			if len(out.Rules) == 0 {
				fmt.Println("No saved House Style rules.")
				return nil
			}
			for _, r := range out.Rules {
				fmt.Printf("- [%s] %s\n", r.ID, r.Text)
			}
			return nil
		},
	}
}

func isStyleUUID(s string) bool {
	if len(s) != 36 {
		return false
	}
	for i := 0; i < 36; i++ {
		c := s[i]
		if i == 8 || i == 13 || i == 18 || i == 23 {
			if c != '-' {
				return false
			}
			continue
		}
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}
