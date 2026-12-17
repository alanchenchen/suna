package config

import (
	coreconfig "github.com/alanchenchen/suna/internal/config"
	"github.com/alanchenchen/suna/internal/protocol"
)

// SnapshotFromProtocol 将 daemon 配置快照转成 Config 页面自己的展示模型。
func SnapshotFromProtocol(p protocol.ConfigParams) []ModelConfig {
	models := make([]ModelConfig, 0, len(p.Models))
	for _, cm := range p.Models {
		models = append(models, ModelConfig{
			Provider:        cm.Provider,
			Protocol:        coreconfig.ModelProtocol(cm.Protocol),
			AuthMode:        coreconfig.AuthMode(cm.AuthMode),
			Model:           cm.Model,
			BaseURL:         cm.BaseURL,
			ContextWindow:   cm.ContextWindow,
			MaxOutputTokens: cm.MaxOutputTokens,
			Temperature:     cm.Temperature,
			Strengths:       cm.Strengths,
			SubtaskFor:      cm.SubtaskFor,
			Reasoning:       cm.Reasoning,
			APIKeyHint:      cm.APIKeyHint,
			HasAPIKey:       cm.HasAPIKey,
		})
	}
	return models
}
