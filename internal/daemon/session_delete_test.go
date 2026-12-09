package daemon

import (
	"context"
	"testing"

	"github.com/alanchenchen/suna/internal/protocol"
)

func TestSessionDeleteBroadcastsRemovalToAllClients(t *testing.T) {
	ctx := context.Background()
	manager := newTestSessionManager(t)
	snapshot, err := manager.create(ctx, "creator", t.TempDir(), "")
	if err != nil {
		t.Fatalf("create error = %v", err)
	}
	// 删除要求目标会话无人 attached，先让创建者离开。
	manager.detach("creator")

	creatorSink := &captureEventSink{}
	deleterSink := &captureEventSink{}
	observerSink := &captureEventSink{}
	d := &Daemon{
		sessions: manager,
		sinks: map[string]protocol.EventSink{
			"creator":  creatorSink,
			"deleter":  deleterSink,
			"observer": observerSink,
		},
	}
	svc := newService(d)
	if _, err := svc.handleSessionDelete(ctx, protocol.Request{ConnID: "deleter", Params: protocol.SessionDeleteParams{SessionID: snapshot.Session.ID}}); err != nil {
		t.Fatalf("delete error = %v", err)
	}
	for name, sink := range map[string]*captureEventSink{"creator": creatorSink, "deleter": deleterSink, "observer": observerSink} {
		if !receivedSessionDeleted(sink.Events(), snapshot.Session.ID) {
			t.Fatalf("%s client did not receive session.deleted: %#v", name, sink.Events())
		}
	}
}

func receivedSessionDeleted(events []protocol.Event, sessionID string) bool {
	for _, event := range events {
		if event.Method != protocol.NotifySessionDeleted {
			continue
		}
		params, ok := event.Params.(protocol.SessionDeletedParams)
		if ok && params.SessionID == sessionID {
			return true
		}
	}
	return false
}
