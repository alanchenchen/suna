package config

import (
	"sort"
	"strconv"
	"strings"

	coreconfig "github.com/alanchenchen/suna/internal/config"
)

type RowsDeps struct {
	Tr                    func(string) string
	ProvidersSummary      func(total int, active string) string
	ProviderModelsSummary func(provider string, count int) string
	Models                []ModelConfig
	ActiveModel           string
	IsActive              func(string) bool
	ModelSummary          func(ModelConfig) string
	CurrentLanguage       string
	Theme                 string
	GuardMode             string
	Workspace             string
	ConfigPath            string
	CredentialsPath       string
	ConfigDir             string
	DisplayEndpoint       func(string) string
	ContextDisplay        func(ModelConfig) string
	MaxOutputDisplay      func(ModelConfig) string
	ReasoningDisplay      func(ModelConfig) string
}

func (m *Model) Rows(deps RowsDeps) []Row {
	m.EnsureDefaults()
	switch m.Page {
	case "models":
		return m.ModelRows(deps)
	case "detail":
		return m.DetailRows(deps)
	default:
		return m.HomeRows(deps)
	}
}

func (m *Model) HomeRows(deps RowsDeps) []Row {
	active := deps.ActiveModel
	if active == "" {
		active = deps.Tr("tui.config.none")
	}
	rows := []Row{
		{"label", "", deps.Tr("tui.config.model_connections"), ""},
		{"section", "models", deps.ProvidersSummary(len(deps.Models), active), ""},
		{"info", "", "", ""},
		{"label", "", deps.Tr("tui.config.manage.section"), ""},
		{"manage_skills", "", "  " + deps.Tr("tui.config.manage.skills"), ""},
		{"manage_mcp", "", "  " + deps.Tr("tui.config.manage.mcp"), ""},
		{"manage_memory", "", "  " + deps.Tr("tui.config.manage.memory"), ""},
		{"info", "", "", ""},
		{"label", "", deps.Tr("tui.config.general.section"), ""},
		{"general_language", "", "  " + deps.Tr("tui.config.language"), deps.CurrentLanguage},
		{"general_theme", "", "  " + deps.Tr("tui.config.theme"), deps.Theme},
		{"general_guard", "", "  " + deps.Tr("tui.config.guard_mode"), deps.GuardMode},
		{"general_workspace", "", "  " + deps.Tr("tui.config.workspace"), deps.Workspace},
		{"info", "", "", ""},
		{"label", "", deps.Tr("tui.config.local_files"), ""},
		{"info", "", "  " + deps.Tr("tui.config.config_path"), deps.ConfigPath},
		{"info", "", "  " + deps.Tr("tui.config.credentials_path"), deps.CredentialsPath},
		{"open_config_dir", "", "  " + deps.Tr("tui.config.open_config_folder"), deps.ConfigDir},
	}
	m.EnsureCursor(rows)
	return rows
}

func (m *Model) ModelRows(deps RowsDeps) []Row {
	models := append([]ModelConfig(nil), deps.Models...)
	sort.SliceStable(models, func(i, j int) bool {
		if models[i].Provider != models[j].Provider {
			return strings.ToLower(models[i].Provider) < strings.ToLower(models[j].Provider)
		}
		return strings.ToLower(models[i].Model) < strings.ToLower(models[j].Model)
	})
	m.Models = nil
	var rows []Row
	if len(models) == 0 {
		rows = append(rows, Row{"add_provider_model", "", deps.Tr("tui.config.add_first_model"), ""})
		m.EnsureCursor(rows)
		return rows
	}
	providerCounts := make(map[string]int, len(models))
	for _, mc := range models {
		providerCounts[mc.Provider]++
	}
	currentProvider := ""
	for _, mc := range models {
		if mc.Provider != currentProvider {
			if currentProvider != "" {
				rows = append(rows, Row{"provider_add_model", currentProvider, deps.Tr("tui.config.add_model_short"), ""})
				rows = append(rows, Row{"provider_end", currentProvider, "", ""})
			}
			currentProvider = mc.Provider
			heading := currentProvider
			if deps.ProviderModelsSummary != nil {
				heading = deps.ProviderModelsSummary(currentProvider, providerCounts[currentProvider])
			}
			rows = append(rows, Row{"provider_header", currentProvider, heading, ""})
		}
		ref := mc.Ref()
		m.Models = append(m.Models, ref)
		rows = append(rows, Row{"model", ref, mc.Model, deps.ModelSummary(mc)})
	}
	if currentProvider != "" {
		rows = append(rows, Row{"provider_add_model", currentProvider, deps.Tr("tui.config.add_model_short"), ""})
		rows = append(rows, Row{"provider_end", currentProvider, "", ""})
	}
	rows = append(rows, Row{"add_provider_model", "", "+ " + deps.Tr("tui.config.add_provider_model"), ""})
	m.EnsureCursor(rows)
	return rows
}

func (m *Model) DetailRows(deps RowsDeps) []Row {
	var mc ModelConfig
	ok := false
	for _, model := range deps.Models {
		if model.Ref() == m.DetailRef {
			mc, ok = model, true
			break
		}
	}
	if !ok {
		return []Row{{"empty", "", deps.Tr("tui.config.model_not_found"), ""}}
	}
	status := deps.Tr("tui.config.deactivated_status")
	if deps.IsActive != nil && deps.IsActive(mc.Ref()) {
		status = deps.Tr("tui.config.activated_status")
	}
	apiKey := deps.Tr("tui.config.missing")
	if mc.HasAPIKey {
		// 有脱敏提示时展示提示（sk-••••abcd），让用户能辨认用的是哪个 key；
		// 旧 daemon 未返回提示时保持“已配置”。
		apiKey = deps.Tr("tui.config.configured")
		if mc.APIKeyHint != "" {
			apiKey = mc.APIKeyHint
		}
	}
	rows := []Row{
		{"info", "", deps.Tr("tui.config.status"), status},
		{"info", "", deps.Tr("tui.config.provider.type"), mc.Provider},
		{"info", "", deps.Tr("tui.config.provider.protocol"), modelProtocolDisplay(mc, deps.Tr)},
	}
	if mc.Protocol == coreconfig.ModelProtocolAnthropic {
		rows = append(rows, Row{"info", "", deps.Tr("tui.config.provider.auth_mode"), authModeDisplay(mc, deps.Tr)})
	}
	rows = append(rows,
		Row{"info", "", deps.Tr("tui.config.provider.endpoint"), deps.DisplayEndpoint(mc.BaseURL)},
		Row{"info", "", deps.Tr("tui.config.provider.api_key"), apiKey},
		Row{"info", "", deps.Tr("tui.config.provider.model"), mc.Model},
		Row{"info", "", deps.Tr("tui.config.provider.context_window"), deps.ContextDisplay(mc)},
		Row{"info", "", deps.Tr("tui.config.provider.max_output_tokens"), deps.MaxOutputDisplay(mc)},
		Row{"info", "", deps.Tr("tui.config.provider.temperature"), temperatureDisplay(mc, deps.Tr)},
		Row{"info", "", deps.Tr("tui.config.reasoning"), deps.ReasoningDisplay(mc)},
		Row{"info", "", deps.Tr("tui.config.provider.subtask_for"), subtaskForDisplay(mc, deps.Tr)},
		Row{"info", "", "", ""},
		Row{"edit_model", "", "  " + deps.Tr("tui.config.edit_model"), ""},
		Row{"edit_reasoning", "", "  " + deps.Tr("tui.config.edit_reasoning"), ""},
	)
	if deps.IsActive != nil && !deps.IsActive(mc.Ref()) {
		rows = append(rows, Row{"activate_model", mc.Ref(), "  " + deps.Tr("tui.config.activate_model"), ""})
	}
	rows = append(rows, Row{"delete_model", "", "  " + deps.Tr("tui.config.delete_model"), ""})
	return rows
}

func modelProtocolDisplay(mc ModelConfig, tr func(string) string) string {
	label := tr("tui.config.protocol." + string(mc.Protocol))
	if strings.HasPrefix(label, "tui.config.protocol.") {
		return string(mc.Protocol)
	}
	return label
}

func authModeDisplay(mc ModelConfig, tr func(string) string) string {
	key := string(mc.AuthMode)
	if key == "" {
		key = "default"
	}
	label := tr("tui.config.auth_mode." + key)
	if strings.HasPrefix(label, "tui.config.auth_mode.") {
		return key
	}
	return label
}

func subtaskForDisplay(mc ModelConfig, tr func(string) string) string {
	if len(mc.SubtaskFor) == 0 {
		return tr("tui.config.subtask_for_all")
	}
	return strings.Join(mc.SubtaskFor, ", ")
}

func temperatureDisplay(mc ModelConfig, tr func(string) string) string {
	if mc.Temperature == nil {
		return tr("tui.config.temperature_default")
	}
	return strconv.FormatFloat(*mc.Temperature, 'f', -1, 64)
}

func (m *Model) EnsureCursor(rows []Row) {
	if len(rows) == 0 {
		m.Cursor = 0
		return
	}
	if m.Cursor >= len(rows) {
		m.Cursor = len(rows) - 1
	}
	if m.Cursor < 0 {
		m.Cursor = 0
	}
	if !rows[m.Cursor].Selectable() {
		m.MoveCursor(rows, 1)
	}
}

func (m *Model) MoveCursor(rows []Row, delta int) {
	if len(rows) == 0 {
		m.Cursor = 0
		return
	}
	idx := m.Cursor
	for step := 0; step < len(rows); step++ {
		idx += delta
		if idx < 0 {
			idx = len(rows) - 1
		}
		if idx >= len(rows) {
			idx = 0
		}
		if rows[idx].Selectable() {
			m.Cursor = idx
			return
		}
	}
}

func (m Model) SelectedModel(rows []Row) (string, bool) {
	if m.Cursor < 0 || m.Cursor >= len(rows) || rows[m.Cursor].Kind != "model" {
		return "", false
	}
	return rows[m.Cursor].Name, true
}
