package daemon

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"

	"github.com/alanchenchen/suna/internal/agent"
	"github.com/alanchenchen/suna/internal/logging"
	"github.com/alanchenchen/suna/internal/memory"
	"github.com/alanchenchen/suna/internal/model"
	"github.com/alanchenchen/suna/internal/protocol"
	"github.com/alanchenchen/suna/internal/skill"
)

type sessionStatus string

const (
	sessionIdle       sessionStatus = "idle"
	sessionRunning    sessionStatus = "running"
	sessionWaiting    sessionStatus = "waiting"
	sessionCompacting sessionStatus = "compacting"
)

type sessionRuntime struct {
	// stateMu 保护 idle 阶段会重载或替换 agent working state 的操作，避免 Handoff attach/update 与 run 起点交叉。
	stateMu *sync.Mutex
	// stateOps 记录正在排队或执行的 stateMu 操作；beginRun 用它做原子 busy 判断。
	stateOps     int
	agent        *agent.Agent
	status       sessionStatus
	clients      map[string]bool
	runNotifyMu  sync.Mutex
	runOwner     string
	runID        string
	runStartedAt time.Time
	runState     protocol.AgentRunState
	phase        protocol.AgentRunPhase
	assistant    strings.Builder
	reasoning    strings.Builder
	waitingType  protocol.RunWaitingType
}

type detachResult struct {
	sessionID string
	// orphaned 表示最后一个客户端已离开该 session 的 runtime。
	orphaned bool
	// idle 表示离开时 run 已结束，可安排内存 runtime 卸载。
	idle bool
	// waiting 表示离开时 run 正等待 ask/guard 交互；无人能回复，必须取消。
	waiting bool
	// agent 只在 waiting 时赋值，用于取消无法继续的等待 run。
	agent *agent.Agent
}

type sessionManager struct {
	root                  *agent.Agent
	store                 *memory.SessionStore
	mu                    sync.RWMutex
	legacyModelMu         sync.Mutex
	runtime               map[string]*sessionRuntime
	attached              map[string]string
	creating              map[string]string
	deleting              map[string]bool
	deleteVersion         map[string]uint64
	runtimeUnloadVersion  map[string]uint64
	runtimeUnloadDelay    time.Duration
	beforeAttachStateLoad func()
	// beforeBeginRunNotifyLock 仅供并发测试在获取 lifecycle 通知锁前建立确定性屏障。
	beforeBeginRunNotifyLock func()
	// onClientDetached 在仍有其他连接使用同一 runtime 时交接等待中的交互。
	// 回调在 sessionManager 锁外执行。
	onClientDetached func(connID, sessionID string)
}

func newSessionManager(root *agent.Agent, store *memory.SessionStore) *sessionManager {
	return &sessionManager{root: root, store: store, runtime: map[string]*sessionRuntime{}, attached: map[string]string{}, creating: map[string]string{}, deleting: map[string]bool{}, deleteVersion: map[string]uint64{}, runtimeUnloadVersion: map[string]uint64{}, runtimeUnloadDelay: defaultRuntimeUnloadDelay}
}

func (m *sessionManager) list(ctx context.Context, activeOnly bool) ([]protocol.SessionInfo, error) {
	metas, err := m.store.List(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]protocol.SessionInfo, 0, len(metas))
	for _, meta := range metas {
		info := m.infoFor(meta)
		active := info.ClientCount > 0 || info.Status != protocol.SessionStatusIdle
		if activeOnly && !active {
			continue
		}
		out = append(out, info)
	}
	return out, nil
}

func (m *sessionManager) sessionInfo(ctx context.Context, sessionID string) (protocol.SessionInfo, bool) {
	meta, err := m.store.Get(ctx, sessionID)
	if err != nil || meta == nil {
		return protocol.SessionInfo{}, false
	}
	return m.infoFor(*meta), true
}

func (m *sessionManager) create(ctx context.Context, connID, cwd, title string) (protocol.SessionSnapshot, error) {
	// 新会话必须先绑定当前默认模型，再写入 sessions；否则失败时不能留下无法运行的孤立记录。
	cfg := m.root.Config()
	if cfg == nil {
		return protocol.SessionSnapshot{}, fmt.Errorf("no default model configured")
	}
	modelRef := strings.TrimSpace(cfg.ActiveModel)
	if modelRef == "" {
		return protocol.SessionSnapshot{}, fmt.Errorf("no default model configured")
	}
	if _, err := m.root.BindModel(modelRef); err != nil {
		return protocol.SessionSnapshot{}, err
	}

	id := uuid.New().String()
	cwd = canonicalCWD(cwd)
	meta := memory.SessionMeta{ID: id, Title: title, CWD: cwd, ModelRef: modelRef, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	// 创建门闩必须先于持久化记录建立，避免其他客户端在记录刚落库时 attach 半成品会话。
	m.mu.Lock()
	m.creating[id] = connID
	m.mu.Unlock()
	if err := m.store.Create(ctx, meta); err != nil {
		m.mu.Lock()
		delete(m.creating, id)
		m.mu.Unlock()
		return protocol.SessionSnapshot{}, err
	}
	snapshot, err := m.attach(ctx, connID, id, false)
	if err == nil {
		return snapshot, nil
	}
	// create 对调用方是原子语义：首次 attach 或状态加载失败时，不能留下无法使用的新会话。
	m.mu.Lock()
	delete(m.creating, id)
	m.deleting[id] = true
	m.mu.Unlock()
	if cleanupErr := m.deletePersistedSession(context.Background(), id); cleanupErr != nil {
		logging.Error("session", "cleanup_failed_create", cleanupErr, logging.Event{"session_id": id})
	} else {
		m.mu.Lock()
		m.deleteVersion[id]++
		m.invalidateRuntimeUnloadNoLock(id)
		delete(m.runtime, id)
		delete(m.runtimeUnloadVersion, id)
		m.mu.Unlock()
		m.removeSessionAttachments(id)
	}
	m.mu.Lock()
	delete(m.deleting, id)
	m.mu.Unlock()
	return protocol.SessionSnapshot{}, err
}

func (m *sessionManager) attach(ctx context.Context, connID, sessionID string, requireActive bool) (protocol.SessionSnapshot, error) {
	// 在读取持久化元数据前捕获删除代际；后续锁内校验确保读取期间完成的删除
	// 不会让陈旧 meta 重建 runtime。
	m.mu.RLock()
	deleteVersion := m.deleteVersion[sessionID]
	m.mu.RUnlock()
	meta, err := m.store.Get(ctx, sessionID)
	if err != nil {
		return protocol.SessionSnapshot{}, err
	}
	if meta == nil {
		return protocol.SessionSnapshot{}, fmt.Errorf("session not found")
	}
	if strings.TrimSpace(meta.ModelRef) == "" {
		meta, err = m.materializeLegacyModelRef(ctx, sessionID)
		if err != nil {
			return protocol.SessionSnapshot{}, err
		}
	}

	// 附着关系只在状态读取成功后提交。这样 create 的内部读取失败时，原有附着不被替换，
	// 新会话随后删除也不会让连接指向已经移除的 runtime。
	m.mu.Lock()
	creatingOwner := m.creating[sessionID]
	if creatingOwner != "" && creatingOwner != connID {
		m.mu.Unlock()
		return protocol.SessionSnapshot{}, fmt.Errorf("session is being created")
	}
	if m.deleting[sessionID] || m.deleteVersion[sessionID] != deleteVersion {
		m.mu.Unlock()
		return protocol.SessionSnapshot{}, fmt.Errorf("session not found")
	}
	rt := m.runtime[sessionID]
	if requireActive && (rt == nil || (len(rt.clients) == 0 && rt.status == sessionIdle)) {
		m.mu.Unlock()
		return protocol.SessionSnapshot{}, fmt.Errorf("session is no longer active")
	}
	if rt == nil {
		m.mu.Unlock()
		projectSkills := skill.DiscoverProject(meta.CWD)
		candidate := newSessionRuntime(m.root.NewSessionAgentWithProjectSkills(meta.ID, meta.CWD, meta.ModelRef, projectSkills))
		m.mu.Lock()
		if m.deleting[sessionID] || m.deleteVersion[sessionID] != deleteVersion {
			m.mu.Unlock()
			return protocol.SessionSnapshot{}, fmt.Errorf("session not found")
		}
		if existing := m.runtime[sessionID]; existing != nil {
			rt = existing
		} else {
			m.runtime[sessionID] = candidate
			rt = candidate
		}
	}
	if rt == nil {
		m.mu.Unlock()
		return protocol.SessionSnapshot{}, fmt.Errorf("session model is not configured")
	}
	m.invalidateRuntimeUnloadNoLock(sessionID)
	// 即使只读取 active 会话快照，也保留 runtime，避免读取和提交附着之间被删除。
	rt.stateOps++
	loadState := rt.status == sessionIdle
	m.mu.Unlock()

	if m.beforeAttachStateLoad != nil {
		m.beforeAttachStateLoad()
	}
	var snap agent.SessionSnapshot
	if loadState {
		rt.stateMu.Lock()
		snap, err = rt.agent.LoadSessionState(ctx)
		rt.stateMu.Unlock()
	} else {
		snap, err = rt.agent.SnapshotState(ctx)
	}
	if err != nil {
		m.finishStateOp(sessionID)
		return protocol.SessionSnapshot{}, err
	}

	m.mu.Lock()
	if m.deleting[sessionID] || m.deleteVersion[sessionID] != deleteVersion || m.runtime[sessionID] != rt {
		m.finishStateOpNoLock(sessionID, rt)
		m.mu.Unlock()
		return protocol.SessionSnapshot{}, fmt.Errorf("session not found")
	}
	if requireActive && len(rt.clients) == 0 && rt.status == sessionIdle {
		m.finishStateOpNoLock(sessionID, rt)
		m.mu.Unlock()
		return protocol.SessionSnapshot{}, fmt.Errorf("session is no longer active")
	}
	if creatingOwner := m.creating[sessionID]; creatingOwner != "" && creatingOwner != connID {
		m.finishStateOpNoLock(sessionID, rt)
		m.mu.Unlock()
		return protocol.SessionSnapshot{}, fmt.Errorf("session is being created")
	}
	var oldDetach detachResult
	if old := m.attached[connID]; old != "" && old != sessionID {
		// 切换 session 必须复用 detach 的客户端计数语义，避免旧 session 在其他 TUI 中残留为 active。
		oldDetach = m.detachConnNoLock(connID)
	}
	rt.clients[connID] = true
	m.attached[connID] = sessionID
	// 原 runOwner 已不在线时，attach 的客户端接管 run 控制权；
	// 否则切回 session 后 Esc 取消会因 runOwner 校验失败而无效。
	if rt.runOwner != "" && !rt.clients[rt.runOwner] && rt.status != sessionIdle && rt.runState != protocol.AgentRunCancelling {
		rt.runOwner = connID
	}
	delete(m.creating, sessionID)
	if rt.stateOps > 0 {
		rt.stateOps--
	}
	m.mu.Unlock()

	m.finishDetach(connID, oldDetach)
	_ = m.store.TouchAttached(ctx, sessionID)
	return m.snapshotForConn(connID, *meta, rt, snap), nil
}

// materializeLegacyModelRef 将升级前没有模型选择的 session 迁移为显式选择。
// 该路径只会在每个旧会话的首次 attach 命中，独立互斥避免阻塞正常 session 生命周期。
func (m *sessionManager) materializeLegacyModelRef(ctx context.Context, sessionID string) (*memory.SessionMeta, error) {
	m.legacyModelMu.Lock()
	defer m.legacyModelMu.Unlock()

	meta, err := m.store.Get(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if meta == nil {
		return nil, fmt.Errorf("session not found")
	}
	if strings.TrimSpace(meta.ModelRef) != "" {
		return meta, nil
	}
	cfg := m.root.Config()
	if cfg == nil || strings.TrimSpace(cfg.ActiveModel) == "" {
		return nil, fmt.Errorf("no default model configured")
	}
	modelRef := strings.TrimSpace(cfg.ActiveModel)
	if _, err := m.root.BindModel(modelRef); err != nil {
		return nil, err
	}
	materialized, err := m.store.MaterializeModelRefIfEmpty(ctx, meta.ID, modelRef)
	if err != nil {
		return nil, err
	}
	if materialized {
		meta.ModelRef = modelRef
		return meta, nil
	}
	meta, err = m.store.Get(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if meta == nil || strings.TrimSpace(meta.ModelRef) == "" {
		return nil, fmt.Errorf("session model is not configured")
	}
	return meta, nil
}

func (m *sessionManager) detach(connID string) detachResult {
	m.mu.Lock()
	result := m.detachConnNoLock(connID)
	m.mu.Unlock()
	m.finishDetach(connID, result)
	return result
}

func (m *sessionManager) currentSessionID(connID string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.attached[connID]
}

// hasActiveRun 返回是否有任何 session 的 run 仍在执行（running/waiting/compacting）。
// 用于 Lifecycle：所有 transport 断开后，run 未跑完时 daemon 必须常驻，
// 否则 detach 不取消 run 的语义会被 daemon 退出时的 cancelAllRuns 破坏。
func (m *sessionManager) hasActiveRun() bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, rt := range m.runtime {
		if rt != nil && rt.status != sessionIdle {
			return true
		}
	}
	return false
}

func (m *sessionManager) detachConnNoLock(connID string) detachResult {
	id := m.attached[connID]
	delete(m.attached, connID)
	if id == "" {
		return detachResult{}
	}
	rt := m.runtime[id]
	if rt == nil {
		return detachResult{sessionID: id}
	}
	delete(rt.clients, connID)
	if len(rt.clients) != 0 {
		return detachResult{sessionID: id}
	}
	result := detachResult{sessionID: id, orphaned: true, idle: rt.status == sessionIdle}
	if rt.status == sessionWaiting {
		// 等待 ask/guard 交互时最后一个客户端离开，无人能回复，run 无法继续。
		result.waiting = true
		result.agent = rt.agent
	}
	return result
}

// finishDetach 在锁外收敛连接离开后的 runtime。仍有连接时交接交互；最后一个
// 连接离开时，正在执行的 run 继续跑（detach 只是退出观察），只有等待 ask/guard
// 交互的 run 因无人能回复而取消；run 结束后由 Agent 自行将状态切回 idle。
func (m *sessionManager) finishDetach(connID string, result detachResult) {
	if result.sessionID == "" {
		return
	}
	if result.orphaned {
		// 最后一个客户端离开：run 继续执行，不取消（A1）。
		// 等待 ask/guard 交互时无人能回复，取消 run（A2'）。
		if result.waiting && result.agent != nil {
			result.agent.CancelCurrentRun()
		}
	} else if m.onClientDetached != nil {
		m.onClientDetached(connID, result.sessionID)
	}
	if result.idle {
		m.handleDetachedSession(result.sessionID, true)
	}
}

func (m *sessionManager) attachedSession(connID string) (*sessionRuntime, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	id := m.attached[connID]
	if id == "" {
		return nil, "", fmt.Errorf("session_required")
	}
	rt := m.runtime[id]
	if rt == nil {
		return nil, "", fmt.Errorf("session not loaded")
	}
	return rt, id, nil
}

// markCancelling 原子记录并发布取消已被 daemon 接受；newlyMarked=false 表示同一 owner 的重复取消。
func (m *sessionManager) sinksForSession(d *Daemon, sessionID string) []protocol.EventSink {
	connIDs := m.connIDsForSession(sessionID)
	sinks := make([]protocol.EventSink, 0, len(connIDs))
	for _, connID := range connIDs {
		if sink := d.sinkFor(connID, nil); sink != nil {
			sinks = append(sinks, sink)
		}
	}
	return sinks
}

func (m *sessionManager) connIDsForSession(sessionID string) []string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rt := m.runtime[sessionID]
	if rt == nil {
		return nil
	}
	connIDs := make([]string, 0, len(rt.clients))
	for connID := range rt.clients {
		connIDs = append(connIDs, connID)
	}
	return connIDs
}

func (m *sessionManager) steerableRun(connID, runID string) (*sessionRuntime, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	sessionID := m.attached[connID]
	rt := m.runtime[sessionID]
	if sessionID == "" || rt == nil || rt.agent == nil {
		return nil, "", fmt.Errorf("session_required")
	}
	if rt.runOwner != connID || rt.runID == "" || rt.runID != runID || rt.status == sessionIdle || rt.runState == protocol.AgentRunCancelling {
		return nil, "", fmt.Errorf("session_busy")
	}
	if rt.waitingType != "" {
		return nil, "", fmt.Errorf("interaction_pending")
	}
	return rt, sessionID, nil
}

func (m *sessionManager) runOwner(sessionID string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if rt := m.runtime[sessionID]; rt != nil {
		return rt.runOwner
	}
	return ""
}

func (m *sessionManager) setRunOwner(sessionID, connID string) bool {
	m.mu.Lock()
	defer m.mu.Unlock()
	rt := m.runtime[sessionID]
	if rt == nil || !rt.clients[connID] {
		return false
	}
	rt.runOwner = connID
	return true
}

func (m *sessionManager) update(ctx context.Context, connID string, params protocol.SessionUpdateParams) (protocol.SessionSnapshot, error) {
	updateTitle := params.Title != nil
	updateModelRef := params.ModelRef != nil
	title := ""
	modelRef := ""
	if updateTitle {
		title = *params.Title
	}
	if updateModelRef {
		modelRef = strings.TrimSpace(*params.ModelRef)
	}

	m.mu.RLock()
	rt := m.runtime[params.SessionID]
	attached := m.attached[connID] == params.SessionID
	busy := rt != nil && (rt.status != sessionIdle || rt.stateOps > 0)
	m.mu.RUnlock()
	if !attached {
		return protocol.SessionSnapshot{}, fmt.Errorf("session_required")
	}
	if rt == nil {
		return protocol.SessionSnapshot{}, fmt.Errorf("session not loaded")
	}

	// 纯标题更新不读取或重载 working state，运行期间也可安全执行，避免自动命名与首条消息争抢状态操作。
	// 请求在上方确认连接已附着目标会话后即被受理；其后的 detach 不撤销已受理的元数据写入。
	if updateTitle && !updateModelRef {
		if err := m.store.UpdateMetadata(ctx, params.SessionID, title, true, "", false); err != nil {
			return protocol.SessionSnapshot{}, err
		}
		meta, err := m.store.Get(ctx, params.SessionID)
		if err != nil {
			return protocol.SessionSnapshot{}, err
		}
		if meta == nil {
			return protocol.SessionSnapshot{}, fmt.Errorf("session not found")
		}
		return protocol.SessionSnapshot{Session: m.infoFor(*meta)}, nil
	}
	if busy {
		return protocol.SessionSnapshot{}, fmt.Errorf("session_busy")
	}
	m.mu.Lock()
	if current := m.runtime[params.SessionID]; current != rt || m.attached[connID] != params.SessionID || rt.status != sessionIdle || rt.stateOps > 0 {
		m.mu.Unlock()
		return protocol.SessionSnapshot{}, fmt.Errorf("session_busy")
	}
	rt.stateOps++
	m.mu.Unlock()
	defer m.finishStateOp(params.SessionID)

	// 同时修改标题和模型时，先完成模型绑定校验，避免标题先落库而模型被拒绝。
	if updateModelRef {
		if modelRef == "" {
			return protocol.SessionSnapshot{}, fmt.Errorf("model_ref is required")
		}
		if _, err := m.root.BindModel(modelRef); err != nil {
			return protocol.SessionSnapshot{}, err
		}
	}
	// 所有可失败读取都在提交前完成，避免更新已生效却因返回快照读取失败而向调用方报告错误。
	meta, err := m.store.Get(ctx, params.SessionID)
	if err != nil {
		return protocol.SessionSnapshot{}, err
	}
	if meta == nil {
		return protocol.SessionSnapshot{}, fmt.Errorf("session not found")
	}
	rt.stateMu.Lock()
	snap, err := rt.agent.SnapshotState(ctx)
	rt.stateMu.Unlock()
	if err != nil {
		return protocol.SessionSnapshot{}, err
	}
	// 单一事务提交所有元数据；成功后才切换运行时 Agent 的模型引用。
	if err := m.store.UpdateMetadata(ctx, params.SessionID, title, updateTitle, modelRef, updateModelRef); err != nil {
		return protocol.SessionSnapshot{}, err
	}
	if updateTitle {
		meta.Title = strings.TrimSpace(title)
	}
	if updateModelRef {
		meta.ModelRef = modelRef
		rt.agent.SetModelRef(modelRef)
	}
	return m.snapshotForConn(connID, *meta, rt, snap), nil
}

func (m *sessionManager) ensureAttached(connID string) error {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if m.attached[connID] == "" {
		return fmt.Errorf("session_required")
	}
	return nil
}

func (m *sessionManager) isClientAttached(connID, sessionID string) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.attached[connID] == sessionID
}

// withAttachedClients 在持有读锁期间提交等待交互，保证最后一个连接 detach
// 不会在清理 pending 后又留下迟到的 AskUser / GuardConfirm 记录。
func (m *sessionManager) withAttachedClients(sessionID string, fn func()) bool {
	m.mu.RLock()
	defer m.mu.RUnlock()
	rt := m.runtime[sessionID]
	if rt == nil || len(rt.clients) == 0 {
		return false
	}
	fn()
	return true
}

func (m *sessionManager) ensureRunOwner(connID string) (*sessionRuntime, string, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	id := m.attached[connID]
	if id == "" {
		return nil, "", fmt.Errorf("session_required")
	}
	rt := m.runtime[id]
	if rt == nil {
		return nil, "", fmt.Errorf("session not loaded")
	}
	if rt.runOwner != "" && rt.runOwner != connID {
		return nil, "", fmt.Errorf("session_busy")
	}
	return rt, id, nil
}

func (m *sessionManager) finishStateOp(sessionID string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rt := m.runtime[sessionID]; rt != nil && rt.stateOps > 0 {
		m.finishStateOpNoLock(sessionID, rt)
	}
}

func (m *sessionManager) currentRunID(sessionID string) string {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if rt := m.runtime[sessionID]; rt != nil {
		return rt.runID
	}
	return ""
}

// runStartedAt 返回指定 run 的创建时间；run 已切 idle 或 runID 不匹配时返回零值。
// 终态 run.duration_ms 与 current_run.elapsed_ms 都从这里派生，避免各路径各自取起点。
func (m *sessionManager) runStartedAt(sessionID, runID string) time.Time {
	m.mu.RLock()
	defer m.mu.RUnlock()
	if rt := m.runtime[sessionID]; rt != nil && rt.runID == runID {
		return rt.runStartedAt
	}
	return time.Time{}
}

// runStartedAtOrNow 只用于遥测兜底：run 已不存在时返回当前时间，避免 duration_ms 为负。
func (m *sessionManager) runStartedAtOrNow(sessionID, runID string) time.Time {
	if started := m.runStartedAt(sessionID, runID); !started.IsZero() {
		return started
	}
	return time.Now()
}

func (m *sessionManager) runElapsedMs(sessionID, runID string, now time.Time) *int64 {
	started := m.runStartedAt(sessionID, runID)
	if started.IsZero() {
		return nil
	}
	elapsed := now.Sub(started).Milliseconds()
	if elapsed < 0 {
		elapsed = 0
	}
	return &elapsed
}

func (m *sessionManager) setStatus(sessionID string, status sessionStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.setStatusLocked(sessionID, status)
}

// setStatusIfCurrentRun 仅在 runID 仍匹配时恢复状态，避免异步 compact 的收尾
// 覆盖用户取消后立即发起的新 run；检查与设置必须在同一把锁内完成，防止 TOCTOU。
func (m *sessionManager) setStatusIfCurrentRun(sessionID, runID string, status sessionStatus) {
	m.mu.Lock()
	defer m.mu.Unlock()
	rt := m.runtime[sessionID]
	if rt == nil || rt.runID != runID {
		return
	}
	m.setStatusLocked(sessionID, status)
}

// setStatusLocked 在锁内设置 session 状态；调用方必须持有 m.mu。
func (m *sessionManager) setStatusLocked(sessionID string, status sessionStatus) {
	rt := m.runtime[sessionID]
	if rt == nil {
		return
	}
	rt.status = status
	if status != sessionWaiting {
		rt.waitingType = ""
	}
	if status == sessionIdle {
		rt.runOwner = ""
		rt.runID = ""
		rt.runStartedAt = time.Time{}
		rt.runState = ""
		rt.waitingType = ""
		rt.phase = ""
		rt.assistant.Reset()
		rt.reasoning.Reset()
		m.scheduleRuntimeUnloadNoLock(sessionID)
	} else {
		m.invalidateRuntimeUnloadNoLock(sessionID)
	}
}

func (m *sessionManager) setPhase(sessionID string, phase protocol.AgentRunPhase) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rt := m.runtime[sessionID]; rt != nil {
		rt.phase = phase
	}
}

func (m *sessionManager) setWaiting(sessionID string, waitingType protocol.RunWaitingType) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rt := m.runtime[sessionID]; rt != nil {
		m.invalidateRuntimeUnloadNoLock(sessionID)
		rt.status = sessionWaiting
		rt.waitingType = waitingType
	}
}

func (m *sessionManager) appendStream(sessionID, content string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rt := m.runtime[sessionID]; rt != nil {
		rt.assistant.WriteString(content)
	}
}

func (m *sessionManager) appendReasoning(sessionID, content string) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if rt := m.runtime[sessionID]; rt != nil {
		rt.reasoning.WriteString(content)
	}
}

func newSessionRuntime(a *agent.Agent) *sessionRuntime {
	return &sessionRuntime{stateMu: &sync.Mutex{}, agent: a, status: sessionIdle, clients: map[string]bool{}}
}

func (m *sessionManager) infoFor(meta memory.SessionMeta) protocol.SessionInfo {
	m.mu.RLock()
	rt := m.runtime[meta.ID]
	clientCount := 0
	status := sessionIdle
	if rt != nil {
		clientCount = len(rt.clients)
		status = rt.status
	}
	m.mu.RUnlock()
	return protocol.SessionInfo{ID: meta.ID, Title: meta.Title, CWD: meta.CWD, ModelRef: meta.ModelRef, MessageCount: meta.MessageCount, CreatedAt: formatTime(meta.CreatedAt), UpdatedAt: formatTime(meta.UpdatedAt), LastAttachedAt: formatTime(meta.LastAttachedAt), Status: protocol.SessionStatus(status), ClientCount: clientCount}
}

func (m *sessionManager) snapshotForConn(connID string, meta memory.SessionMeta, rt *sessionRuntime, snap agent.SessionSnapshot) protocol.SessionSnapshot {
	messages := make([]protocol.SnapshotMessage, 0, len(snap.Messages))
	for _, msg := range snap.Messages {
		// 工具产出的图片消息不进入展示历史：其引用已在 tool result 中，
		// 以 user 角色展示会让客户端误以为用户发送了图片。
		if msg.Origin == memory.OriginTool && memory.HasImage(msg) {
			continue
		}
		// 展示文本必须包含媒体引用：TextContent 不落库，恢复后只有 Content 可用。
		// 无图消息直接取 Text，避免为整段历史构造投影副本。
		text := msg.Text()
		if memory.HasImage(msg) {
			text = memory.ProjectMessage(msg).Text()
		}
		// 空白只用于过滤无展示内容的非工具消息，诊断正文与结果字节数必须原样保留。
		if strings.TrimSpace(text) == "" && len(msg.ToolCalls) == 0 && msg.Observation == nil && msg.Role != model.RoleTool {
			continue
		}
		item := protocol.SnapshotMessage{Role: string(msg.Role), Content: text, Parts: snapshotParts(msg), ToolCallID: msg.ToolCallID, ToolStatus: msg.ToolStatus, Truncated: msg.Truncated}
		for _, call := range msg.ToolCalls {
			item.ToolCalls = append(item.ToolCalls, protocol.SnapshotToolCall{ID: call.ID, Name: call.Name, Arguments: call.Arguments, Intent: call.Intent})
		}
		if msg.Observation != nil {
			for _, call := range msg.Observation.Calls {
				item.ObservedTools = append(item.ObservedTools, protocol.SnapshotToolLabel{Name: call.Name, Intent: call.Intent, Status: call.Status})
			}
		}
		messages = append(messages, item)
	}
	out := protocol.SessionSnapshot{Session: m.infoFor(meta), Messages: messages, Compacted: snap.Compacted}
	compact := rt.agent.CompactState()
	if compact.ID != "" && (compact.State == "preparing" || compact.State == "ready") {
		p := compactStatePayload(meta.ID, compact)
		out.Compact = &p
	}

	m.mu.RLock()
	if rt != nil && rt.status != sessionIdle {
		runID := rt.runID
		state := rt.runState
		status := rt.status
		phase := rt.phase
		assistantBuffer := rt.assistant.String()
		reasoningBuffer := rt.reasoning.String()
		waitingType := rt.waitingType
		canControl := rt.runOwner != "" && rt.runOwner == connID && rt.runState != protocol.AgentRunCancelling
		// 终态 run 不再增长 elapsed_ms，避免 attach 快照把已结束的 run 显示成仍在计时。
		elapsedMs := int64(0)
		if !rt.runStartedAt.IsZero() && state != protocol.AgentRunDone && state != protocol.AgentRunFailed && state != protocol.AgentRunCancelled {
			elapsedMs = time.Since(rt.runStartedAt).Milliseconds()
		}
		m.mu.RUnlock()

		pending := rt.agent.PendingSteering(runID)
		view := &protocol.CurrentRunView{RunID: runID, State: state, Status: protocol.SessionStatus(status), Phase: phase, AssistantBuffer: assistantBuffer, ReasoningBuffer: reasoningBuffer, WaitingType: waitingType, CanControl: canControl, ElapsedMs: elapsedMs}
		for _, item := range pending {
			view.PendingSteering = append(view.PendingSteering, steeringMessage(item, runID, canControl))
		}
		out.CurrentRun = view
		return out
	}
	m.mu.RUnlock()
	return out
}

// snapshotParts 只在含图片块的消息上返回结构化分片；其余消息走 Content 文本路径。
// 顺序与内容块一致，客户端无需从字符串反解媒体引用。
func snapshotParts(msg memory.Message) []protocol.MessagePart {
	if !memory.HasImage(msg) {
		return nil
	}
	parts := make([]protocol.MessagePart, 0, len(msg.Content))
	for _, block := range msg.Content {
		switch block.Type {
		case model.ContentText:
			if block.Text == "" {
				continue
			}
			parts = append(parts, protocol.MessagePart{Type: "text", Text: block.Text})
		case model.ContentImage:
			if block.Media == nil {
				continue
			}
			ref := block.Media
			parts = append(parts, protocol.MessagePart{Type: "image", Source: protocol.AttachmentRef{Kind: string(ref.Kind), Path: ref.Path, URL: ref.URL, MimeType: ref.MimeType, Name: ref.Name, Size: ref.Size}})
		}
	}
	if len(parts) == 0 {
		return nil
	}
	return parts
}

func (m *sessionManager) cancelAllRuns() {
	m.mu.RLock()
	agents := make([]*agent.Agent, 0, len(m.runtime))
	for _, rt := range m.runtime {
		if rt != nil && rt.agent != nil {
			agents = append(agents, rt.agent)
		}
	}
	m.mu.RUnlock()
	for _, ag := range agents {
		ag.CancelCurrentRun()
	}
}
