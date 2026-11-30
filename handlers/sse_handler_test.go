package handlers

import (
	"bufio"
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestHandleEventsSSE_SurvivesServerWriteTimeout(t *testing.T) {
	origKeepAlive := sseKeepAliveInterval
	origWriteTimeout := sseWriteTimeout
	origBroker := GetGlobalSSEBroker()
	t.Cleanup(func() {
		sseKeepAliveInterval = origKeepAlive
		sseWriteTimeout = origWriteTimeout
		ResetGlobalSSEBroker(origBroker)
	})

	sseKeepAliveInterval = 40 * time.Millisecond
	sseWriteTimeout = 200 * time.Millisecond
	broker := InitGlobalSSEBroker(nil)

	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.GET("/api/events", HandleEventsSSE)

	ts := httptest.NewUnstartedServer(r)
	// 故意设置短 WriteTimeout=150ms，验证 HandleEventsSSE 能清除连接全局写截止时间而不被强杀
	ts.Config.WriteTimeout = 150 * time.Millisecond
	ts.Start()
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL+"/api/events", nil)
	if err != nil {
		t.Fatalf("NewRequestWithContext failed: %v", err)
	}
	resp, err := ts.Client().Do(req)
	if err != nil {
		t.Fatalf("GET /api/events failed: %v", err)
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	lineCh := make(chan string, 64)
	scanErrCh := make(chan error, 1)
	go func() {
		scanner := bufio.NewScanner(resp.Body)
		for scanner.Scan() {
			lineCh <- scanner.Text()
		}
		scanErrCh <- scanner.Err()
		close(lineCh)
	}()

	// 等待超过 ts.Config.WriteTimeout (150ms)，确保至少收到 2 次 keep-alive 心跳且连接仍存活
	time.Sleep(220 * time.Millisecond)

	keepAliveCount := 0
drainLoop:
	for {
		select {
		case line, ok := <-lineCh:
			if !ok {
				t.Fatalf("SSE stream closed prematurely before WriteTimeout check; scanErr=%v", <-scanErrCh)
			}
			if line == ": keep-alive" {
				keepAliveCount++
			}
		default:
			break drainLoop
		}
	}
	if keepAliveCount < 2 {
		t.Fatalf("expected >= 2 keep-alive comments past WriteTimeout, got %d", keepAliveCount)
	}

	// 在 WriteTimeout 已过期后继续广播真实业务事件，应能正常收到
	broker.Broadcast("test.ping", map[string]any{"ok": true})

	gotEvent := false
	gotData := false
	deadline := time.After(time.Second)
	for !(gotEvent && gotData) {
		select {
		case line, ok := <-lineCh:
			if !ok {
				t.Fatalf("SSE stream closed while waiting for test.ping event; scanErr=%v", <-scanErrCh)
			}
			if line == "event: test.ping" {
				gotEvent = true
			}
			if strings.HasPrefix(line, "data:") && strings.Contains(line, `"ok":true`) {
				gotData = true
			}
		case <-deadline:
			t.Fatalf("timed out waiting for test.ping event after WriteTimeout (gotEvent=%v, gotData=%v)", gotEvent, gotData)
		}
	}

	// 取消客户端上下文后流应干净关闭
	cancel()
	select {
	case <-scanErrCh:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for SSE scanner to exit after cancel")
	}
}
