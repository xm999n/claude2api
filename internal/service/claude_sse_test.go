package service

import (
	"strings"
	"testing"
)

// 上游返回 200 但流里没有任何正文时，parseCompletionSSE 不报错；
// 调用方必须自己把它当成失败，否则客户端会收到一个空的助手回复，
// 表现为「发了消息没有任何回复」。
func TestParseCompletionSSEEmitsNothingForEmptyStream(t *testing.T) {
	streams := map[string]string{
		"只有心跳":             "event: ping\ndata: {\"type\":\"ping\"}\n\n",
		"空响应体":             "",
		"只有 message_start": "event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"model\":\"claude-sonnet-5\"}}\n\n",
	}
	for name, body := range streams {
		t.Run(name, func(t *testing.T) {
			emitted := false
			err := parseCompletionSSE(strings.NewReader(body), func(s string) {
				if s != "" {
					emitted = true
				}
			})
			if err != nil {
				t.Fatalf("不应解析失败: %v", err)
			}
			if emitted {
				t.Fatal("空流不应产生任何输出")
			}
		})
	}
}

// 有正文的流必须正常回调，避免把「正常回复」误判成空回复。
func TestParseCompletionSSEEmitsTextDelta(t *testing.T) {
	body := "event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}\n\n"
	var got strings.Builder
	if err := parseCompletionSSE(strings.NewReader(body), func(s string) { got.WriteString(s) }); err != nil {
		t.Fatalf("解析失败: %v", err)
	}
	if got.String() != "OK" {
		t.Fatalf("期望 OK，实际 %q", got.String())
	}
}

// 上游错误事件必须冒泡成 error，而不是被当成空回复吞掉。
func TestParseCompletionSSESurfacesUpstreamError(t *testing.T) {
	body := "event: error\ndata: {\"type\":\"error\",\"error\":{\"message\":\"overloaded\"}}\n\n"
	err := parseCompletionSSE(strings.NewReader(body), nil)
	if err == nil {
		t.Fatal("上游 error 事件必须返回错误")
	}
	if !strings.Contains(err.Error(), "overloaded") {
		t.Fatalf("错误信息应包含上游原因，实际 %v", err)
	}
}
