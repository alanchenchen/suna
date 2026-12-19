package tui

import (
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"

	"github.com/google/uuid"

	"github.com/alanchenchen/suna/internal/protocol"
	"github.com/alanchenchen/suna/internal/tui/clipboard"
	attachmentmodel "github.com/alanchenchen/suna/internal/tui/components/attachment"
	"github.com/alanchenchen/suna/internal/tui/components/toolview"
	chatpage "github.com/alanchenchen/suna/internal/tui/pages/chat"
	uipage "github.com/alanchenchen/suna/internal/tui/pages/page"
)

func (t *TUI) currentInteractionPresentation() chatpage.InteractionPresentation {
	return chatpage.CurrentInteractionPresentation(chatpage.InputPolicyState{
		Compacting:      t.chat.Compacting,
		CanSteer:        t.canSteerCurrentRun(),
		Loading:         t.chat.Loading,
		Cancelling:      t.cancelling,
		ObservingRun:    t.observingRun(),
		InteractionKind: t.chat.ActiveInteractionKind(),
		AskAllowCustom:  activeAskAllowCustom(t.chat.ActiveAsk()),
		StatusLabel:     t.currentInputStatusLabel(),
		SpinnerView:     t.chat.Spinner.View(),
		CompactRunning:  t.compactElapsedLabel(),
		RespondingLabel: t.withRunElapsed(t.tr("status.responding")),
		ObservingLabel:  t.withRunElapsed(t.tr("tui.chat.observe_input")),
		CancellingLabel: t.tr("status.cancelling"),
	})
}

func (t *TUI) currentInputPolicy() chatpage.InputPolicy {
	return t.currentInteractionPresentation().InputPolicy
}

func (t *TUI) compactElapsedLabel() string {
	label := t.tr("compact.running")
	if t.compactStartedAt.IsZero() {
		return label
	}
	return t.tr("compact.waiting", toolview.FormatCompactDuration(time.Since(t.compactStartedAt)))
}

func (t *TUI) canSteerCurrentRun() bool {
	return !t.manualCompactPending && t.currentSession.Status != protocol.SessionStatusCompacting && t.chat.Loading && t.currentRunCanControl && t.activeRunID != "" && !t.cancelling && !t.observingRun() && t.chat.ActiveInteractionKind() == chatpage.InteractionNone
}

func activeAskAllowCustom(ask *chatpage.AskUserView) bool {
	return ask != nil && ask.AllowCustom
}

func (t *TUI) inputLocked() bool {
	return t.currentInputPolicy().Locked
}

func (t *TUI) allowLockedInputKey(ks string) bool {
	if ks == "esc" && t.chat.Compacting && t.currentRunCanControl {
		return true
	}
	return chatpage.AllowLockedInputKey(ks, t.chat.Compacting)
}

func (t *TUI) syncInputFocus() tea.Cmd {
	if t.chat.SyncInputFocus(t.currentInteractionPresentation().Locked) {
		return t.chat.Textarea.Focus()
	}
	return nil
}

func (t *TUI) updateDiscardDraftConfirm(ks string, msg tea.Msg) (tea.Model, tea.Cmd) {
	switch ks {
	case "ctrl+c":
		t.doQuit()
		return t, tea.Quit
	case "enter":
		t.discardDraft()
		return t, t.syncInputFocus()
	case "esc":
		t.chat.CancelDiscardDraft()
		t.layoutChat()
		return t, t.syncInputFocus()
	}

	t.chat.CancelDiscardDraft()
	var cmd tea.Cmd
	t.chat.Textarea, cmd = t.chat.Textarea.Update(msg)
	t.chat.ExitInputHistory()
	t.updateCmdSuggestionState()
	t.layoutChat()
	return t, cmd
}

func (t *TUI) handleSend() tea.Cmd {
	if t.cancelling {
		// 即使被非键盘路径调用，取消期间也不能绕过 InputPolicy 再发送请求。
		return nil
	}
	input := strings.TrimSpace(t.chat.Textarea.Value())
	attachments := append([]attachmentItem(nil), t.chat.Attachments...)
	if input == "" && len(attachments) == 0 && t.chat.ResumeAvailable {
		t.chat.Textarea.Reset()
		t.forceScrollToBottomOnNextSync()
		return t.resumeAgent()
	}
	t.chat.Textarea.Reset()
	t.chat.ExitInputHistory()
	if input == "" && len(attachments) == 0 {
		return t.syncInputFocus()
	}
	// 已注册的本地指令永远不写入 transcript，也不发送给 Agent。命令本身
	// 不消费附件：先保留附件草稿，用户完成本地操作后仍可继续发送它们。
	if chatpage.IsRegisteredSlashCommand(input) && !t.canSteerCurrentRun() {
		cmd := t.handleCommand(input)
		t.syncContent()
		if cmd != nil {
			return cmd
		}
		return t.syncInputFocus()
	}

	if t.canSteerCurrentRun() {
		if len(attachments) > 0 {
			t.chat.Textarea.SetValue(input)
			t.appendNonToolMessage(chatMsg{Role: "error", Content: t.tr("tui.chat.queue_text_only")})
			return t.syncInputFocus()
		}
		if input == "" {
			return t.syncInputFocus()
		}
		clientMsgID := uuid.NewString()
		t.chat.SteeringSubmissions = append(t.chat.SteeringSubmissions, chatpage.SteeringSubmission{ClientMsgID: clientMsgID, Text: input})
		t.syncContent()
		return t.steerCmd(t.activeRunID, clientMsgID, input)
	}

	t.appendNonToolMessage(chatMsg{Role: "user", Content: userMessageContent{Text: input, Attachments: attachments}})
	t.forceScrollToBottomOnNextSync()
	t.chat.Attachments = nil
	t.chat.AttachmentMode = false
	t.chat.AttachmentDelete = false
	t.chat.AttachmentCursor = 0
	t.syncContent()

	if ask := t.chat.ActiveAsk(); ask != nil {
		askID := ask.ID
		options := append([]string(nil), ask.Options...)
		answer := input
		if len(options) > 0 {
			if idx, ok := parseOptionIndex(input, len(options)); ok {
				answer = options[idx]
			}
		}
		canResume := t.canResumeRunAfterInteraction()
		t.chat.CompleteInteraction()
		if canResume {
			t.currentRunCanControl = true
			t.startLLMWait()
			return tea.Batch(t.askReplyCmd(askID, answer), t.startChatSpinner())
		}
		t.resetPhase()
		return t.askReplyCmd(askID, answer)
	}

	return t.runAgent(input, attachments)
}

func restoreSteeringDraft(current, returned string) string {
	current = strings.TrimSpace(current)
	returned = strings.TrimSpace(returned)
	switch {
	case returned == "":
		return current
	case current == "":
		return returned
	default:
		return returned + "\n" + current
	}
}

func (t *TUI) hasDraft() bool {
	return t.chat.HasDraft()
}
func (t *TUI) discardDraft() {
	t.chat.Textarea.Reset()
	t.chat.CancelDiscardDraft()
	t.chat.ResetDraft()
	t.layoutChat()
}
func (t *TUI) resetPhase() {
	t.finishStreamingMessages()
	t.chat.Compacting = false
	t.compactStartedAt = time.Time{}
	t.chat.ResetPhase()
	_ = t.syncInputFocus()
}
func (t *TUI) scrollToBottomOnNextSync() {
	t.chat.FollowBottom = true
	t.chat.ForceBottom = true
}

func (t *TUI) forceScrollToBottomOnNextSync() {
	t.clearTranscriptManualScroll()
	t.scrollToBottomOnNextSync()
}

// updateTranscriptFollowAfterNavigation 只根据用户导航后的实际位置切换跟随状态；
// 一旦离开底部便保持暂停，直到用户主动回到底部或发送新消息。
func (t *TUI) updateTranscriptFollowAfterNavigation() {
	atBottom := t.chat.TranscriptAtBottom()
	t.chat.FollowBottom = atBottom
	t.chat.ManualScrollPaused = !atBottom
	if atBottom {
		t.chat.NewContentWhilePaused = false
	}
}

func (t *TUI) clearTranscriptManualScroll() {
	t.chat.ManualScrollPaused = false
	t.chat.NewContentWhilePaused = false
}
func (t *TUI) setInputValue(input string) {
	if t.chat.SetInputValue(input, t.mode == uipage.Chat) {
		t.layoutChat()
	}
}

// resetTurnUsage 清空本轮累计 token/s；新 run 起点调用，ctx 占用不归零。
func (t *TUI) resetTurnUsage() {
	t.turnInputTok = 0
	t.turnOutputTok = 0
	t.turnCachedTok = 0
	t.turnSpeedOutput = 0
	t.turnDecode = 0
	t.turnRunID = ""
}

// resetTurnUsageFor 只在新 run 边界清空本轮累计；同 run 的后续 usage 不重置，空 runID 不构成边界。
func (t *TUI) resetTurnUsageFor(runID string) {
	if runID == "" || runID == t.turnRunID {
		return
	}
	t.resetTurnUsage()
	t.turnRunID = runID
}

func (t *TUI) resetConversationStats() {
	t.resetTurnUsage()
	t.hasUsage = false
	t.runStartedAt = time.Time{}
	t.activeRunID = ""
	t.runHadToolCall = false
	t.contextTokens = 0
	if t.daemonStatus.ContextTokens != 0 {
		t.daemonStatus.ContextTokens = 0
	}
}

func (t *TUI) updateCmdSuggestionState() {
	if t.canSteerCurrentRun() {
		t.chat.ClearCommandSuggestions()
		return
	}
	val := t.chat.Textarea.Value()
	if strings.HasPrefix(val, "/") && !strings.Contains(strings.TrimPrefix(val, "/"), " ") {
		t.updateCmdSuggestions(val)
		return
	}
	t.chat.ClearCommandSuggestions()
}
func (t *TUI) updateCmdSuggestions(input string) {
	t.chat.UpdateCommandSuggestions(input, chatMaxCommandSuggestions)
}
func (t *TUI) acceptCommandSuggestion() tea.Cmd {
	if t.canSteerCurrentRun() {
		t.chat.ClearCommandSuggestions()
		return t.handleSend()
	}
	suggestion, ok := t.chat.AcceptCommandSuggestion()
	if !ok {
		return nil
	}
	cmd := t.handleCommand(suggestion.Cmd)
	t.syncContent()
	return cmd
}

func (t *TUI) updateChatKey(ks string, msg tea.Msg) (tea.Model, tea.Cmd) {
	if ks == "ctrl+c" {
		t.doQuit()
		return t, tea.Quit
	}
	// 选区存在时优先处理复制/清除键；阻塞交互（Guard/AskUser）仍优先路由。
	if t.selection.HasAny() && t.chat.ActiveInteractionKind() == chatpage.InteractionNone {
		switch ks {
		case "y":
			t.copySelection()
			return t, nil
		case "esc":
			t.selection.Clear()
			t.stopSelectionEdgeScroll()
			t.restoreTranscriptFollowAfterSelection()
			t.syncContent()
			return t, nil
		}
	}
	switch t.chat.RouteKey(ks, t.inputLocked(), t.chat.Compacting) {
	case chatpage.KeyTargetDiscardDraft:
		return t.updateDiscardDraftConfirm(ks, msg)
	case chatpage.KeyTargetGuard:
		keyMsg, ok := msg.(tea.KeyPressMsg)
		if !ok {
			return t, nil
		}
		return t.updateGuardConfirm(keyMsg)
	case chatpage.KeyTargetAskUser:
		return t.updateAskUser(ks, msg)
	case chatpage.KeyTargetModelPicker:
		return t.updateModelPicker(ks, msg)
	case chatpage.KeyTargetSkills:
		return t.updateSkillsOverlay(ks, msg)
	case chatpage.KeyTargetMCP:
		return t.updateMCPOverlay(ks, msg)
	case chatpage.KeyTargetMemory:
		return t.updateMemoryOverlay(ks)
	case chatpage.KeyTargetSessions:
		return t.updateSessionsOverlay(ks)
	case chatpage.KeyTargetAttachments:
		return t.updateAttachmentsOverlay(ks)
	case chatpage.KeyTargetImagePasteConfirm:
		cmd := t.updatePendingImagePaste(ks)
		t.syncContent()
		return t, cmd
	case chatpage.KeyTargetAttachment:
		if t.updateAttachmentMode(ks) {
			t.syncContent()
			return t, nil
		}
	case chatpage.KeyTargetBlocked:
		return t, nil
	}
	return t.updateChatKeyNormal(ks, msg)
}

func (t *TUI) readClipboardImagePasteCmd(startedAt time.Time) tea.Cmd {
	return func() tea.Msg {
		// 有些终端可能先发 Ctrl+V key，再发 bracketed paste；短暂等待让 PasteMsg 优先落地。
		time.Sleep(40 * time.Millisecond)
		data, err := clipboard.ReadImage()
		if err != nil {
			return clipboardImagePasteMsg{StartedAt: startedAt, Err: err}
		}
		pending, ok, blocked := attachmentmodel.NewImageDataPaste("clipboard_image", "clipboard-image", "", data)
		if !ok {
			return clipboardImagePasteMsg{StartedAt: startedAt, Blocked: blocked}
		}
		return clipboardImagePasteMsg{StartedAt: startedAt, Pending: pending, Blocked: blocked}
	}
}

func (t *TUI) updateChatKeyNormal(ks string, msg tea.Msg) (tea.Model, tea.Cmd) {
	switch {
	case ks == "enter":
		if t.canToggleSubtaskDetailWithEnter() {
			t.chat.SubtaskToolDetailExpanded = !t.chat.SubtaskToolDetailExpanded
			t.chat.SubtaskToolDetailScroll = 0
			t.syncContent()
			return t, nil
		}
		t.chat.ClearResponseNav()
		return t.updateChatEnter()
	case ks == "shift+enter" || ks == "ctrl+j":
		t.chat.InsertNewline()
		t.layoutChat()
		return t, nil
	case ks == "esc":
		return t.updateChatEsc()
	case ks == "ctrl+v":
		if t.canSteerCurrentRun() {
			return t, nil
		}
		return t, t.readClipboardImagePasteCmd(time.Now())
	case ks == "ctrl+t":
		t.toggleBlockDetail()
		return t, nil
	case ks == "tab":
		if t.canUseSubtaskPanelKeys() {
			t.moveSubtaskCursor(1)
			t.syncContent()
			return t, nil
		}
	case ks == "ctrl+r":
		anchor, changed := t.chat.ToggleVisibleReasoningDetail()
		if !changed {
			return t, nil
		}
		t.syncContent()
		t.chat.RestoreTranscriptAnchor(anchor)
		t.updateTranscriptFollowAfterNavigation()
		t.layoutChat()
		return t, nil
	case ks == "ctrl+z":
		if t.canSteerCurrentRun() && !t.hasUnresolvedSteeringSubmission() && len(t.chat.PendingSteering) > 0 {
			last := t.chat.PendingSteering[len(t.chat.PendingSteering)-1]
			if last.CanControl {
				return t, t.removeSteeringCmd(last.RunID, last.ID)
			}
		}
	case ks == "home":
		if t.chat.Textarea.Value() == "" && t.chat.TranscriptAtBottom() && t.chat.ResponseNavAvailable {
			t.jumpToLastAssistantStart()
			return t, nil
		}
	case ks == "end":
		if !t.chat.TranscriptAtBottom() {
			t.jumpToBottom()
			return t, nil
		}
	case ks == "pgup":
		if t.chat.SubtaskToolDetailExpanded && t.hasActiveSubtaskPanel() && t.scrollSubtaskToolDetail(-max(1, t.subtaskToolDetailHeight()-1)) {
			t.syncContent()
			return t, nil
		}
		if t.subtaskResultScrollable() && t.scrollSubtaskResult(-max(1, t.subtaskResultMaxRows()-1)) {
			// 结果小节只展示有限行，PgUp/PgDn 优先滚动它，避免长结果永远看不到剩余内容。
			t.syncContent()
			return t, nil
		}
		if t.expandedBlockHasMainEntries() && t.scrollExpandedBlockDetail(-max(1, t.expandedBlockDetailHeight()-1)) {
			// 只有含主条目的展开块才有可渲染的详情窗口，且只有真正消费了滚动才拦截；
			// 已到边界或纯 subtask 块时放行给 transcript 翻页（滚动链）。
			t.syncContent()
			return t, nil
		}
		t.scrollChatPage(-1)
		t.updateTranscriptFollowAfterNavigation()
		return t, nil
	case ks == "pgdown":
		if t.chat.SubtaskToolDetailExpanded && t.hasActiveSubtaskPanel() && t.scrollSubtaskToolDetail(max(1, t.subtaskToolDetailHeight()-1)) {
			t.syncContent()
			return t, nil
		}
		if t.subtaskResultScrollable() && t.scrollSubtaskResult(max(1, t.subtaskResultMaxRows()-1)) {
			t.syncContent()
			return t, nil
		}
		if t.expandedBlockHasMainEntries() && t.scrollExpandedBlockDetail(max(1, t.expandedBlockDetailHeight()-1)) {
			// 同上：已到边界或纯 subtask 块不消耗 PgDown，交给 transcript 翻页。
			t.syncContent()
			return t, nil
		}
		t.scrollChatPage(1)
		t.updateTranscriptFollowAfterNavigation()
		return t, nil
	case ks == "up":
		if t.expandedBlockHasMainEntries() && strings.TrimSpace(t.chat.Textarea.Value()) == "" {
			// Ctrl+T 展开态是用户显式进入的模式：优先在块内移动条目光标；
			// 但输入框有草稿时让位，避免多行编辑无法移动文本光标。
			// 纯 subtask 块没有可渲染的条目光标，交给下面的面板导航分支。
			t.moveExpandedBlockCursor(-1)
			t.syncContent()
			return t, nil
		}
		if t.canNavigateSubtaskTools() {
			t.moveSubtaskToolCursor(-1)
			t.syncContent()
			return t, nil
		}
		if t.canBrowseInputHistory() && t.chat.BrowseInputHistory(-1) {
			t.layoutChat()
			return t, nil
		}
		t.moveChatCursor(-1)
		return t, nil
	case ks == "down":
		if t.expandedBlockHasMainEntries() && strings.TrimSpace(t.chat.Textarea.Value()) == "" {
			t.moveExpandedBlockCursor(1)
			t.syncContent()
			return t, nil
		}
		if t.canNavigateSubtaskTools() {
			t.moveSubtaskToolCursor(1)
			t.syncContent()
			return t, nil
		}
		if t.canBrowseInputHistory() && t.chat.BrowseInputHistory(1) {
			t.layoutChat()
			return t, nil
		}
		t.moveChatCursor(1)
		return t, nil
	}

	var cmd tea.Cmd
	t.chat.Textarea, cmd = t.chat.Textarea.Update(msg)
	t.updateCmdSuggestionState()
	t.layoutChat()
	return t, cmd
}

func (t *TUI) hasUnresolvedSteeringSubmission() bool {
	for _, item := range t.chat.SteeringSubmissions {
		if !item.Resolved {
			return true
		}
	}
	return false
}

func (t *TUI) updateChatEnter() (tea.Model, tea.Cmd) {
	t.chat.CancelDiscardDraft()
	if len(t.chat.CmdSuggestions) > 0 {
		cmd := t.acceptCommandSuggestion()
		if cmd != nil {
			return t, cmd
		}
		return t, t.syncInputFocus()
	}
	if ask := t.chat.ActiveAsk(); ask != nil && len(ask.Options) > 0 && t.chat.Textarea.Value() == "" {
		idx := ask.Cursor
		if idx >= 0 && idx < len(ask.Options) {
			answer := ask.Options[idx]
			askID := ask.ID
			canResume := t.canResumeRunAfterInteraction()
			t.chat.CompleteInteraction()
			t.appendNonToolMessage(chatMsg{Role: "user", Content: answer})
			t.forceScrollToBottomOnNextSync()
			if canResume {
				t.currentRunCanControl = true
				t.startLLMWait()
			}
			t.syncContent()
			if canResume {
				return t, tea.Batch(t.askReplyCmd(askID, answer), t.startChatSpinner())
			}
			t.resetPhase()
			return t, t.askReplyCmd(askID, answer)
		}
	}
	if !t.chat.Loading || t.canSteerCurrentRun() {
		return t, t.handleSend()
	}
	return t, nil
}

func (t *TUI) leaveCurrentSessionForWelcome() tea.Cmd {
	// Welcome 不保留当前 Chat session 的展示 runtime；daemon 仍保留持久化 session。
	t.chat.ResetRuntime()
	t.clearTranscriptManualScroll()
	t.resetConversationStats()
	t.transcriptSyncDirty = false
	t.transcriptSyncScheduled = false
	t.chatSpinnerTicking = false
	t.lastTextStreamAt = time.Time{}
	t.lastPasteAt = time.Time{}
	t.mode = uipage.Welcome
	t.currentSession = protocol.SessionInfo{}
	t.currentRunCanControl = false
	t.handoffRole = handoffRoleHost
	t.welcomeActivePicker = false
	t.welcomeIdlePicker = false
	t.welcomeDeleteConfirm = false
	t.welcomeDeleteID = ""
	t.attachmentStatus = protocol.AttachmentStatusResult{}
	t.updateSessionShortcuts()
	return tea.Batch(t.detachSessionCmd(), t.refreshDaemonStatusCmd())
}

func (t *TUI) updateChatEsc() (tea.Model, tea.Cmd) {
	if t.chat.SubtaskToolDetailExpanded && t.hasActiveSubtaskPanel() {
		t.chat.SubtaskToolDetailExpanded = false
		t.chat.SubtaskToolDetailScroll = 0
		t.syncContent()
		return t, nil
	}
	if t.chat.ExpandedBlock != nil {
		// 展开态优先于取消 run：否则用户按 Esc 想退出展开会误取消正在执行的任务。
		t.chat.ExpandedBlock = nil
		t.chat.ExpandedBoxKind = ""
		t.chat.ExpandedBlockCursor = 0
		t.chat.ExpandedBlockDetailScroll = 0
		t.syncContent()
		return t, nil
	}
	if t.showHelp {
		t.showHelp = false
		return t, nil
	}
	if t.chat.Loading {
		if t.cancelling {
			return t, nil
		}
		if !t.currentRunCanControl {
			return t, t.leaveCurrentSessionForWelcome()
		}
		t.enterCancelling()
		t.syncContent()
		return t, t.cancelCmd()
	}
	if !t.hasDraft() {
		return t, t.leaveCurrentSessionForWelcome()
	}
	// Esc 的帮助文案是“清空”，因此这里直接清空草稿；不再弹确认，避免输入区确认态闪烁。
	t.discardDraft()
	return t, t.syncInputFocus()
}

func (t *TUI) jumpToLastAssistantStart() {
	if t.chat.JumpToLastAssistantStart() {
		t.updateTranscriptFollowAfterNavigation()
		t.syncContent()
		t.layoutChat()
	}
}

func (t *TUI) jumpToBottom() {
	t.clearTranscriptManualScroll()
	t.chat.JumpToBottom()
	t.syncContent()
	t.layoutChat()
}

func (t *TUI) scrollChatPage(direction int) {
	if direction < 0 {
		if t.chat.PageTranscript(-1) {
			t.syncContent()
		}
		t.chat.FollowBottom = false
		return
	}
	if t.chat.PageTranscript(1) {
		t.syncContent()
	}
	t.chat.FollowBottom = t.chat.TranscriptAtBottom()
}

func (t *TUI) canBrowseInputHistory() bool {
	// 就地展开不是模态：它只接管 ↑↓ 的块内导航（见 up/down 分支），
	// 不影响输入历史；草稿保护由 BrowseInputHistory 自身负责。
	return len(t.chat.CmdSuggestions) == 0 && t.chat.ActiveAsk() == nil && !t.chat.AttachmentMode && !t.chat.AttachmentDelete
}

func (t *TUI) moveChatCursor(delta int) {
	if len(t.chat.CmdSuggestions) > 0 {
		t.chat.CmdSuggestionIdx += delta
		if t.chat.CmdSuggestionIdx < 0 {
			t.chat.CmdSuggestionIdx = 0
		}
		if t.chat.CmdSuggestionIdx >= len(t.chat.CmdSuggestions) {
			t.chat.CmdSuggestionIdx = len(t.chat.CmdSuggestions) - 1
		}
		return
	}
	if ask := t.chat.ActiveAsk(); ask != nil && len(ask.Options) > 0 {
		ask.Cursor += delta
		if ask.Cursor < 0 {
			ask.Cursor = 0
		}
		if ask.Cursor >= len(ask.Options) {
			ask.Cursor = len(ask.Options) - 1
		}
		t.syncContent()
		return
	}
	if t.updateAttachmentMode(mapDirectionKey(delta)) {
		t.syncContent()
	}
}

func mapDirectionKey(delta int) string {
	if delta < 0 {
		return "up"
	}
	return "down"
}
