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

// promptCacheNamespace 把协议、端点和模型混入命名空间，避免同一会话在不同模型或上游之间共用缓存分片。
func promptCacheNamespace(protocol, baseURL, modelID string) string {
	sum := sha256.Sum256([]byte("suna:" + protocol + ":v1\x00" + baseURL + "\x00" + modelID))
	return hex.EncodeToString(sum[:16])
}

// promptCacheKey 生成缓存路由键。除会话外还区分 purpose：主链路、Guard、Skill 审查和压缩的
// system 前缀互不重叠，共用分片只会让真正可复用的前缀失配。
func promptCacheKey(namespace, scope, purpose string) string {
	if namespace == "" || scope == "" || purpose == "" {
		return ""
	}
	sum := sha256.Sum256([]byte("suna:prompt-cache:v1\x00" + namespace + "\x00" + scope + "\x00" + purpose))
	return "suna-" + hex.EncodeToString(sum[:16])
}
