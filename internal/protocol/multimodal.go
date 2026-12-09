package protocol

type MessagePart struct {
	Type string `json:"type"`
	Text string `json:"text,omitempty"`
	// Source 只属于 image 分片；omitzero 避免文本分片带出空的 source 对象，
	// 否则客户端无法用“是否存在 source”区分文本与媒体。
	Source AttachmentRef `json:"source,omitzero"`
}

// AttachmentRef 描述媒体来源。对外协议只接受 path/url/attachment；不接受 base64/blob。
type AttachmentRef struct {
	Kind     string `json:"kind"` // path | url | attachment
	Path     string `json:"path,omitempty"`
	URL      string `json:"url,omitempty"`
	MimeType string `json:"mime_type,omitempty"`
	Name     string `json:"name,omitempty"`
	Size     int64  `json:"size,omitempty"`
}
