package provider

import (
	"encoding/json"
	"reflect"
	"testing"
)

func TestMessageMarshalLowercase(t *testing.T) {
	msg := Message{
		Role:    "assistant",
		Content: "hello",
		ToolCalls: []ToolCall{{
			ID:        "call-1",
			Name:      "run_command",
			Arguments: `{"cmd":"ls"}`,
		}},
		ToolID: "",
	}
	data, err := json.Marshal(msg)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var raw map[string]interface{}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("unmarshal to map: %v", err)
	}
	// Frontend contract: lowercase keys.
	for _, key := range []string{"role", "content"} {
		if _, ok := raw[key]; !ok {
			t.Errorf("marshaled Message missing lowercase key %q: %s", key, data)
		}
	}
	for _, key := range []string{"Role", "Content"} {
		if _, ok := raw[key]; ok {
			t.Errorf("marshaled Message has legacy capitalized key %q: %s", key, data)
		}
	}
}

func TestMessageUnmarshalCurrentFormat(t *testing.T) {
	var msg Message
	err := json.Unmarshal([]byte(`{"role":"user","content":"hi","tool_calls":[{"id":"1","name":"t","arguments":"{}"}],"tool_id":""}`), &msg)
	if err != nil {
		t.Fatalf("unmarshal current format: %v", err)
	}
	if msg.Role != "user" || msg.Content != "hi" {
		t.Errorf("got %+v, want role=user content=hi", msg)
	}
	if len(msg.ToolCalls) != 1 || msg.ToolCalls[0].Name != "t" {
		t.Errorf("got tool calls %+v, want one call named t", msg.ToolCalls)
	}
}

// TestMessageUnmarshalLegacyKeys ensures session files written before the
// JSON tags were added (capitalized keys from Go's default marshalling)
// still load.
func TestMessageUnmarshalLegacyKeys(t *testing.T) {
	var msg Message
	err := json.Unmarshal([]byte(`{"Role":"assistant","Content":"legacy","ToolCalls":[{"ID":"9","Name":"legacy_tool","Arguments":"{\"a\":1}"}],"ToolID":"tid"}`), &msg)
	if err != nil {
		t.Fatalf("unmarshal legacy format: %v", err)
	}
	if msg.Role != "assistant" || msg.Content != "legacy" {
		t.Errorf("got %+v, want role=assistant content=legacy", msg)
	}
	if msg.ToolID != "tid" {
		t.Errorf("ToolID = %q, want tid", msg.ToolID)
	}
	if len(msg.ToolCalls) != 1 || msg.ToolCalls[0].ID != "9" || msg.ToolCalls[0].Name != "legacy_tool" {
		t.Errorf("got tool calls %+v, want legacy legacy_tool with id 9", msg.ToolCalls)
	}
}

func TestMessageRoundTrip(t *testing.T) {
	orig := Message{
		Role:      "tool",
		Content:   "result",
		ToolID:    "abc",
		ToolCalls: nil,
	}
	data, err := json.Marshal(orig)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	var back Message
	if err := json.Unmarshal(data, &back); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if !reflect.DeepEqual(back, orig) {
		t.Errorf("round trip mismatch: got %+v, want %+v", back, orig)
	}
}
