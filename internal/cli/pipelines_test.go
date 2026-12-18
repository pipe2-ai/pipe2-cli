package cli

import (
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"sync/atomic"
	"testing"
	"time"

	pipe2 "github.com/pipe2-ai/sdk-go"
)

func TestPipelinesGetReturnsSchemas(t *testing.T) {
	input := json.RawMessage(`{"type":"object","properties":{"video":{"type":"string"}},"required":["video"]}`)
	output := json.RawMessage(`{"type":"object","properties":{"video_url":{"type":"string"}},"required":["video_url"]}`)
	for _, test := range []struct {
		name     string
		status   int
		missing  bool
		wantCode int
	}{
		{name: "schemas", status: http.StatusOK},
		{name: "missing", status: http.StatusOK, missing: true, wantCode: ExitNotFound},
		{name: "forbidden", status: http.StatusForbidden, wantCode: ExitForbidden},
	} {
		t.Run(test.name, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				var request struct {
					OperationName string            `json:"operationName"`
					Variables     map[string]string `json:"variables"`
				}
				if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
					t.Error(err)
				}
				if r.Method != http.MethodPost || r.Header.Get("Authorization") != "Bearer fixture-token" || request.OperationName != "GetPipelineBySlug" || request.Variables["slug"] != "fixture-video" {
					t.Error("pipeline inspection did not use the configured SDK connection and selected slug")
				}
				w.Header().Set("Content-Type", "application/json")
				w.WriteHeader(test.status)
				if test.status != http.StatusOK {
					_, _ = w.Write([]byte(`{"errors":[{"message":"forbidden"}]}`))
					return
				}
				pipelines := []pipe2.GetPipelineBySlugPipelines{}
				if !test.missing {
					pipelines = append(pipelines, pipe2.GetPipelineBySlugPipelines{Slug: "fixture-video", Name: "Fixture", Input_schema: input, Output_schema: output})
				}
				_ = json.NewEncoder(w).Encode(map[string]any{"data": pipe2.GetPipelineBySlugResponse{Pipelines: pipelines}})
			}))
			defer server.Close()
			t.Setenv("PIPE2_API_URL", server.URL)
			t.Setenv("PIPE2_TOKEN", "fixture-token")
			t.Setenv("XDG_CONFIG_HOME", t.TempDir())
			data, err := executePipelineGetForTest(t, "fixture-video")
			if calls.Load() != 1 {
				t.Fatalf("requests=%d, want one read-only query", calls.Load())
			}
			if test.wantCode != 0 {
				if err == nil || ExitCodeFor(err) != test.wantCode {
					t.Fatalf("error=%v, want exit %d", err, test.wantCode)
				}
				if len(data) != 0 {
					t.Fatal("failed inspection printed a successful record")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			var got pipe2.GetPipelineBySlugPipelines
			if err := json.Unmarshal(data, &got); err != nil {
				t.Fatal(err)
			}
			var schemas struct {
				Input struct {
					Required []string `json:"required"`
				} `json:"input_schema"`
				Output struct {
					Required []string `json:"required"`
				} `json:"output_schema"`
			}
			if json.Unmarshal(data, &schemas) != nil || got.Slug != "fixture-video" || len(schemas.Input.Required) != 1 || schemas.Input.Required[0] != "video" || len(schemas.Output.Required) != 1 || schemas.Output.Required[0] != "video_url" {
				t.Fatal("pipeline get did not return the selected record with usable input and output schemas")
			}
		})
	}
}

func TestPipelinesGetRequiresOneSlug(t *testing.T) {
	for _, args := range [][]string{nil, {"first", "second"}} {
		_, err := executePipelineGetForTest(t, args...)
		if err == nil || ExitCodeFor(err) != ExitUsage {
			t.Fatalf("args=%v error=%v, want usage error", args, err)
		}
	}
}

func TestPipelinesModelsReturnsAttachedSchemas(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			OperationName string            `json:"operationName"`
			Variables     map[string]string `json:"variables"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
		}
		if request.OperationName != "PipelineModels" || request.Variables["slug"] != "audio-generator" {
			t.Errorf("unexpected pipeline models request: %#v", request)
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{"data": pipe2.PipelineModelsResponse{Pipeline_models: []pipe2.PipelineModelsPipeline_models{
			{
				Model_slug:   "voice-a",
				Input_schema: json.RawMessage(`{"type":"object","properties":{"voice":{"enum":["female"]}}}`),
				Model:        pipe2.PipelineModelsPipeline_modelsModelModels{Slug: "voice-a", Label: "Voice A", Provider: "test"},
			},
		}}})
	}))
	defer server.Close()
	t.Setenv("PIPE2_API_URL", server.URL)
	t.Setenv("PIPE2_TOKEN", "fixture-token")
	t.Setenv("XDG_CONFIG_HOME", t.TempDir())

	data, err := executePipelineModelsForTest(t, "audio-generator")
	if err != nil {
		t.Fatal(err)
	}
	var got []pipe2.PipelineModelsPipeline_models
	if err := json.Unmarshal(data, &got); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Model_slug != "voice-a" || got[0].Model.Slug != "voice-a" || len(got[0].Input_schema) == 0 {
		t.Fatalf("pipeline models = %#v", got)
	}
}

func TestPipelinesModelsRequiresOneSlug(t *testing.T) {
	for _, args := range [][]string{nil, {"first", "second"}} {
		_, err := executePipelineModelsForTest(t, args...)
		if err == nil || ExitCodeFor(err) != ExitUsage {
			t.Fatalf("args=%v error=%v, want usage error", args, err)
		}
	}
}

func executePipelineGetForTest(t *testing.T, args ...string) ([]byte, error) {
	t.Helper()
	previousFlags, previousStdout := Globals, os.Stdout
	Globals = &GlobalFlags{}
	file, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = file
	defer func() { Globals, os.Stdout = previousFlags, previousStdout; _ = file.Close() }()
	root := NewRootCmd("test")
	root.SilenceErrors = true
	root.SetArgs(append([]string{"pipelines", "get", "--json"}, args...))
	runErr := root.Execute()
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	return data, runErr
}

func executePipelineModelsForTest(t *testing.T, args ...string) ([]byte, error) {
	t.Helper()
	previousFlags, previousStdout := Globals, os.Stdout
	Globals = &GlobalFlags{}
	file, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	os.Stdout = file
	defer func() { Globals, os.Stdout = previousFlags, previousStdout; _ = file.Close() }()
	root := NewRootCmd("test")
	root.SilenceErrors = true
	root.SetArgs(append([]string{"pipelines", "models", "--json"}, args...))
	runErr := root.Execute()
	if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	data, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	return data, runErr
}

func TestPipelineRunTakesTheSlugInlineInputAndSecondsTheNaturalWay(t *testing.T) {
	for _, test := range []struct {
		flag string
		args []string
		want string
		fail bool
	}{
		{flag: "transcription", want: "transcription"},
		{args: []string{"transcription"}, want: "transcription"},
		{flag: "transcription", args: []string{"transcription"}, want: "transcription"},
		{flag: "music-generator", args: []string{"transcription"}, fail: true},
		{fail: true},
	} {
		got, err := pipelineSlug(test.flag, test.args)
		if (err != nil) != test.fail || got != test.want {
			t.Errorf("pipelineSlug(%q, %q) = %q, %v", test.flag, test.args, got, err)
		}
	}
	for _, input := range []string{`{"source_asset_id":"a"}`, ` {"source_asset_id":"a"}`} {
		raw, err := readInput(input, "")
		if err != nil || string(raw) != input {
			t.Errorf("readInput(%q) = %q, %v", input, raw, err)
		}
	}
	if _, err := readInput(`{"a":1}`, `{"a":1}`); err == nil {
		t.Error("JSON in both --input and --input-json was accepted")
	}
	for value, want := range map[string]time.Duration{"100": 100 * time.Second, "1.5": 1500 * time.Millisecond, "15m": 15 * time.Minute, "90s": 90 * time.Second} {
		var got seconds
		if err := got.Set(value); err != nil || time.Duration(got) != want {
			t.Errorf("--wait-timeout %s = %v, %v", value, time.Duration(got), err)
		}
	}
	for _, value := range []string{"soon", "-5", "-1m"} {
		var got seconds
		if err := got.Set(value); err == nil {
			t.Errorf("--wait-timeout %s was accepted", value)
		}
	}
}
