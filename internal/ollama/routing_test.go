package ollama

import (
	"encoding/json"
	"strings"
	"testing"

	contracts "github.com/vviveksharma/shardrelay/internal/models"
)

const (
	testChatModel = "llama3.1:8b"
	testFastModel = "qwen2.5:3b-instruct"
)

func newRoutingClient() *Client {
	return New("http://localhost:11434", testChatModel, testFastModel, "nomic-embed-text:latest", "30m", 240, 90, 1, nil, nil)
}

func TestChooseModel_Routing(t *testing.T) {
	c := newRoutingClient()
	strongChunk := []contracts.Citation{{DocID: "d1", ChunkIndex: 0, Similarity: 0.82}}

	tests := []struct {
		name     string
		question string
		chunks   []contracts.Citation
		want     string
	}{
		{"short lookup", "What is the GIA?", strongChunk, testFastModel},
		{"trimmed lookup", "  What is the GIA?  ", strongChunk, testFastModel},
		{"complex cue", "Explain why the five pillars matter", nil, testChatModel},
		{"comparison cue", "Compare the two retention policies", nil, testChatModel},
		{"design cue", "How should I design the pipeline", nil, testChatModel},
		{"multi-part question", "What is the GIA? Why does it matter?", nil, testChatModel},
		{"long question", "What is the GIA and how does it interact with each of the other components in this system today", nil, testChatModel},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, reason := c.chooseModel(routingInput{question: tt.question, chunks: tt.chunks})
			if got != tt.want {
				t.Fatalf("chooseModel(%q) = %q (%s), want %q", tt.question, got, reason, tt.want)
			}
		})
	}
}

func TestChooseModel_RoutingDisabled(t *testing.T) {
	c := New("http://localhost:11434", testChatModel, "", "nomic-embed-text:latest", "30m", 240, 90, 1, nil, nil)
	if got, _ := c.chooseModel(routingInput{question: "What is the GIA?"}); got != testChatModel {
		t.Fatalf("routing disabled: got %q, want %q", got, testChatModel)
	}
}

func TestNumPredictForAndGenerationBudget(t *testing.T) {
	c := newRoutingClient()

	if got := c.numPredictFor(testFastModel); got != 90 {
		t.Fatalf("fast numPredict = %d, want 90", got)
	}
	if got := c.numPredictFor(testChatModel); got != 240 {
		t.Fatalf("chat numPredict = %d, want 240", got)
	}

	if got := c.generationBudget(testFastModel, "sys", "user"); got != 90 {
		t.Fatalf("fast budget = %d, want 90", got)
	}
	if got := c.generationBudget(testChatModel, "sys", "user"); got != 240 {
		t.Fatalf("chat budget = %d, want 240", got)
	}

	// A prompt that leaves less room than the tier budget must clamp num_predict.
	hugePrompt := strings.Repeat("a", 13600)
	got := c.generationBudget(testChatModel, "sys", hugePrompt)
	if got <= 0 || got >= 240 {
		t.Fatalf("expected clamped budget in (0, 240), got %d", got)
	}
	wantRemaining := ContextWindow - estimatePromptTokens("sys", hugePrompt) - 16
	if got != wantRemaining {
		t.Fatalf("clamped budget = %d, want %d", got, wantRemaining)
	}
}

func TestChatPayloadSerialization(t *testing.T) {
	c := newRoutingClient()

	// Default main model: stream, keep_alive set, think omitted, num_thread omitted.
	payload := c.chatPayload(testChatModel, 240, "sys", "user", true)
	if !payload.Stream || payload.KeepAlive != "30m" {
		t.Fatalf("unexpected stream/keep_alive: stream=%v keep_alive=%q", payload.Stream, payload.KeepAlive)
	}
	if payload.Think != nil {
		t.Fatalf("expected think omitted for %s", testChatModel)
	}
	if _, ok := payload.Options["num_thread"]; ok {
		t.Fatal("expected num_thread omitted when NumThread is 0")
	}
	raw, err := json.Marshal(payload)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(raw, &decoded); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if _, ok := decoded["think"]; ok {
		t.Fatal("expected think key omitted from JSON")
	}
	opts := decoded["options"].(map[string]any)
	if _, ok := opts["num_thread"]; ok {
		t.Fatal("expected num_thread key omitted from JSON options")
	}

	// Qwen 3/3.5: think=false by default, num_thread included when overridden.
	c.NumThread = 4
	thinking := c.chatPayload("qwen3.5:4b", 90, "sys", "user", false)
	if thinking.Think == nil || *thinking.Think {
		t.Fatalf("expected think=false for qwen3.5, got %v", thinking.Think)
	}
	if got := thinking.Options["num_thread"]; got != 4 {
		t.Fatalf("num_thread = %v, want 4", got)
	}
	raw, err = json.Marshal(thinking)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	if !strings.Contains(string(raw), `"think":false`) {
		t.Fatalf("expected think:false in payload, got %s", raw)
	}

	// Explicit override wins over auto default.
	yes := true
	c.Think = &yes
	override := c.chatPayload("qwen3.5:4b", 90, "sys", "user", false)
	if override.Think == nil || !*override.Think {
		t.Fatalf("expected think=true from override, got %v", override.Think)
	}
}
