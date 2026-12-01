// web/session_hub_test.go
//
// SSE 订阅 hub 的单元测试：多订阅者 fan-out、无订阅者时 pending 回放、
// 订阅者缓冲满时非阻塞丢弃（不阻塞生产）、RunEventHub 排空 EventCh。
package web

import (
	"context"
	"testing"
	"time"
)

// TestHubFanOut 多个订阅者各自收到全量事件；注销后不再接收。
func TestHubFanOut(t *testing.T) {
	s := NewSession("t", "m")
	a := s.Subscribe()
	b := s.Subscribe()

	s.broadcast(Event{CH: "agent"})
	select {
	case <-a:
	default:
		t.Fatal("subscriber a missing event")
	}
	select {
	case <-b:
	default:
		t.Fatal("subscriber b missing event")
	}

	s.Unsubscribe(a)
	s.broadcast(Event{CH: "agent"})
	select {
	case <-b:
	default:
		t.Fatal("subscriber b missing event after unsubscribe a")
	}
	select {
	case <-a:
		t.Fatal("unsubscribed a should not receive events")
	default:
	}
}

// TestHubPendingReplay 无订阅者时事件入 pending，新订阅者注册时回放。
func TestHubPendingReplay(t *testing.T) {
	s := NewSession("t", "m")
	s.broadcast(Event{CH: "system"})
	s.broadcast(Event{CH: "agent"})

	ch := s.Subscribe()
	for i := 0; i < 2; i++ {
		select {
		case <-ch:
		default:
			t.Fatalf("expected replayed event %d", i)
		}
	}
}

// TestHubNonBlockingDrop 订阅者缓冲满时 broadcast 不阻塞，且缓冲不超过容量。
func TestHubNonBlockingDrop(t *testing.T) {
	s := NewSession("t", "m")
	a := s.Subscribe()
	for i := 0; i < 300; i++ {
		s.broadcast(Event{CH: "agent"}) // 若阻塞则测试超时
	}
	n := 0
drain:
	for {
		select {
		case <-a:
			n++
		default:
			break drain
		}
	}
	if n > 256 {
		t.Fatalf("subscriber buffer overflow: %d", n)
	}
}

// TestRunEventHub hub 持续排空 EventCh 并转发给订阅者。
func TestRunEventHub(t *testing.T) {
	s := NewSession("t", "m")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go s.RunEventHub(ctx)

	ch := s.Subscribe()
	s.EventCh <- Event{CH: "agent"}
	select {
	case <-ch:
	case <-time.After(time.Second):
		t.Fatal("hub did not forward event")
	}
}
