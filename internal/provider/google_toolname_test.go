package provider

import (
	"context"
	"encoding/json"
	"testing"

	"github.com/peterwwillis/zop/internal/config"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// googleReqNames is the subset of a generateContent request this test needs:
// the functionCall names in model turns and the functionResponse names in
// user turns.
type googleReqNames struct {
	Contents []struct {
		Role  string `json:"role"`
		Parts []struct {
			FunctionCall *struct {
				Name string `json:"name"`
			} `json:"functionCall"`
			FunctionResponse *struct {
				Name string `json:"name"`
			} `json:"functionResponse"`
		} `json:"parts"`
	} `json:"contents"`
}

// callNames returns the functionCall names of the model turns.
func (g googleReqNames) callNames() []string {
	var names []string
	for _, c := range g.Contents {
		for _, p := range c.Parts {
			if p.FunctionCall != nil {
				names = append(names, p.FunctionCall.Name)
			}
		}
	}
	return names
}

// responseNames returns the functionResponse names of the user turns.
func (g googleReqNames) responseNames() []string {
	var names []string
	for _, c := range g.Contents {
		for _, p := range c.Parts {
			if p.FunctionResponse != nil {
				names = append(names, p.FunctionResponse.Name)
			}
		}
	}
	return names
}

// TestGoogleWire_FunctionResponseUsesToolName is the regression test for
// ding-0992c143: Gemini matches a functionResponse to a functionCall by NAME,
// but the adapter labelled results with the opaque tool-call id. A result for a
// call id that is not the function name (any session recorded by the OpenAI or
// Anthropic adapter) was therefore rejected or mis-associated on the next turn.
func TestGoogleWire_FunctionResponseUsesToolName(t *testing.T) {
	tests := []struct {
		name string
		msgs []Message
		want string
	}{
		{
			name: "exported name beats opaque call id",
			msgs: []Message{
				{Role: "user", Content: "read a file"},
				{Role: "assistant", ToolCalls: []ToolCall{{ID: "call_abc123", Name: "read_file", Arguments: `{"path":"a.txt"}`}}},
				{Role: "tool", ToolID: "call_abc123", ToolName: "read_file", Content: `{"ok":true}`},
			},
			want: "read_file",
		},
		{
			name: "name recovered from the issuing call when ToolName is missing",
			msgs: []Message{
				{Role: "user", Content: "read a file"},
				{Role: "assistant", ToolCalls: []ToolCall{{ID: "call_abc123", Name: "read_file", Arguments: `{"path":"a.txt"}`}}},
				{Role: "tool", ToolID: "call_abc123", Content: `{"ok":true}`},
			},
			want: "read_file",
		},
		{
			name: "gemini native id is already the name",
			msgs: []Message{
				{Role: "user", Content: "read a file"},
				{Role: "assistant", ToolCalls: []ToolCall{{ID: "read_file", Name: "read_file", Arguments: `{}`}}},
				{Role: "tool", ToolID: "read_file", Content: `{"ok":true}`},
			},
			want: "read_file",
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			srv, lastReq := captureServer(t, `{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`)
			defer srv.Close()

			prov, err := newGoogle(config.ProviderConfig{BaseURL: srv.URL})
			require.NoError(t, err)

			_, err = prov.Complete(context.Background(), CompletionRequest{
				Messages: tc.msgs,
				Model:    config.ModelConfig{ModelID: "gemini-2.5-flash"},
			})
			require.NoError(t, err)

			var body googleReqNames
			require.NoError(t, json.Unmarshal(lastReq(), &body))

			// The result must be labelled with a name that the model turn
			// actually declared, otherwise Gemini cannot match them.
			assert.Equal(t, []string{tc.want}, body.responseNames(),
				"functionResponse must carry the function NAME, not the call id; request was %s", lastReq())
			assert.Contains(t, body.callNames(), tc.want,
				"functionResponse name %q has no matching functionCall; request was %s", tc.want, lastReq())
		})
	}
}

// TestGoogleWire_ParallelToolResultsKeepDistinctNames covers the multi-call
// turn: every result must be labelled with the name of the call it answers, in
// order, so Gemini can associate them.
func TestGoogleWire_ParallelToolResultsKeepDistinctNames(t *testing.T) {
	srv, lastReq := captureServer(t, `{"candidates":[{"content":{"parts":[{"text":"ok"}]}}]}`)
	defer srv.Close()

	prov, err := newGoogle(config.ProviderConfig{BaseURL: srv.URL})
	require.NoError(t, err)

	_, err = prov.Complete(context.Background(), CompletionRequest{
		Messages: []Message{
			{Role: "user", Content: "read and write"},
			{Role: "assistant", ToolCalls: []ToolCall{
				{ID: "call_1", Name: "read_file", Arguments: `{}`},
				{ID: "call_2", Name: "write_file", Arguments: `{}`},
			}},
			{Role: "tool", ToolID: "call_1", ToolName: "read_file", Content: `{"a":1}`},
			{Role: "tool", ToolID: "call_2", ToolName: "write_file", Content: `{"b":2}`},
		},
		Model: config.ModelConfig{ModelID: "gemini-2.5-flash"},
	})
	require.NoError(t, err)

	var body googleReqNames
	require.NoError(t, json.Unmarshal(lastReq(), &body))
	assert.Equal(t, []string{"read_file", "write_file"}, body.responseNames(), "request was %s", lastReq())
}
