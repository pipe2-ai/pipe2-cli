package cli

import (
	"bufio"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"strings"
	"time"

	"github.com/Khan/genqlient/graphql"
	pipe2 "github.com/pipe2-ai/sdk-go"
	"github.com/spf13/cobra"
)

var (
	chatPollInterval        = 2 * time.Second
	chatInteractiveOverride *bool
)

func isChatInteractive() bool {
	if chatInteractiveOverride != nil {
		return *chatInteractiveOverride
	}
	return !Globals.JSON && isTerminal(os.Stdin) && isTerminal(os.Stdout)
}

func newChatCmd() *cobra.Command {
	c := &cobra.Command{
		Use:   "chat",
		Short: "Converse with the AI video editing assistant",
	}
	c.AddCommand(
		newChatListCmd(),
		newChatGetCmd(),
		newChatSendCmd(),
		newChatApproveCmd(),
		newChatCancelCmd(),
		newChatReplCmd(),
	)
	return c
}

type chatPendingApproval struct {
	Action        string `json:"action"`
	PlanMessageID string `json:"plan_message_id"`
	RequestID     string `json:"request_id,omitempty"`
	Summary       string `json:"summary,omitempty"`
	PreviewURL    string `json:"preview_url,omitempty"`
	AdditionalMC  int64  `json:"additional_mc,omitempty"`
}

type chatPendingCard struct {
	cardKey  string
	approval chatPendingApproval
}

type chatMessageView struct {
	ID        string          `json:"id"`
	Seq       int64           `json:"seq"`
	Role      string          `json:"role"`
	Kind      string          `json:"kind"`
	Status    *string         `json:"status,omitempty"`
	Text      string          `json:"text"`
	TurnID    *string         `json:"turn_id,omitempty"`
	Parts     json.RawMessage `json:"parts,omitempty"`
	CreatedAt string          `json:"created_at"`
}

type chatProjectView struct {
	ID        string           `json:"id"`
	SizeBytes int64            `json:"size_bytes,omitempty"`
	UpdatedAt string           `json:"updated_at"`
	View      *json.RawMessage `json:"view,omitempty"`
}

type chatTurnView struct {
	ID         string  `json:"id"`
	Status     string  `json:"status"`
	StopReason *string `json:"stop_reason,omitempty"`
	Error      *string `json:"error,omitempty"`
	ChargedMC  int64   `json:"charged_mc"`
	CreatedAt  string  `json:"created_at"`
}

type chatStateOutput struct {
	Status          string               `json:"status,omitempty"`
	ConversationID  string               `json:"conversation_id"`
	TurnID          string               `json:"turn_id,omitempty"`
	PlanMessageID   string               `json:"plan_message_id,omitempty"`
	Reply           string               `json:"reply,omitempty"`
	PendingApproval *chatPendingApproval `json:"pending_approval,omitempty"`
	NextCommand     string               `json:"next_command,omitempty"`
	Messages        []chatMessageView    `json:"messages,omitempty"`
	Projects        []chatProjectView    `json:"projects,omitempty"`
	LatestTurn      *chatTurnView        `json:"latest_turn,omitempty"`
}

func newChatListCmd() *cobra.Command {
	var (
		limit  int
		offset int
	)
	c := &cobra.Command{
		Use:   "list",
		Short: "List assistant conversations",
		RunE: func(cmd *cobra.Command, _ []string) error {
			client, err := MustClient()
			if err != nil {
				return err
			}
			resp, err := pipe2.GetConversations(cmd.Context(), client, limit, offset, nil, nil)
			if err != nil {
				return classifyAPIError(err)
			}
			if Globals.JSON {
				rows := resp.Conversations
				if rows == nil {
					rows = []pipe2.GetConversationsConversations{}
				}
				return Out(rows)
			}
			if len(resp.Conversations) == 0 {
				fmt.Println("No conversations yet.")
				return nil
			}
			for _, conv := range resp.Conversations {
				title := "Untitled conversation"
				if strings.TrimSpace(conv.Title) != "" {
					title = strings.TrimSpace(conv.Title)
				}
				status := ""
				if conv.Status != nil {
					status = *conv.Status
				}
				fmt.Printf("%s\t%s\t%s\n", conv.Id, status, title)
			}
			return nil
		},
	}
	c.Flags().IntVar(&limit, "limit", 20, "Maximum conversations to return")
	c.Flags().IntVar(&offset, "offset", 0, "Offset for pagination")
	return c
}

func newChatGetCmd() *cobra.Command {
	var limit int
	c := &cobra.Command{
		Use:   "get <conversation-id>",
		Short: "Get conversation messages, latest turn, and projects",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			client, err := MustClient()
			if err != nil {
				return err
			}
			convID := strings.TrimSpace(args[0])
			convResp, err := pipe2.GetConversation(cmd.Context(), client, convID)
			if err != nil {
				return classifyAPIError(err)
			}
			if convResp.Conversations_by_pk == nil {
				return &ExitError{
					Code: ExitNotFound,
					Err:  fmt.Errorf("conversation %q not found", convID),
				}
			}

			msgResp, err := pipe2.GetMessages(cmd.Context(), client, convID, nil, limit)
			if err != nil {
				return classifyAPIError(err)
			}
			projResp, _ := pipe2.GetConversationProjects(cmd.Context(), client, convID)
			turnResp, _ := pipe2.GetLatestTurn(cmd.Context(), client, convID)

			msgs := mapCLIChatMessages(msgResp.Messages)
			var projects []chatProjectView
			if projResp != nil {
				projects = mapCLIChatProjects(projResp.Projects)
			}
			var latestTurn *chatTurnView
			turnID := ""
			turnStatus := ""
			if turnResp != nil && len(turnResp.Turns) > 0 {
				latestTurn = mapCLIChatTurn(turnResp.Turns[0])
				turnID = latestTurn.ID
				turnStatus = strings.ToLower(strings.TrimSpace(latestTurn.Status))
			}

			var pending *chatPendingApproval
			if card := findChatPendingApproval(msgs, turnID, "", nil); card != nil {
				p := card.approval
				pending = &p
			}

			status := turnStatus
			if pending != nil {
				status = "approval_required"
			}
			out := chatStateOutput{
				Status:          status,
				ConversationID:  convID,
				TurnID:          turnID,
				Reply:           latestCLIAssistantReply(msgs, turnID),
				PendingApproval: pending,
				Messages:        msgs,
				Projects:        projects,
				LatestTurn:      latestTurn,
			}
			if pending != nil {
				out.PlanMessageID = pending.PlanMessageID
				out.NextCommand = buildApproveCommand(convID, *pending)
			}
			if Globals.JSON {
				return Out(out)
			}
			return printChatStateHuman(out)
		},
	}
	c.Flags().IntVar(&limit, "limit", 50, "Maximum messages to return")
	return c
}

func newChatSendCmd() *cobra.Command {
	var (
		messageFlag           string
		convID                string
		assets                []string
		styleKitID            string
		idemKey               string
		wait                  bool
		waitTimeout           time.Duration
		autoApprove           bool
		unattended            bool
		autoApproveMaxCredits float64
	)
	c := &cobra.Command{
		Use:   "send [message]",
		Short: "Send an instruction or follow-up message to the video assistant",
		Args:  cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			text := messageFlag
			if text == "" && len(args) > 0 {
				text = args[0]
			}
			if text == "-" {
				raw, err := io.ReadAll(os.Stdin)
				if err != nil {
					return &ExitError{Code: ExitUsage, Err: fmt.Errorf("read stdin: %w", err)}
				}
				text = string(raw)
			}
			text = strings.TrimSpace(text)
			if text == "" {
				return &ExitError{Code: ExitUsage, Err: fmt.Errorf("message is required (pass [message] or --message / -m)")}
			}

			client, err := MustClient()
			if err != nil {
				return err
			}

			var convPtr *string
			if strings.TrimSpace(convID) != "" {
				id := strings.TrimSpace(convID)
				convPtr = &id
			}
			var stylePtr *string
			if strings.TrimSpace(styleKitID) != "" {
				s := strings.TrimSpace(styleKitID)
				stylePtr = &s
			}
			if strings.TrimSpace(idemKey) == "" {
				idemKey, err = newChatUUIDv4()
				if err != nil {
					return &ExitError{Code: ExitGeneric, Err: fmt.Errorf("generate idempotency key: %w", err)}
				}
			}

			var unattendedPtr *bool
			if cmd.Flags().Changed("unattended") {
				u := unattended
				unattendedPtr = &u
			}
			var autoApproveMaxMCPtr *int
			if autoApproveMaxCredits > 0 {
				mc := int(math.Round(autoApproveMaxCredits * 1000))
				if mc > 0 {
					autoApproveMaxMCPtr = &mc
				}
			}

			sendResp, err := pipe2.AssistantSendMessage(cmd.Context(), client, convPtr, text, assets, stylePtr, nil, idemKey, unattendedPtr, autoApproveMaxMCPtr)
			if err != nil {
				return classifyAPIError(err)
			}
			res := sendResp.Assistant_send_message
			if !wait {
				out := map[string]any{
					"status":          "submitted",
					"conversation_id": res.Conversation_id,
					"message_id":      res.Message_id,
					"turn_id":         res.Turn_id,
				}
				if Globals.JSON {
					return Out(out)
				}
				fmt.Printf("Conversation: %s\nTurn:         %s\n", res.Conversation_id, res.Turn_id)
				return nil
			}

			return waitForChatTurn(cmd.Context(), client, res.Conversation_id, res.Turn_id, "", waitTimeout, autoApprove, nil)
		},
	}
	c.Flags().StringVarP(&messageFlag, "message", "m", "", "Prompt or revision feedback (pass '-' to read stdin)")
	c.Flags().StringVarP(&convID, "conversation", "c", "", "Existing conversation UUID (omit to start a new chat)")
	c.Flags().StringSliceVarP(&assets, "asset", "a", nil, "Asset UUID to attach (repeatable)")
	c.Flags().StringVar(&styleKitID, "style-kit", "", "Optional Style Kit UUID")
	c.Flags().StringVar(&idemKey, "idempotency-key", "", "Optional idempotency UUID")
	c.Flags().BoolVarP(&wait, "wait", "w", false, "Wait until the turn settles or pauses for approval")
	c.Flags().DurationVar(&waitTimeout, "wait-timeout", 15*time.Minute, "Maximum time to wait for a turn")
	c.Flags().BoolVar(&autoApprove, "auto-approve", false, "Automatically approve plan, checkpoint, and overage cards while waiting")
	c.Flags().BoolVar(&unattended, "unattended", false, "Run the turn autonomously without interactive forms or extra summary turns")
	c.Flags().Float64Var(&autoApproveMaxCredits, "auto-approve-max-credits", 0, "Automatically approve a proposed plan on the server if its ceiling fits within this credit cap (0-100)")
	return c
}

type chatApprovalDecision struct {
	action          string
	planMessageID   string
	approve         bool
	requestID       string
	additionalCapMC int
	note            string
}

func newChatApproveCmd() *cobra.Command {
	var (
		action          string
		convID          string
		requestID       string
		additionalCapMC int
		note            string
		decline         bool
		wait            bool
		waitTimeout     time.Duration
		autoApprove     bool
	)
	c := &cobra.Command{
		Use:   "approve <plan-message-id>",
		Short: "Approve or decline a pending plan, checkpoint, or overage authorization",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			planID := strings.TrimSpace(args[0])
			act := strings.ToLower(strings.TrimSpace(action))
			switch act {
			case "plan", "checkpoint", "overage":
			default:
				return &ExitError{Code: ExitUsage, Err: fmt.Errorf("--action must be plan, checkpoint, or overage")}
			}
			reqID := strings.TrimSpace(requestID)
			if act == "overage" && reqID == "" {
				return &ExitError{Code: ExitUsage, Err: fmt.Errorf("--request-id is required when --action=overage")}
			}
			conv := strings.TrimSpace(convID)
			if wait && conv == "" {
				return &ExitError{Code: ExitUsage, Err: fmt.Errorf("--conversation is required when --wait is set")}
			}

			client, err := MustClient()
			if err != nil {
				return err
			}

			dec := chatApprovalDecision{
				action:          act,
				planMessageID:   planID,
				approve:         !decline,
				requestID:       reqID,
				additionalCapMC: additionalCapMC,
				note:            strings.TrimSpace(note),
			}
			status, priceChanged, err := applyChatApproval(cmd.Context(), client, dec)
			if err != nil {
				return classifyAPIError(err)
			}

			if priceChanged {
				out := map[string]any{
					"action":          dec.action,
					"plan_message_id": dec.planMessageID,
					"approve":         dec.approve,
					"status":          "approval_required",
					"price_changed":   true,
				}
				if Globals.JSON {
					if oerr := Out(out); oerr != nil {
						return oerr
					}
				} else {
					fmt.Printf("Price changed for %s (%s). Review the updated quote before approving again.\n", dec.action, dec.planMessageID)
				}
				return &ExitError{
					Code: ExitApprovalRequired,
					Err:  fmt.Errorf("price changed for %s %s; review and re-approve", dec.action, dec.planMessageID),
				}
			}

			if !wait {
				out := map[string]any{
					"action":          dec.action,
					"plan_message_id": dec.planMessageID,
					"approve":         dec.approve,
					"status":          status,
				}
				if dec.action == "plan" {
					out["price_changed"] = priceChanged
				}
				if Globals.JSON {
					return Out(out)
				}
				fmt.Printf("Submitted %s (%s): %s\n", dec.action, dec.planMessageID, status)
				return nil
			}

			return waitForChatTurn(cmd.Context(), client, conv, "", dec.planMessageID, waitTimeout, autoApprove, nil)
		},
	}
	c.Flags().StringVar(&action, "action", "plan", "Approval card type: plan, checkpoint, or overage")
	c.Flags().StringVarP(&convID, "conversation", "c", "", "Conversation UUID (required with --wait)")
	c.Flags().StringVar(&requestID, "request-id", "", "Overage request ID (required when --action=overage)")
	c.Flags().IntVar(&additionalCapMC, "additional-cap-mc", 0, "Optional approved overage cap in millicredits")
	c.Flags().StringVar(&note, "note", "", "Optional review note for checkpoint or overage")
	c.Flags().BoolVar(&decline, "decline", false, "Decline the pending approval card instead of approving")
	c.Flags().BoolVarP(&wait, "wait", "w", false, "Wait for execution after submitting approval")
	c.Flags().DurationVar(&waitTimeout, "wait-timeout", 15*time.Minute, "Maximum time to wait")
	c.Flags().BoolVar(&autoApprove, "auto-approve", false, "Automatically approve subsequent cards while waiting")
	return c
}

func newChatCancelCmd() *cobra.Command {
	var (
		turnID string
		planID string
	)
	c := &cobra.Command{
		Use:   "cancel",
		Short: "Cancel an active assistant turn and/or stop a running plan",
		RunE: func(cmd *cobra.Command, _ []string) error {
			tID := strings.TrimSpace(turnID)
			pID := strings.TrimSpace(planID)
			if tID == "" && pID == "" {
				return &ExitError{Code: ExitUsage, Err: fmt.Errorf("at least one of --turn or --plan is required")}
			}
			client, err := MustClient()
			if err != nil {
				return err
			}

			out := map[string]any{}
			if pID != "" {
				resp, err := pipe2.AssistantStopPlan(cmd.Context(), client, pID)
				if err != nil {
					return classifyAPIError(err)
				}
				out["plan_message_id"] = pID
				out["plan_status"] = resp.Assistant_stop_plan.Status
			}
			if tID != "" {
				resp, err := pipe2.AssistantCancelTurn(cmd.Context(), client, tID)
				if err != nil {
					return classifyAPIError(err)
				}
				out["turn_id"] = tID
				out["turn_cancelled"] = resp.Assistant_cancel_turn.Success
			}
			if Globals.JSON {
				return Out(out)
			}
			fmt.Printf("Cancellation submitted.\n")
			return nil
		},
	}
	c.Flags().StringVar(&turnID, "turn", "", "Turn UUID to cancel")
	c.Flags().StringVar(&planID, "plan", "", "Plan message UUID to stop")
	return c
}

func newChatReplCmd() *cobra.Command {
	var (
		convID      string
		styleKitID  string
		waitTimeout time.Duration
	)
	c := &cobra.Command{
		Use:   "repl",
		Short: "Start an interactive assistant session in a terminal",
		RunE: func(cmd *cobra.Command, _ []string) error {
			if !isChatInteractive() {
				return &ExitError{
					Code: ExitUsage,
					Err:  fmt.Errorf("chat repl requires an interactive terminal (use `pipe2 chat send --wait` in scripts)"),
				}
			}
			client, err := MustClient()
			if err != nil {
				return err
			}

			var stylePtr *string
			if strings.TrimSpace(styleKitID) != "" {
				s := strings.TrimSpace(styleKitID)
				stylePtr = &s
			}
			currentConv := strings.TrimSpace(convID)
			lastTurnID := ""
			lastPlanID := ""

			fmt.Fprintln(os.Stderr, "Pipe2 Video Assistant REPL (/quit to exit, /cancel to stop turn).")
			scanner := bufio.NewScanner(os.Stdin)
			for {
				fmt.Fprint(os.Stderr, "\n> ")
				if !scanner.Scan() {
					return nil
				}
				line := strings.TrimSpace(scanner.Text())
				if line == "" {
					continue
				}
				switch strings.ToLower(line) {
				case "/quit", "/exit":
					return nil
				case "/cancel":
					if lastPlanID != "" {
						_, _ = pipe2.AssistantStopPlan(cmd.Context(), client, lastPlanID)
					}
					if lastTurnID != "" {
						_, _ = pipe2.AssistantCancelTurn(cmd.Context(), client, lastTurnID)
					}
					fmt.Fprintln(os.Stderr, "Cancelled active work.")
					continue
				}

				var convPtr *string
				if currentConv != "" {
					cCopy := currentConv
					convPtr = &cCopy
				}
				idemKey, err := newChatUUIDv4()
				if err != nil {
					return &ExitError{Code: ExitGeneric, Err: err}
				}
				sendResp, err := pipe2.AssistantSendMessage(cmd.Context(), client, convPtr, line, nil, stylePtr, nil, idemKey, nil, nil)
				if err != nil {
					fmt.Fprintf(os.Stderr, "Error: %v\n", err)
					continue
				}
				currentConv = sendResp.Assistant_send_message.Conversation_id
				lastTurnID = sendResp.Assistant_send_message.Turn_id
				if err := waitForChatTurn(cmd.Context(), client, currentConv, lastTurnID, "", waitTimeout, false, &lastPlanID); err != nil {
					var exitErr *ExitError
					if errors.As(err, &exitErr) && exitErr.Code == ExitApprovalRequired {
						continue
					}
					fmt.Fprintf(os.Stderr, "Turn ended: %v\n", err)
				}
			}
		},
	}
	c.Flags().StringVarP(&convID, "conversation", "c", "", "Resume an existing conversation UUID")
	c.Flags().StringVar(&styleKitID, "style-kit", "", "Optional Style Kit UUID")
	c.Flags().DurationVar(&waitTimeout, "wait-timeout", 15*time.Minute, "Maximum time to wait per turn")
	return c
}

func waitForChatTurn(
	ctx context.Context,
	client graphql.Client,
	convID string,
	turnID string,
	activePlanID string,
	timeout time.Duration,
	autoApprove bool,
	outPlanID *string,
) error {
	if timeout <= 0 {
		timeout = 15 * time.Minute
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	answered := make(map[string]bool)
	var stdinReader *bufio.Reader

	for {
		var turnStatus string
		var latestTurn *chatTurnView
		if turnResp, err := pipe2.GetLatestTurn(waitCtx, client, convID); err == nil && turnResp != nil && len(turnResp.Turns) > 0 {
			latestTurn = mapCLIChatTurn(turnResp.Turns[0])
			if turnID == "" || latestTurn.ID == turnID {
				turnID = latestTurn.ID
				turnStatus = strings.ToLower(strings.TrimSpace(latestTurn.Status))
			}
		}

		msgResp, err := pipe2.GetMessages(waitCtx, client, convID, nil, 50)
		if err != nil {
			if waitCtx.Err() != nil {
				return &ExitError{Code: ExitGeneric, Err: fmt.Errorf("timed out waiting for conversation %s", convID)}
			}
			return classifyAPIError(err)
		}
		msgs := mapCLIChatMessages(msgResp.Messages)

		if pending := findChatPendingApproval(msgs, turnID, activePlanID, answered); pending != nil {
			if outPlanID != nil && pending.approval.PlanMessageID != "" {
				*outPlanID = pending.approval.PlanMessageID
			}
			if autoApprove || isChatInteractive() {
				approve := true
				note := ""
				if !autoApprove {
					if stdinReader == nil {
						stdinReader = bufio.NewReader(os.Stdin)
					}
					promptPendingApprovalHuman(pending.approval)
					fmt.Fprint(os.Stderr, "Approve? [y/N]: ")
					ans, _ := stdinReader.ReadString('\n')
					ans = strings.ToLower(strings.TrimSpace(ans))
					approve = ans == "y" || ans == "yes"
				} else {
					Status("Auto-approving %s (%s)...", pending.approval.Action, pending.approval.PlanMessageID)
				}

				dec := chatApprovalDecision{
					action:          pending.approval.Action,
					planMessageID:   pending.approval.PlanMessageID,
					approve:         approve,
					requestID:       pending.approval.RequestID,
					additionalCapMC: int(pending.approval.AdditionalMC),
					note:            note,
				}
				_, priceChanged, aerr := applyChatApproval(waitCtx, client, dec)
				if aerr != nil {
					return classifyAPIError(aerr)
				}
				if priceChanged {
					pCopy := pending.approval
					out := chatStateOutput{
						Status:          "approval_required",
						ConversationID:  convID,
						TurnID:          turnID,
						PlanMessageID:   pCopy.PlanMessageID,
						Reply:           "Plan price changed before starting. Review the updated quote and re-approve.",
						PendingApproval: &pCopy,
						NextCommand:     buildApproveCommand(convID, pCopy),
						Messages:        msgs,
						LatestTurn:      latestTurn,
					}
					if Globals.JSON {
						if oerr := Out(out); oerr != nil {
							return oerr
						}
					} else {
						_ = printChatStateHuman(out)
					}
					return &ExitError{
						Code: ExitApprovalRequired,
						Err:  fmt.Errorf("price changed for plan %s; review and re-approve", pCopy.PlanMessageID),
					}
				}
				answered[pending.cardKey] = true
				if pending.approval.PlanMessageID != "" {
					activePlanID = pending.approval.PlanMessageID
				}
				if !approve && pending.approval.Action == "plan" {
					out := chatStateOutput{
						Status:         "declined",
						ConversationID: convID,
						TurnID:         turnID,
						PlanMessageID:  activePlanID,
						Reply:          fmt.Sprintf("Declined %s.", dec.action),
						Messages:       msgs,
						LatestTurn:     latestTurn,
					}
					if Globals.JSON {
						if oerr := Out(out); oerr != nil {
							return oerr
						}
					} else {
						_ = printChatStateHuman(out)
					}
					return nil
				}
				continue
			}

			var projects []chatProjectView
			if projResp, perr := pipe2.GetConversationProjects(waitCtx, client, convID); perr == nil && projResp != nil {
				projects = mapCLIChatProjects(projResp.Projects)
			}
			pCopy := pending.approval
			out := chatStateOutput{
				Status:          "approval_required",
				ConversationID:  convID,
				TurnID:          turnID,
				PlanMessageID:   pCopy.PlanMessageID,
				Reply:           pCopy.Summary,
				PendingApproval: &pCopy,
				NextCommand:     buildApproveCommand(convID, pCopy),
				Messages:        msgs,
				Projects:        projects,
				LatestTurn:      latestTurn,
			}
			if Globals.JSON {
				if oerr := Out(out); oerr != nil {
					return oerr
				}
			} else {
				_ = printChatStateHuman(out)
			}
			return &ExitError{
				Code: ExitApprovalRequired,
				Err:  fmt.Errorf("approval required (%s %s)", pCopy.Action, pCopy.PlanMessageID),
			}
		}

		planStatus := findChatPlanStatus(msgs, activePlanID, turnID)
		planTerminal := isTerminalChatPlanStatus(planStatus)
		turnTerminal := turnStatus == "completed" || turnStatus == "failed" || turnStatus == "cancelled" || turnStatus == "canceled"
		planStillRunning := planStatus == "running" || planStatus == "pending"

		if (planTerminal || turnTerminal) && !planStillRunning {
			var projects []chatProjectView
			if projResp, perr := pipe2.GetConversationProjects(waitCtx, client, convID); perr == nil && projResp != nil {
				projects = mapCLIChatProjects(projResp.Projects)
			}
			finalStatus := normalizeChatFinalStatus(planStatus)
			if finalStatus == "" {
				finalStatus = normalizeChatFinalStatus(turnStatus)
			}
			out := chatStateOutput{
				Status:         finalStatus,
				ConversationID: convID,
				TurnID:         turnID,
				PlanMessageID:  activePlanID,
				Reply:          latestCLIAssistantReply(msgs, turnID),
				Messages:       msgs,
				Projects:       projects,
				LatestTurn:     latestTurn,
			}
			if Globals.JSON {
				if oerr := Out(out); oerr != nil {
					return oerr
				}
			} else {
				_ = printChatStateHuman(out)
			}
			if finalStatus == "failed" || finalStatus == "cancelled" || finalStatus == "stopped" {
				return &ExitError{Code: ExitGeneric, Err: fmt.Errorf("chat turn ended with status %s", finalStatus)}
			}
			return nil
		}

		select {
		case <-waitCtx.Done():
			return &ExitError{Code: ExitGeneric, Err: fmt.Errorf("timed out waiting for conversation %s", convID)}
		case <-time.After(chatPollInterval):
		}
	}
}

func applyChatApproval(ctx context.Context, client graphql.Client, dec chatApprovalDecision) (string, bool, error) {
	switch dec.action {
	case "plan":
		idemKey, err := newChatUUIDv4()
		if err != nil {
			return "", false, fmt.Errorf("generate idempotency key: %w", err)
		}
		resp, err := pipe2.AssistantAnswerPlan(ctx, client, dec.planMessageID, dec.approve, idemKey)
		if err != nil {
			return "", false, err
		}
		return resp.Assistant_answer_plan.Status, resp.Assistant_answer_plan.Price_changed, nil
	case "checkpoint":
		var notePtr *string
		if dec.note != "" {
			n := dec.note
			notePtr = &n
		}
		resp, err := pipe2.AssistantEditCheckpoint(ctx, client, dec.planMessageID, dec.approve, notePtr, nil)
		if err != nil {
			return "", false, err
		}
		return resp.Assistant_edit_checkpoint.Status, false, nil
	case "overage":
		var capPtr *int
		if dec.additionalCapMC > 0 {
			c := dec.additionalCapMC
			capPtr = &c
		}
		var notePtr *string
		if dec.note != "" {
			n := dec.note
			notePtr = &n
		}
		resp, err := pipe2.AssistantEditOverage(ctx, client, dec.planMessageID, dec.requestID, dec.approve, capPtr, notePtr)
		if err != nil {
			return "", false, err
		}
		return resp.Assistant_edit_overage.Status, false, nil
	default:
		return "", false, fmt.Errorf("unsupported approval action %q", dec.action)
	}
}

func mapCLIChatMessages(rows []pipe2.GetMessagesMessages) []chatMessageView {
	out := make([]chatMessageView, 0, len(rows))
	for _, m := range rows {
		out = append(out, chatMessageView{
			ID:        m.Id,
			Seq:       m.Seq,
			Role:      m.Role,
			Kind:      m.Kind,
			Status:    m.Status,
			Text:      m.Text,
			TurnID:    m.Turn_id,
			Parts:     m.Parts,
			CreatedAt: m.Created_at,
		})
	}
	return out
}

func mapCLIChatProjects(rows []pipe2.GetConversationProjectsProjects) []chatProjectView {
	out := make([]chatProjectView, 0, len(rows))
	for _, p := range rows {
		out = append(out, chatProjectView{
			ID:        p.Id,
			SizeBytes: p.Size_bytes,
			UpdatedAt: p.Updated_at,
			View:      p.View,
		})
	}
	return out
}

func mapCLIChatTurn(t pipe2.GetLatestTurnTurns) *chatTurnView {
	return &chatTurnView{
		ID:         t.Id,
		Status:     t.Status,
		StopReason: t.Stop_reason,
		Error:      t.Error,
		ChargedMC:  t.Charged_mc,
		CreatedAt:  t.Created_at,
	}
}

func parseChatFirstPartMap(raw json.RawMessage) map[string]any {
	if len(raw) == 0 {
		return nil
	}
	var parts []map[string]any
	if err := json.Unmarshal(raw, &parts); err == nil && len(parts) > 0 {
		return parts[0]
	}
	return nil
}

func isChatPendingStatus(s *string) bool {
	if s == nil {
		return true
	}
	v := strings.ToLower(strings.TrimSpace(*s))
	return v == "" || v == "pending"
}

func isTerminalChatPlanStatus(status string) bool {
	switch status {
	case "completed", "done", "partly_done", "same", "failed", "cancelled", "canceled", "stopped", "declined":
		return true
	default:
		return false
	}
}

func normalizeChatFinalStatus(status string) string {
	switch status {
	case "done":
		return "completed"
	case "partly_done":
		return "partial"
	case "canceled":
		return "cancelled"
	default:
		return status
	}
}

func isNewerChatMessage(m chatMessageView, idx int, hasBest bool, bestSeq int64, bestIdx int) bool {
	if !hasBest {
		return true
	}
	if m.Seq != bestSeq {
		return m.Seq > bestSeq
	}
	return idx > bestIdx
}

func findChatPendingApproval(msgs []chatMessageView, turnID, activePlanID string, answered map[string]bool) *chatPendingCard {
	var bestNotice *chatPendingCard
	var bestNoticeSeq int64
	bestNoticeIdx := -1

	for i, m := range msgs {
		if !strings.EqualFold(m.Kind, "notice") || !isChatPendingStatus(m.Status) {
			continue
		}
		key := "notice:" + m.ID
		if answered != nil && answered[key] {
			continue
		}
		part := parseChatFirstPartMap(m.Parts)
		if part == nil {
			continue
		}
		code, _ := part["code"].(string)
		planID, _ := part["plan_message_id"].(string)
		if activePlanID != "" && planID != "" && planID != activePlanID {
			continue
		}
		var card *chatPendingCard
		switch code {
		case "checkpoint_ready":
			previewURL, _ := part["storyboard_url"].(string)
			card = &chatPendingCard{
				cardKey: key,
				approval: chatPendingApproval{
					Action:        "checkpoint",
					PlanMessageID: planID,
					Summary:       strings.TrimSpace(m.Text),
					PreviewURL:    strings.TrimSpace(previewURL),
				},
			}
		case "overage_approval_needed":
			reqID, _ := part["request_id"].(string)
			var addMC int64
			if v, ok := part["additional_mc"].(float64); ok && v > 0 {
				addMC = int64(v)
			}
			summary := strings.TrimSpace(m.Text)
			if summary == "" {
				if reason, ok := part["reason"].(string); ok {
					summary = strings.TrimSpace(reason)
				}
			}
			card = &chatPendingCard{
				cardKey: key,
				approval: chatPendingApproval{
					Action:        "overage",
					PlanMessageID: planID,
					RequestID:     strings.TrimSpace(reqID),
					Summary:       summary,
					AdditionalMC:  addMC,
				},
			}
		}
		if card != nil && isNewerChatMessage(m, i, bestNotice != nil, bestNoticeSeq, bestNoticeIdx) {
			bestNotice = card
			bestNoticeSeq = m.Seq
			bestNoticeIdx = i
		}
	}
	if bestNotice != nil {
		return bestNotice
	}

	var bestPlan *chatPendingCard
	var bestPlanSeq int64
	bestPlanIdx := -1
	for i, m := range msgs {
		if !strings.EqualFold(m.Kind, "plan") || !isChatPendingStatus(m.Status) {
			continue
		}
		if turnID != "" && m.TurnID != nil && *m.TurnID != "" && *m.TurnID != turnID {
			continue
		}
		key := "plan:" + m.ID
		if answered != nil && answered[key] {
			continue
		}
		if isNewerChatMessage(m, i, bestPlan != nil, bestPlanSeq, bestPlanIdx) {
			bestPlan = &chatPendingCard{
				cardKey: key,
				approval: chatPendingApproval{
					Action:        "plan",
					PlanMessageID: m.ID,
					Summary:       strings.TrimSpace(m.Text),
				},
			}
			bestPlanSeq = m.Seq
			bestPlanIdx = i
		}
	}
	return bestPlan
}

func findChatPlanStatus(msgs []chatMessageView, planID, turnID string) string {
	found := false
	var bestSeq int64
	bestIdx := -1
	bestStatus := ""
	for i, m := range msgs {
		if !strings.EqualFold(m.Kind, "plan") {
			continue
		}
		matched := (planID != "" && m.ID == planID) || (planID == "" && turnID != "" && m.TurnID != nil && *m.TurnID == turnID)
		if !matched {
			continue
		}
		if isNewerChatMessage(m, i, found, bestSeq, bestIdx) {
			found = true
			bestSeq = m.Seq
			bestIdx = i
			if m.Status == nil {
				bestStatus = "pending"
			} else {
				bestStatus = strings.ToLower(strings.TrimSpace(*m.Status))
			}
		}
	}
	return bestStatus
}

func latestCLIAssistantReply(msgs []chatMessageView, turnID string) string {
	found := false
	var bestSeq int64
	bestIdx := -1
	bestText := ""
	for i, m := range msgs {
		if !strings.EqualFold(m.Role, "assistant") || strings.TrimSpace(m.Text) == "" {
			continue
		}
		if turnID != "" && m.TurnID != nil && *m.TurnID != "" && *m.TurnID != turnID {
			continue
		}
		if isNewerChatMessage(m, i, found, bestSeq, bestIdx) {
			found = true
			bestSeq = m.Seq
			bestIdx = i
			bestText = strings.TrimSpace(m.Text)
		}
	}
	if found {
		return bestText
	}
	for i, m := range msgs {
		if !strings.EqualFold(m.Role, "assistant") || strings.TrimSpace(m.Text) == "" {
			continue
		}
		if isNewerChatMessage(m, i, found, bestSeq, bestIdx) {
			found = true
			bestSeq = m.Seq
			bestIdx = i
			bestText = strings.TrimSpace(m.Text)
		}
	}
	return bestText
}

func buildApproveCommand(convID string, p chatPendingApproval) string {
	var b strings.Builder
	fmt.Fprintf(&b, "pipe2 chat approve %s --action %s", p.PlanMessageID, p.Action)
	if p.RequestID != "" {
		fmt.Fprintf(&b, " --request-id %s", p.RequestID)
	}
	if convID != "" {
		fmt.Fprintf(&b, " --conversation %s", convID)
	}
	b.WriteString(" --wait")
	return b.String()
}

func promptPendingApprovalHuman(p chatPendingApproval) {
	switch p.Action {
	case "checkpoint":
		fmt.Fprintln(os.Stderr, "\n[Checkpoint review required]")
	case "overage":
		fmt.Fprintf(os.Stderr, "\n[Overage authorization required (+%s credits)]\n", creditsMC(int(p.AdditionalMC)))
	default:
		fmt.Fprintln(os.Stderr, "\n[Edit plan approval required]")
	}
	if p.Summary != "" {
		fmt.Fprintln(os.Stderr, p.Summary)
	}
	if p.PreviewURL != "" {
		fmt.Fprintf(os.Stderr, "Preview: %s\n", p.PreviewURL)
	}
}

func printChatStateHuman(out chatStateOutput) error {
	fmt.Printf("Conversation: %s\n", out.ConversationID)
	if out.Status != "" {
		fmt.Printf("Status:       %s\n", out.Status)
	}
	if out.LatestTurn != nil && out.LatestTurn.ChargedMC > 0 {
		fmt.Printf("Charged:      %s credits\n", creditsMC(int(out.LatestTurn.ChargedMC)))
	}
	if out.Reply != "" {
		fmt.Printf("\n%s\n", out.Reply)
	}
	if out.PendingApproval != nil {
		fmt.Printf("\nPending %s (%s)\n", out.PendingApproval.Action, out.PendingApproval.PlanMessageID)
		if out.NextCommand != "" {
			fmt.Printf("Next: %s\n", out.NextCommand)
		}
	}
	return nil
}

func newChatUUIDv4() (string, error) {
	var b [16]byte
	if _, err := io.ReadFull(rand.Reader, b[:]); err != nil {
		return "", err
	}
	b[6] = (b[6] & 0x0f) | 0x40
	b[8] = (b[8] & 0x3f) | 0x80
	return fmt.Sprintf("%08x-%04x-%04x-%04x-%012x", b[0:4], b[4:6], b[6:8], b[8:10], b[10:16]), nil
}
