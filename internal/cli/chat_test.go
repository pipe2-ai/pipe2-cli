package cli

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"
)

func setupCLITestEnv(t *testing.T, apiURL string) {
	t.Helper()
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())
	t.Setenv("PIPE2_API_URL", apiURL)
	t.Setenv("PIPE2_TOKEN", "test-cli-token")

	origGlobals := *Globals
	origPoll := chatPollInterval
	origInteractive := chatInteractiveOverride
	chatPollInterval = 5 * time.Millisecond
	falseVal := false
	chatInteractiveOverride = &falseVal

	t.Cleanup(func() {
		*Globals = origGlobals
		chatPollInterval = origPoll
		chatInteractiveOverride = origInteractive
	})
}

func runCLICmd(t *testing.T, args ...string) (string, error) {
	t.Helper()
	origStdout := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatalf("pipe stdout: %v", err)
	}
	os.Stdout = w

	var buf bytes.Buffer
	done := make(chan struct{})
	go func() {
		_, _ = io.Copy(&buf, r)
		close(done)
	}()

	cmd := NewRootCmd("test")
	cmd.SetArgs(args)
	cmd.SilenceErrors = true
	cmd.SilenceUsage = true
	runErr := cmd.Execute()

	_ = w.Close()
	os.Stdout = origStdout
	<-done
	_ = r.Close()
	return buf.String(), runErr
}

func assertExitCode(t *testing.T, err error, want int) {
	t.Helper()
	if want == ExitOK {
		if err != nil {
			t.Fatalf("expected nil error (exit 0), got %v", err)
		}
		return
	}
	if err == nil {
		t.Fatalf("expected ExitError(%d), got nil", want)
	}
	var exitErr *ExitError
	if !errors.As(err, &exitErr) {
		t.Fatalf("expected *ExitError(%d), got %T: %v", want, err, err)
	}
	if exitErr.Code != want {
		t.Fatalf("exit code = %d, want %d (err=%v)", exitErr.Code, want, err)
	}
}

func TestChatListAndGet(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			OperationName string         `json:"operationName"`
			Variables     map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode req: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.OperationName {
		case "GetConversations":
			_, _ = w.Write([]byte(`{"data":{"conversations":[{"id":"c1","title":"Launch Trailer","last_line":"Done rendering","status":"completed","created_at":"2026-12-01T00:00:00Z"}]}}`))
		case "GetConversation":
			id, _ := req.Variables["id"].(string)
			if id == "missing" {
				_, _ = w.Write([]byte(`{"data":{"conversations_by_pk":null}}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"conversations_by_pk":{"id":"c1","title":"Launch Trailer","created_at":"2026-12-01T00:00:00Z"}}}`))
		case "GetMessages":
			_, _ = w.Write([]byte(`{"data":{"messages":[{"id":"m1","seq":1,"role":"assistant","kind":"text","status":"completed","text":"Edited v1 ready.","turn_id":"t1","created_at":"2026-12-01T00:00:01Z"}]}}`))
		case "GetConversationProjects":
			_, _ = w.Write([]byte(`{"data":{"projects":[{"id":"p1","updated_at":"2026-12-01T00:00:02Z"}]}}`))
		case "GetLatestTurn":
			_, _ = w.Write([]byte(`{"data":{"turns":[{"id":"t1","status":"completed","charged_mc":1500,"created_at":"2026-12-01T00:00:00Z"}]}}`))
		default:
			_, _ = w.Write([]byte(`{"data":{}}`))
		}
	}))
	defer srv.Close()
	setupCLITestEnv(t, srv.URL)

	out, err := runCLICmd(t, "--json", "chat", "list")
	assertExitCode(t, err, ExitOK)
	if !strings.Contains(out, `"Launch Trailer"`) {
		t.Fatalf("unexpected chat list output: %s", out)
	}

	getOut, err := runCLICmd(t, "--json", "chat", "get", "c1")
	assertExitCode(t, err, ExitOK)
	var state chatStateOutput
	if err := json.Unmarshal([]byte(getOut), &state); err != nil {
		t.Fatalf("unmarshal chat get: %v\nout=%s", err, getOut)
	}
	if state.ConversationID != "c1" || state.Reply != "Edited v1 ready." || len(state.Projects) != 1 {
		t.Fatalf("unexpected chat get state: %+v", state)
	}

	_, errMissing := runCLICmd(t, "--json", "chat", "get", "missing")
	assertExitCode(t, errMissing, ExitNotFound)
}

func TestChatSendWaitApprovalPauseAndManualApprove(t *testing.T) {
	var mu sync.Mutex
	planStatus := "pending"
	turnStatus := "running"
	var sendVars map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			OperationName string         `json:"operationName"`
			Variables     map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode req: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch req.OperationName {
		case "AssistantSendMessage":
			sendVars = req.Variables
			planStatus = "pending"
			turnStatus = "running"
			_, _ = w.Write([]byte(`{"data":{"assistant_send_message":{"conversation_id":"conv-pause","message_id":"u1","turn_id":"turn-pause"}}}`))
		case "GetLatestTurn":
			_, _ = w.Write([]byte(`{"data":{"turns":[{"id":"turn-pause","status":"` + turnStatus + `","charged_mc":2000,"created_at":"2026-12-01T00:00:00Z"}]}}`))
		case "GetMessages":
			_, _ = w.Write([]byte(`{"data":{"messages":[{"id":"plan-9","seq":2,"role":"assistant","kind":"plan","status":"` + planStatus + `","text":"Trim pauses (2 credits)","turn_id":"turn-pause","created_at":"2026-12-01T00:00:01Z"}]}}`))
		case "GetConversationProjects":
			_, _ = w.Write([]byte(`{"data":{"projects":[]}}`))
		case "AssistantAnswerPlan":
			planStatus = "completed"
			turnStatus = "completed"
			_, _ = w.Write([]byte(`{"data":{"assistant_answer_plan":{"plan_message_id":"plan-9","status":"completed","price_changed":false}}}`))
		default:
			_, _ = w.Write([]byte(`{"data":{}}`))
		}
	}))
	defer srv.Close()
	setupCLITestEnv(t, srv.URL)

	pauseOut, pauseErr := runCLICmd(t, "--json", "chat", "send", "--wait", "--unattended", "--auto-approve-max-credits", "12.5", "Tighten my video")
	assertExitCode(t, pauseErr, ExitApprovalRequired)
	if sendVars["unattended"] != true {
		t.Fatalf("expected unattended=true forwarded, got %v", sendVars["unattended"])
	}
	if aaVal, _ := sendVars["auto_approve_max_mc"].(float64); aaVal != 12500 {
		t.Fatalf("expected auto_approve_max_mc=12500 forwarded, got %v", sendVars["auto_approve_max_mc"])
	}

	var paused chatStateOutput
	if err := json.Unmarshal([]byte(pauseOut), &paused); err != nil {
		t.Fatalf("unmarshal pause output: %v\nout=%s", err, pauseOut)
	}
	if paused.Status != "approval_required" || paused.PendingApproval == nil || paused.PendingApproval.PlanMessageID != "plan-9" {
		t.Fatalf("unexpected pause payload: %+v", paused)
	}
	if !strings.Contains(paused.NextCommand, "pipe2 chat approve plan-9 --action plan") {
		t.Fatalf("expected next_command hint, got %q", paused.NextCommand)
	}

	doneOut, doneErr := runCLICmd(t, "--json", "chat", "approve", "plan-9", "--conversation", "conv-pause", "--wait")
	assertExitCode(t, doneErr, ExitOK)

	var completed chatStateOutput
	if err := json.Unmarshal([]byte(doneOut), &completed); err != nil {
		t.Fatalf("unmarshal approve output: %v\nout=%s", err, doneOut)
	}
	if completed.Status != "completed" || completed.ConversationID != "conv-pause" {
		t.Fatalf("expected completed state after approve, got %+v", completed)
	}
}

func TestChatSendWaitAutoApproveFullLifecycle(t *testing.T) {
	var mu sync.Mutex
	step := 0
	var approvedOps []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			OperationName string         `json:"operationName"`
			Variables     map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode req: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch req.OperationName {
		case "AssistantSendMessage":
			step = 1
			_, _ = w.Write([]byte(`{"data":{"assistant_send_message":{"conversation_id":"conv-auto","message_id":"u1","turn_id":"t-auto"}}}`))
		case "GetLatestTurn":
			ts := "running"
			if step == 4 {
				ts = "completed"
			}
			_, _ = w.Write([]byte(`{"data":{"turns":[{"id":"t-auto","status":"` + ts + `","charged_mc":3000,"created_at":"2026-12-01T00:00:00Z"}]}}`))
		case "GetMessages":
			switch step {
			case 1:
				_, _ = w.Write([]byte(`{"data":{"messages":[{"id":"pm1","seq":2,"role":"assistant","kind":"plan","status":"pending","text":"Edit plan (3 credits)","turn_id":"t-auto","created_at":"2026-12-01T00:00:01Z"}]}}`))
			case 2:
				_, _ = w.Write([]byte(`{"data":{"messages":[{"id":"pm1","seq":2,"role":"assistant","kind":"plan","status":"running","text":"Edit plan (3 credits)","turn_id":"t-auto","created_at":"2026-12-01T00:00:01Z"},{"id":"nc1","seq":3,"role":"assistant","kind":"notice","status":"pending","parts":[{"code":"checkpoint_ready","plan_message_id":"pm1","storyboard_url":"https://example.com/sb.jpg"}],"text":"Storyboard ready","turn_id":"t-auto","created_at":"2026-12-01T00:00:02Z"}]}}`))
			case 3:
				_, _ = w.Write([]byte(`{"data":{"messages":[{"id":"pm1","seq":2,"role":"assistant","kind":"plan","status":"running","text":"Edit plan (3 credits)","turn_id":"t-auto","created_at":"2026-12-01T00:00:01Z"},{"id":"nc1","seq":3,"role":"assistant","kind":"notice","status":"completed","parts":[{"code":"checkpoint_ready","plan_message_id":"pm1"}],"text":"Storyboard ready","turn_id":"t-auto","created_at":"2026-12-01T00:00:02Z"},{"id":"no1","seq":4,"role":"assistant","kind":"notice","status":"pending","parts":[{"code":"overage_approval_needed","plan_message_id":"pm1","request_id":"ov-7","additional_mc":1000}],"text":"Extra B-roll render","turn_id":"t-auto","created_at":"2026-12-01T00:00:03Z"}]}}`))
			default:
				_, _ = w.Write([]byte(`{"data":{"messages":[{"id":"pm1","seq":2,"role":"assistant","kind":"plan","status":"completed","text":"Edit plan (3 credits)","turn_id":"t-auto","created_at":"2026-12-01T00:00:01Z"},{"id":"mfinal","seq":5,"role":"assistant","kind":"text","status":"completed","text":"All edits rendered cleanly.","turn_id":"t-auto","created_at":"2026-12-01T00:00:04Z"}]}}`))
			}
		case "GetConversationProjects":
			_, _ = w.Write([]byte(`{"data":{"projects":[{"id":"proj-auto","updated_at":"2026-12-01T00:00:05Z"}]}}`))
		case "AssistantAnswerPlan":
			approvedOps = append(approvedOps, "plan")
			step = 2
			_, _ = w.Write([]byte(`{"data":{"assistant_answer_plan":{"plan_message_id":"pm1","status":"running","price_changed":false}}}`))
		case "AssistantEditCheckpoint":
			approvedOps = append(approvedOps, "checkpoint")
			step = 3
			_, _ = w.Write([]byte(`{"data":{"assistant_edit_checkpoint":{"plan_message_id":"pm1","status":"resumed"}}}`))
		case "AssistantEditOverage":
			approvedOps = append(approvedOps, "overage")
			step = 4
			_, _ = w.Write([]byte(`{"data":{"assistant_edit_overage":{"plan_message_id":"pm1","status":"approved"}}}`))
		default:
			_, _ = w.Write([]byte(`{"data":{}}`))
		}
	}))
	defer srv.Close()
	setupCLITestEnv(t, srv.URL)

	out, err := runCLICmd(t, "--json", "chat", "send", "--wait", "--auto-approve", "Make a highlight reel")
	assertExitCode(t, err, ExitOK)

	var res chatStateOutput
	if err := json.Unmarshal([]byte(out), &res); err != nil {
		t.Fatalf("unmarshal auto-approve out: %v\nout=%s", err, out)
	}
	if res.Status != "completed" || res.Reply != "All edits rendered cleanly." {
		t.Fatalf("unexpected final auto-approve output: %+v", res)
	}
	if len(approvedOps) != 3 || approvedOps[0] != "plan" || approvedOps[1] != "checkpoint" || approvedOps[2] != "overage" {
		t.Fatalf("expected [plan checkpoint overage], got %v", approvedOps)
	}
}

func TestChatValidationCancelAndNonTTYRepl(t *testing.T) {
	var cancelledTurn, stoppedPlan string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			OperationName string         `json:"operationName"`
			Variables     map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Fatalf("decode req: %v", err)
		}
		w.Header().Set("Content-Type", "application/json")
		switch req.OperationName {
		case "AssistantStopPlan":
			stoppedPlan, _ = req.Variables["plan_message_id"].(string)
			_, _ = w.Write([]byte(`{"data":{"assistant_stop_plan":{"plan_message_id":"` + stoppedPlan + `","status":"cancelled"}}}`))
		case "AssistantCancelTurn":
			cancelledTurn, _ = req.Variables["turn_id"].(string)
			_, _ = w.Write([]byte(`{"data":{"assistant_cancel_turn":{"success":true}}}`))
		default:
			_, _ = w.Write([]byte(`{"data":{}}`))
		}
	}))
	defer srv.Close()
	setupCLITestEnv(t, srv.URL)

	// overage without --request-id -> ExitUsage
	_, err := runCLICmd(t, "chat", "approve", "pm1", "--action", "overage")
	assertExitCode(t, err, ExitUsage)

	// approve --wait without --conversation -> ExitUsage
	_, err = runCLICmd(t, "chat", "approve", "pm1", "--wait")
	assertExitCode(t, err, ExitUsage)

	// cancel without flags -> ExitUsage
	_, err = runCLICmd(t, "chat", "cancel")
	assertExitCode(t, err, ExitUsage)

	// cancel with --turn and --plan -> ExitOK
	out, err := runCLICmd(t, "--json", "chat", "cancel", "--turn", "t-9", "--plan", "pm-9")
	assertExitCode(t, err, ExitOK)
	if cancelledTurn != "t-9" || stoppedPlan != "pm-9" || !strings.Contains(out, `"turn_cancelled": true`) {
		t.Fatalf("unexpected cancel state: turn=%q plan=%q out=%s", cancelledTurn, stoppedPlan, out)
	}

	// non-TTY repl -> ExitUsage
	_, err = runCLICmd(t, "chat", "repl")
	assertExitCode(t, err, ExitUsage)
}

func TestChatDescOrderingTerminalStatusesAndPriceChanged(t *testing.T) {
	// 1. seq DESC ordering (real Hasura order) picks newest reply, plan status, and pending approval.
	descMsgs := []chatMessageView{
		{ID: "m5", Seq: 5, Role: "assistant", Kind: "text", Text: "Newest reply", TurnID: strPtr("t1")},
		{ID: "pm1", Seq: 4, Role: "assistant", Kind: "plan", Status: strPtr("done"), Text: "Plan done", TurnID: strPtr("t1")},
		{ID: "m2", Seq: 2, Role: "assistant", Kind: "text", Text: "Older reply", TurnID: strPtr("t1")},
		{ID: "pm0", Seq: 1, Role: "assistant", Kind: "plan", Status: strPtr("pending"), Text: "Stale plan", TurnID: strPtr("t1")},
	}
	if got := latestCLIAssistantReply(descMsgs, "t1"); got != "Newest reply" {
		t.Fatalf("latestCLIAssistantReply(DESC) = %q, want Newest reply", got)
	}
	if got := findChatPlanStatus(descMsgs, "", "t1"); got != "done" {
		t.Fatalf("findChatPlanStatus(DESC) = %q, want done", got)
	}
	if pending := findChatPendingApproval(descMsgs, "t1", "", nil); pending == nil || pending.approval.PlanMessageID != "pm0" {
		t.Fatalf("expected pending pm0 when only pm0 is pending, got %+v", pending)
	}

	// Newer pending plan wins over older pending plan in DESC order.
	twoPending := []chatMessageView{
		{ID: "pm-new", Seq: 10, Role: "assistant", Kind: "plan", Status: strPtr("pending"), Text: "New plan", TurnID: strPtr("t1")},
		{ID: "pm-old", Seq: 3, Role: "assistant", Kind: "plan", Status: strPtr("pending"), Text: "Old plan", TurnID: strPtr("t1")},
	}
	if pending := findChatPendingApproval(twoPending, "t1", "", nil); pending == nil || pending.approval.PlanMessageID != "pm-new" {
		t.Fatalf("expected newest pending pm-new in DESC order, got %+v", pending)
	}

	// 2. Terminal plan statuses done/partly_done/same/stopped normalize cleanly in waitForChatTurn.
	for _, tc := range []struct {
		planStatus string
		wantStatus string
		wantExit   int
	}{
		{planStatus: "done", wantStatus: "completed", wantExit: ExitOK},
		{planStatus: "partly_done", wantStatus: "partial", wantExit: ExitOK},
		{planStatus: "same", wantStatus: "same", wantExit: ExitOK},
		{planStatus: "stopped", wantStatus: "stopped", wantExit: ExitGeneric},
	} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			var req struct {
				OperationName string `json:"operationName"`
			}
			_ = json.NewDecoder(r.Body).Decode(&req)
			w.Header().Set("Content-Type", "application/json")
			switch req.OperationName {
			case "AssistantSendMessage":
				_, _ = w.Write([]byte(`{"data":{"assistant_send_message":{"conversation_id":"c-term","message_id":"u1","turn_id":"t-term"}}}`))
			case "GetLatestTurn":
				_, _ = w.Write([]byte(`{"data":{"turns":[{"id":"t-term","status":"running","charged_mc":1000,"created_at":"2026-12-01T00:00:00Z"}]}}`))
			case "GetMessages":
				_, _ = w.Write([]byte(`{"data":{"messages":[{"id":"pm-term","seq":2,"role":"assistant","kind":"plan","status":"` + tc.planStatus + `","text":"Done","turn_id":"t-term","created_at":"2026-12-01T00:00:02Z"},{"id":"u1","seq":1,"role":"user","kind":"text","text":"Edit","turn_id":"t-term","created_at":"2026-12-01T00:00:01Z"}]}}`))
			case "GetConversationProjects":
				_, _ = w.Write([]byte(`{"data":{"projects":[]}}`))
			default:
				_, _ = w.Write([]byte(`{"data":{}}`))
			}
		}))
		setupCLITestEnv(t, srv.URL)
		out, err := runCLICmd(t, "--json", "chat", "send", "--wait", "Edit")
		srv.Close()
		assertExitCode(t, err, tc.wantExit)
		var state chatStateOutput
		if uerr := json.Unmarshal([]byte(out), &state); uerr != nil {
			t.Fatalf("status=%s unmarshal err=%v out=%s", tc.planStatus, uerr, out)
		}
		if state.Status != tc.wantStatus {
			t.Fatalf("planStatus=%s got status=%q, want %q", tc.planStatus, state.Status, tc.wantStatus)
		}
	}

	// 3. price_changed=true returns ExitApprovalRequired instead of looping.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			OperationName string `json:"operationName"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		w.Header().Set("Content-Type", "application/json")
		switch req.OperationName {
		case "AssistantSendMessage":
			_, _ = w.Write([]byte(`{"data":{"assistant_send_message":{"conversation_id":"c-pc","message_id":"u1","turn_id":"t-pc"}}}`))
		case "GetLatestTurn":
			_, _ = w.Write([]byte(`{"data":{"turns":[{"id":"t-pc","status":"running","charged_mc":0,"created_at":"2026-12-01T00:00:00Z"}]}}`))
		case "GetMessages":
			_, _ = w.Write([]byte(`{"data":{"messages":[{"id":"pm-pc","seq":2,"role":"assistant","kind":"plan","status":"pending","text":"Edit plan","turn_id":"t-pc","created_at":"2026-12-01T00:00:01Z"}]}}`))
		case "AssistantAnswerPlan":
			_, _ = w.Write([]byte(`{"data":{"assistant_answer_plan":{"plan_message_id":"pm-pc","status":"pending","price_changed":true}}}`))
		default:
			_, _ = w.Write([]byte(`{"data":{}}`))
		}
	}))
	defer srv.Close()
	setupCLITestEnv(t, srv.URL)

	autoOut, autoErr := runCLICmd(t, "--json", "chat", "send", "--wait", "--auto-approve", "Edit")
	assertExitCode(t, autoErr, ExitApprovalRequired)
	if !strings.Contains(autoOut, `"approval_required"`) {
		t.Fatalf("expected approval_required JSON on price_changed, got %s", autoOut)
	}

	appOut, appErr := runCLICmd(t, "--json", "chat", "approve", "pm-pc", "--conversation", "c-pc", "--wait")
	assertExitCode(t, appErr, ExitApprovalRequired)
	if !strings.Contains(appOut, `"price_changed": true`) {
		t.Fatalf("expected price_changed JSON on chat approve --wait, got %s", appOut)
	}
}

func strPtr(s string) *string { return &s }
