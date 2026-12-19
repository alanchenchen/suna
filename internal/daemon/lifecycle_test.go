package daemon

import (
	"context"
	"testing"
	"time"

	"github.com/alanchenchen/suna/internal/protocol"
)

type lifecycleTestTransport struct {
	info protocol.TransportInfo
}

func (t lifecycleTestTransport) Name() string                                  { return "test" }
func (t lifecycleTestTransport) Mount(context.Context, protocol.Service) error { return nil }
func (t lifecycleTestTransport) Close(context.Context) error                   { return nil }
func (t lifecycleTestTransport) ConnectionCount() int                          { return 0 }
func (t lifecycleTestTransport) Info() protocol.TransportInfo                  { return t.info }

func TestLifecycleStopsAfterIdleExitGrace(t *testing.T) {
	stopCtx, stopCancel := context.WithCancel(context.Background())
	watchCtx, watchCancel := context.WithCancel(context.Background())
	defer watchCancel()

	d := &Daemon{sinks: make(map[string]protocol.EventSink), cancelFn: stopCancel, transports: []protocol.Transport{lifecycleTestTransport{info: protocol.TransportInfo{Retention: protocol.RetentionIdleExit, IdleTimeout: 20 * time.Millisecond}}}}
	go NewLifecycle(d).Watch(watchCtx)

	select {
	case <-stopCtx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("daemon did not stop after no-client grace")
	}
}

func TestLifecycleKeepsDaemonWhenClientReconnects(t *testing.T) {
	stopCtx, stopCancel := context.WithCancel(context.Background())
	watchCtx, watchCancel := context.WithCancel(context.Background())
	defer watchCancel()

	d := &Daemon{sinks: make(map[string]protocol.EventSink), cancelFn: stopCancel, transports: []protocol.Transport{lifecycleTestTransport{info: protocol.TransportInfo{Retention: protocol.RetentionIdleExit, IdleTimeout: 100 * time.Millisecond}}}}
	go NewLifecycle(d).Watch(watchCtx)

	time.Sleep(20 * time.Millisecond)
	d.addConnection("client", nil)
	defer d.removeConnection("client")

	select {
	case <-stopCtx.Done():
		t.Fatal("daemon stopped while a client was connected")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestLifecycleStopsClientBoundWithoutClient(t *testing.T) {
	stopCtx, stopCancel := context.WithCancel(context.Background())
	watchCtx, watchCancel := context.WithCancel(context.Background())
	defer watchCancel()

	d := &Daemon{sinks: make(map[string]protocol.EventSink), cancelFn: stopCancel, transports: []protocol.Transport{lifecycleTestTransport{info: protocol.TransportInfo{Retention: protocol.RetentionClientBound}}}}
	go NewLifecycle(d).Watch(watchCtx)

	select {
	case <-stopCtx.Done():
	case <-time.After(time.Second):
		t.Fatal("daemon did not stop after client-bound disconnect")
	}
}

func TestLifecycleKeepsPersistentTransport(t *testing.T) {
	stopCtx, stopCancel := context.WithCancel(context.Background())
	watchCtx, watchCancel := context.WithCancel(context.Background())
	defer watchCancel()

	d := &Daemon{sinks: make(map[string]protocol.EventSink), cancelFn: stopCancel, transports: []protocol.Transport{lifecycleTestTransport{info: protocol.TransportInfo{Retention: protocol.RetentionPersistent}}}}
	go NewLifecycle(d).Watch(watchCtx)

	select {
	case <-stopCtx.Done():
		t.Fatal("daemon stopped with persistent transport")
	case <-time.After(200 * time.Millisecond):
	}
}

func TestLifecycleKeepsDaemonWhileRunActive(t *testing.T) {
	ctx := context.Background()
	manager := newTestSessionManager(t)
	snap, err := manager.create(ctx, "client-a", t.TempDir(), "")
	if err != nil {
		t.Fatalf("create error = %v", err)
	}
	if _, _, _, err := manager.beginRun("client-a"); err != nil {
		t.Fatalf("beginRun error = %v", err)
	}

	stopCtx, stopCancel := context.WithCancel(context.Background())
	watchCtx, watchCancel := context.WithCancel(context.Background())
	defer watchCancel()

	d := &Daemon{sessions: manager, sinks: make(map[string]protocol.EventSink), cancelFn: stopCancel, transports: []protocol.Transport{lifecycleTestTransport{info: protocol.TransportInfo{Retention: protocol.RetentionIdleExit, IdleTimeout: 20 * time.Millisecond}}}}
	go NewLifecycle(d).Watch(watchCtx)

	// run 在跑时，即使所有 transport 断开，daemon 也必须常驻：
	// detach 不取消 run，run 跑完前退出会丢失任务结果。
	select {
	case <-stopCtx.Done():
		t.Fatal("daemon stopped while a run was active")
	case <-time.After(200 * time.Millisecond):
	}

	// run 结束后，daemon 在宽限期后正常退出。
	manager.setStatus(snap.Session.ID, sessionIdle)
	select {
	case <-stopCtx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("daemon did not stop after run finished")
	}
}

func TestLifecycleDoesNotKeepDaemonForWaitingRun(t *testing.T) {
	ctx := context.Background()
	manager := newTestSessionManager(t)
	snap, err := manager.create(ctx, "client-a", t.TempDir(), "")
	if err != nil {
		t.Fatalf("create error = %v", err)
	}
	if _, _, _, err := manager.beginRun("client-a"); err != nil {
		t.Fatalf("beginRun error = %v", err)
	}
	manager.setStatus(snap.Session.ID, sessionWaiting)

	stopCtx, stopCancel := context.WithCancel(context.Background())
	watchCtx, watchCancel := context.WithCancel(context.Background())
	defer watchCancel()

	d := &Daemon{sessions: manager, sinks: make(map[string]protocol.EventSink), cancelFn: stopCancel, transports: []protocol.Transport{lifecycleTestTransport{info: protocol.TransportInfo{Retention: protocol.RetentionIdleExit, IdleTimeout: 20 * time.Millisecond}}}}
	go NewLifecycle(d).Watch(watchCtx)

	// waiting 需要用户回复才能推进，不阻塞 daemon 退出；退出路径会统一取消该 run。
	select {
	case <-stopCtx.Done():
	case <-time.After(2 * time.Second):
		t.Fatal("daemon did not stop while only waiting run remained")
	}
}
