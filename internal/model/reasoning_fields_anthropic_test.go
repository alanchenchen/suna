package model

import "testing"

func TestAnthropicReasoningFieldOptionsAcceptsCustomFields(t *testing.T) {
	reasoning := map[string]any{
		"thinking":      map[string]any{"type": "adaptive"},
		"output_config": map[string]any{"effort": "xhigh"},
	}
	if _, err := anthropicReasoningFieldOptions(reasoning, anthropicGeneratedKeys()); err != nil {
		t.Fatalf("anthropicReasoningFieldOptions() error = %v", err)
	}
}

func TestAnthropicReasoningFieldOptionsRejectsGeneratedFields(t *testing.T) {
	reasoning := map[string]any{"model": "other"}
	if _, err := anthropicReasoningFieldOptions(reasoning, anthropicGeneratedKeys()); err == nil {
		t.Fatal("anthropicReasoningFieldOptions() error = nil, want non-nil")
	}
}

func TestAnthropicGeneratedKeysProtectsTemperature(t *testing.T) {
	if !anthropicGeneratedKeys()["temperature"] {
		t.Fatal("anthropicGeneratedKeys()[temperature] = false, want true")
	}
}
