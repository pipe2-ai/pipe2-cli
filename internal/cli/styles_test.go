package cli

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStylesListGetAndHouseStyle(t *testing.T) {
	builtinID := "00000000-0000-4000-8000-000000000101"
	customID := "11111111-1111-4111-8111-111111111111"
	settingsPayload := `[{"memory_enabled":false}]`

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
		case "GetAvailableStyleKits":
			_, _ = w.Write([]byte(`{"data":{"style_kits":[` +
				`{"id":"` + builtinID + `","slug":"editorial-split-screen","name":"Editorial Split-Screen","summary":"Split screen canvas","category":"talking_head","input_mode":"video","style_markdown":"# Secret Markdown","is_builtin":true,"featured":true,"prompt_hint":"split screen","tags":["editorial"],"i18n":{},"sort_order":1,"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-01T00:00:00Z"},` +
				`{"id":"` + customID + `","slug":null,"name":"My Brand Kit","summary":"Custom look","category":"montage","input_mode":"video","style_markdown":"# Custom Look","is_builtin":false,"featured":false,"prompt_hint":"","tags":[],"i18n":{},"sort_order":10,"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-01T00:00:00Z"}` +
				`]}}`))
		case "GetStyleKitById":
			id, _ := req.Variables["id"].(string)
			if id != builtinID {
				_, _ = w.Write([]byte(`{"data":{"style_kits_by_pk":null}}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":{"style_kits_by_pk":{"id":"` + builtinID + `","slug":"editorial-split-screen","name":"Editorial Split-Screen","summary":"Split screen canvas","category":"talking_head","input_mode":"video","style_markdown":"# Full Style Markdown","is_builtin":true,"featured":true,"prompt_hint":"split screen","tags":["editorial"],"i18n":{},"sort_order":1,"created_at":"2026-12-01T00:00:00Z","updated_at":"2026-12-01T00:00:00Z"}}}`))
		case "GetHouseStyle":
			_, _ = w.Write([]byte(`{"data":{"assistant_settings":` + settingsPayload + `,"assistant_memory":[{"id":"mem-1","text":"Keep J-cuts calm","created_at":"2026-12-01T00:00:00Z"}]}}`))
		default:
			_, _ = w.Write([]byte(`{"data":{}}`))
		}
	}))
	defer srv.Close()
	setupCLITestEnv(t, srv.URL)

	// styles list --json omits style_markdown and returns both builtin and custom
	listOut, err := runCLICmd(t, "--json", "styles", "list")
	assertExitCode(t, err, ExitOK)
	if !strings.Contains(listOut, builtinID) || !strings.Contains(listOut, customID) || strings.Contains(listOut, "style_markdown") {
		t.Fatalf("unexpected styles list output: %s", listOut)
	}

	// styles list filters (--builtin + --category)
	filteredOut, err := runCLICmd(t, "--json", "styles", "list", "--builtin", "--category", "talking_head")
	assertExitCode(t, err, ExitOK)
	if !strings.Contains(filteredOut, builtinID) || strings.Contains(filteredOut, customID) {
		t.Fatalf("expected only builtin talking_head style, got: %s", filteredOut)
	}

	// styles get <uuid>
	getUUIDOut, err := runCLICmd(t, "--json", "styles", "get", builtinID)
	assertExitCode(t, err, ExitOK)
	if !strings.Contains(getUUIDOut, "# Full Style Markdown") {
		t.Fatalf("expected full style_markdown in styles get <uuid>: %s", getUUIDOut)
	}

	// styles get <slug>
	getSlugOut, err := runCLICmd(t, "--json", "styles", "get", "editorial-split-screen")
	assertExitCode(t, err, ExitOK)
	if !strings.Contains(getSlugOut, "# Secret Markdown") {
		t.Fatalf("expected style_markdown in styles get <slug>: %s", getSlugOut)
	}

	// styles get missing -> ExitNotFound
	_, errMissing := runCLICmd(t, "--json", "styles", "get", "missing-slug")
	assertExitCode(t, errMissing, ExitNotFound)

	// styles house-style with saved setting false
	hsOut, err := runCLICmd(t, "--json", "styles", "house-style")
	assertExitCode(t, err, ExitOK)
	var hs houseStyleOutputView
	if err := json.Unmarshal([]byte(hsOut), &hs); err != nil {
		t.Fatalf("unmarshal house-style: %v\nout=%s", err, hsOut)
	}
	if hs.MemoryEnabled || len(hs.Rules) != 1 || hs.Rules[0].Text != "Keep J-cuts calm" {
		t.Fatalf("unexpected house-style output: %+v", hs)
	}

	// styles house-style with empty assistant_settings defaults memory_enabled to true
	settingsPayload = `[]`
	hsDefaultOut, err := runCLICmd(t, "--json", "styles", "house-style")
	assertExitCode(t, err, ExitOK)
	var hsDefault houseStyleOutputView
	if err := json.Unmarshal([]byte(hsDefaultOut), &hsDefault); err != nil {
		t.Fatalf("unmarshal default house-style: %v\nout=%s", err, hsDefaultOut)
	}
	if !hsDefault.MemoryEnabled || len(hsDefault.Rules) != 1 {
		t.Fatalf("expected memory_enabled=true default, got %+v", hsDefault)
	}
}
