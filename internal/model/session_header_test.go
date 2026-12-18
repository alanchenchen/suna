package model

import (
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestAdaptersSendSessionHeaderForScopeOnly(t *testing.T) {
	var got []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		got = append(got, r.Header.Get(sessionIDHeader))
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = w.Write([]byte("event: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"))
	}))
	defer server.Close()

	spec := AdapterSpec{ModelID: "test-model", BaseURL: server.URL, APIKey: "test-api-key", ContextWindow: 1000, MaxOutputTokens: 16}
	adapters := []struct {
		name string
		new  func() Adapter
	}{
		{"openai_chat", func() Adapter { return NewOpenAIChatAdapter(spec, AdapterDependencies{}) }},
		{"openai_responses", func() Adapter { return NewOpenAIResponsesAdapter(spec, AdapterDependencies{}) }},
		{"anthropic", func() Adapter { return NewAnthropicAdapter(spec, AdapterDependencies{}) }},
	}
	for _, tt := range adapters {
		for _, tc := range []struct {
			name  string
			scope string
			want  string
		}{
			{name: "with scope", scope: SessionScope("session-a"), want: SessionScope("session-a")},
			{name: "without scope", scope: "", want: ""},
		} {
			t.Run(tt.name+"/"+tc.name, func(t *testing.T) {
				got = nil
				request := CompletionRequest{Purpose: "chat", Invocation: Invocation{SessionScope: tc.scope}, Messages: []Message{NewTextMessage(RoleUser, "hi")}}
				stream, err := tt.new().Complete(context.Background(), request)
				if err != nil {
					t.Fatalf("complete: %v", err)
				}
				for range stream {
				}
				if len(got) != 1 || got[0] != tc.want {
					t.Fatalf("%s = %v, want %q", sessionIDHeader, got, tc.want)
				}
			})
		}
	}
}
