package model

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// sessionIDHeader 跟随 Codex 的会话头约定（codex-api 的 build_session_headers）。
// 跨厂商没有标准，但与 Codex 对齐的兼容层覆盖最广；只发一个头，避免上游收到语义重复。
const sessionIDHeader = "session-id"

// SessionScope 从稳定 session ID 派生匿名调用范围，供 Adapter 使用原生缓存或会话优化。
func SessionScope(sessionID string) string {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("suna:model-invocation:v1\x00" + sessionID))
	return hex.EncodeToString(sum[:16])
}
