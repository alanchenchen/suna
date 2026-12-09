package daemon

import (
	"reflect"
	"testing"

	"github.com/alanchenchen/suna/internal/agent"
	"github.com/alanchenchen/suna/internal/memory"
	"github.com/alanchenchen/suna/internal/model"
	"github.com/alanchenchen/suna/internal/protocol"
)

func TestSnapshotExposesStructuredPartsAndHidesToolImages(t *testing.T) {
	image := model.MediaRef{Kind: model.MediaAttachment, Name: "shot.png", Path: "/attachments/session/shot.png", MimeType: "image/png", Size: 2048}
	userImage := memory.Message{Role: model.RoleUser, Origin: memory.OriginUser, Content: []model.ContentBlock{
		{Type: model.ContentText, Text: "look"},
		{Type: model.ContentImage, Media: &image},
		{Type: model.ContentText, Text: "then explain"},
	}}
	toolImage := memory.Message{Role: model.RoleUser, Origin: memory.OriginTool, Content: []model.ContentBlock{{Type: model.ContentImage, Media: &image}}}
	imageOnly := memory.Message{Role: model.RoleUser, Origin: memory.OriginUser, Content: []model.ContentBlock{{Type: model.ContentImage, Media: &image}}}

	m := &sessionManager{runtime: map[string]*sessionRuntime{}}
	rt := newSessionRuntime(&agent.Agent{})
	snapshot := m.snapshotForConn("observer", memory.SessionMeta{ID: "session"}, rt, agent.SessionSnapshot{Messages: []memory.Message{userImage, toolImage, imageOnly}})
	if len(snapshot.Messages) != 2 {
		t.Fatalf("snapshot messages = %d, want tool image dropped", len(snapshot.Messages))
	}

	wantParts := []protocol.MessagePart{
		{Type: "text", Text: "look"},
		{Type: "image", Source: protocol.AttachmentRef{Kind: "attachment", Path: image.Path, MimeType: "image/png", Name: "shot.png", Size: 2048}},
		{Type: "text", Text: "then explain"},
	}
	if got := snapshot.Messages[0].Parts; !reflect.DeepEqual(got, wantParts) {
		t.Fatalf("parts = %#v, want %#v", got, wantParts)
	}
	// Content 仍保留完整媒体引用文本，供不解析 Parts 的客户端直接渲染。
	if got := snapshot.Messages[0].Content; got != "look\n[image: shot.png, image/png, 2.0KB, source=attachment:shot.png]\nthen explain" {
		t.Fatalf("content = %q", got)
	}
	// 纯图片消息不能因为 Text() 为空被丢弃。
	if len(snapshot.Messages[1].Parts) != 1 || snapshot.Messages[1].Parts[0].Type != "image" {
		t.Fatalf("image-only parts = %#v", snapshot.Messages[1].Parts)
	}
}
