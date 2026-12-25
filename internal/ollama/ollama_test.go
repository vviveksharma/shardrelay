package ollama

import (
	"testing"

	contracts "github.com/vviveksharma/shardrelay/internal/models"
)

func TestChooseModel_MultiSignalRouting(t *testing.T) {
	c := newRoutingClient()

	tests := []struct {
		name     string
		in       routingInput
		want     string
		wantCode string
	}{
		{
			name: "single high similarity chunk factual question",
			in: routingInput{
				question:     "What is the GIA?",
				questionType: "factual",
				chunks: []contracts.Citation{
					{DocID: "doc-a", ChunkIndex: 0, Similarity: 0.82},
					{DocID: "doc-a", ChunkIndex: 1, Similarity: 0.51},
				},
			},
			want:     testFastModel,
			wantCode: "strong_single_chunk",
		},
		{
			name: "two close high similarity chunks",
			in: routingInput{
				question:     "What is the GIA?",
				questionType: "factual",
				chunks: []contracts.Citation{
					{DocID: "doc-a", ChunkIndex: 0, Similarity: 0.74},
					{DocID: "doc-a", ChunkIndex: 1, Similarity: 0.71},
				},
			},
			want:     testChatModel,
			wantCode: "multi_chunk_synthesis",
		},
		{
			name: "borderline similarity on short question",
			in: routingInput{
				question:     "What is the GIA?",
				questionType: "factual",
				chunks: []contracts.Citation{
					{DocID: "doc-a", ChunkIndex: 0, Similarity: 0.50},
				},
			},
			want:     testChatModel,
			wantCode: "low_top_similarity",
		},
		{
			name: "explicit multi_hop question type",
			in: routingInput{
				question:     "What is the GIA?",
				questionType: "multi_hop",
				chunks: []contracts.Citation{
					{DocID: "doc-a", ChunkIndex: 0, Similarity: 0.90},
				},
			},
			want:     testChatModel,
			wantCode: "question_type:multi_hop",
		},
		{
			name: "word boundary synthetic does not trigger synth cue",
			in: routingInput{
				question:     "What is a synthetic asset?",
				questionType: "factual",
				chunks: []contracts.Citation{
					{DocID: "doc-a", ChunkIndex: 0, Similarity: 0.85},
				},
			},
			want:     testFastModel,
			wantCode: "strong_single_chunk",
		},
		{
			name: "word boundary compare cue",
			in: routingInput{
				question:     "Compare the two policies",
				questionType: "factual",
				chunks: []contracts.Citation{
					{DocID: "doc-a", ChunkIndex: 0, Similarity: 0.90},
				},
			},
			want:     testChatModel,
			wantCode: "cue:compare",
		},
		{
			name: "multi-word trade-off cue",
			in: routingInput{
				question:     "What is the trade-off here?",
				questionType: "factual",
				chunks: []contracts.Citation{
					{DocID: "doc-a", ChunkIndex: 0, Similarity: 0.90},
				},
			},
			want:     testChatModel,
			wantCode: "cue:trade-off",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, reason := c.chooseModel(tt.in)
			if got != tt.want || reason != tt.wantCode {
				t.Fatalf("chooseModel() = (%q, %q), want (%q, %q)", got, reason, tt.want, tt.wantCode)
			}
		})
	}
}
