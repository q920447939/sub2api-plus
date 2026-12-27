//go:build unit

package service

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/tidwall/gjson"
	coderws "github.com/coder/websocket"
)

type captureFirstFrameFilter struct {
	lastGroup   *Group
	lastAccount *Account
	allow       func(g *Group, a *Account) bool
}

func (c *captureFirstFrameFilter) Enabled(_ context.Context, g *Group, a *Account) bool {
	c.lastGroup = g
	c.lastAccount = a
	if c.allow != nil {
		return c.allow(g, a)
	}
	return false
}

func (c *captureFirstFrameFilter) NewSession(_ bool) PlusFirstFrameSession {
	return &fakeFirstFrameSession{}
}

func TestPlusNewUpstreamFirstFrameSessionUsesEffectiveContextGroupAndAccount(t *testing.T) {
	prev := plusFirstFrame.Load()
	t.Cleanup(func() { plusFirstFrame.Store(prev) })

	capFilter := &captureFirstFrameFilter{
		allow: func(g *Group, a *Account) bool {
			return g != nil && g.ID == 202 && a != nil && a.ID == 88
		},
	}
	SetPlusFirstFrameFilter(capFilter)

	// account == nil 时必须安全返回 nil，不触发创建会话
	origGroup := &Group{ID: 101, Platform: PlatformAntigravity}
	ctx := context.WithValue(context.Background(), ctxkey.Group, origGroup)
	if sess := plusNewUpstreamFirstFrameSession(ctx, nil); sess != nil {
		t.Fatal("account 为 nil 时不应创建首帧过滤会话")
	}

	// 原分组 101 未开启，之后触发兜底切组更新 ctxkey.Group 为 202 → 必须按兜底分组 202 判定生效
	acct := &Account{ID: 88, Platform: PlatformAnthropic}
	if sess := plusNewUpstreamFirstFrameSession(ctx, acct); sess != nil {
		t.Fatal("原分组 101 未开启时不应启用首帧过滤")
	}
	fallbackGroup := &Group{ID: 202, Platform: PlatformAnthropic}
	fallbackCtx := context.WithValue(ctx, ctxkey.Group, fallbackGroup)
	if sess := plusNewUpstreamFirstFrameSession(fallbackCtx, acct); sess == nil {
		t.Fatal("兜底切组同步 ctxkey.Group=202 后应按实际执行的兜底分组开启会话")
	}
	if capFilter.lastGroup == nil || capFilter.lastGroup.ID != 202 || capFilter.lastAccount == nil || capFilter.lastAccount.ID != 88 {
		t.Fatalf("传入 Enabled 的分组/账号不符合预期: group=%+v account=%+v", capFilter.lastGroup, capFilter.lastAccount)
	}
}

type fakeFirstFrameSession struct {
	dropPrefix string
	splitAll   bool
	pending    [][]byte
	dropped    int
}

func (f *fakeFirstFrameSession) ProcessSSEEvent(eventType string, payload []byte) [][]byte {
	if f.dropPrefix != "" && strings.HasPrefix(string(payload), f.dropPrefix) {
		f.dropped++
		return nil
	}
	if f.splitAll {
		return [][]byte{payload, []byte("[DONE]")}
	}
	return [][]byte{payload}
}

func (f *fakeFirstFrameSession) FlushPending() [][]byte                             { return f.pending }
func (f *fakeFirstFrameSession) ResetTurn()                                         {}
func (f *fakeFirstFrameSession) ProcessNonStream(body []byte) []byte                { return body }
func (f *fakeFirstFrameSession) CheckPlaceholderOnlyFailure(bool) (bool, string)    { return false, "" }
func (f *fakeFirstFrameSession) TakePostFirstTokenPlaceholderCount() int            { return 0 }

func TestPlusFirstFrameSSEBodyDropsWholeFrame(t *testing.T) {
	input := "event: response.created\n" +
		"data: {\"type\":\"response.created\"}\n\n" +
		"event: response.output_text.delta\n" +
		"data: {\"drop\":true}\n\n" +
		"event: response.completed\n" +
		"data: {\"type\":\"response.completed\"}\n\n"
	sess := &fakeFirstFrameSession{dropPrefix: `{"drop"`}
	body := newPlusFirstFrameSSEBody(io.NopCloser(strings.NewReader(input)), sess, 0, nil)
	out, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read filtered body: %v", err)
	}
	got := string(out)
	if strings.Contains(got, "drop") {
		t.Fatalf("被丢弃事件的数据不应出现: %q", got)
	}
	if strings.Contains(got, "response.output_text.delta") {
		t.Fatalf("被丢弃事件的 event 行也不应残留: %q", got)
	}
	if !strings.Contains(got, "event: response.created") || !strings.Contains(got, "event: response.completed") {
		t.Fatalf("保留事件的 event 行丢失: %q", got)
	}
	if sess.dropped != 1 {
		t.Fatalf("应调用一次丢弃，实际 %d", sess.dropped)
	}
}

func TestPlusFirstFrameSSEBodySplitsPayloadsWithoutLeakingUncommittedPendingAtRawEOF(t *testing.T) {
	input := "data: {\"object\":\"chat.completion.chunk\"}\n\n"
	sess := &fakeFirstFrameSession{splitAll: true, pending: [][]byte{[]byte(`{"pending":true}`)}}
	body := newPlusFirstFrameSSEBody(io.NopCloser(strings.NewReader(input)), sess, 0, nil)
	out, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read filtered body: %v", err)
	}
	got := string(out)
	if strings.Count(got, "data: ") != 2 {
		t.Fatalf("裸 EOF 不应强刷未收到终态信号的 pending 缓冲块，期望仅 2 个拆分事件，实际: %q", got)
	}
	if !strings.Contains(got, "data: [DONE]\n\n") || strings.Contains(got, "pending") {
		t.Fatalf("拆分或未提交缓冲块处理错误: %q", got)
	}
}

func TestPlusFirstFrameSSEBodyEventsFollowPayloadTypes(t *testing.T) {
	input := "event: response.output_item.added\n" +
		"data: {\"trigger\":1}\n\n"
	sess := &splitPayloadSession{
		payloads: [][]byte{
			[]byte(`{"type":"response.created","response":{"id":"resp_x"}}`),
			[]byte(`{"type":"response.in_progress","response":{"id":"resp_x"}}`),
			[]byte(`{"type":"response.output_item.added","output_index":0}`),
		},
	}
	body := newPlusFirstFrameSSEBody(io.NopCloser(strings.NewReader(input)), sess, 0, nil)
	out, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read filtered body: %v", err)
	}
	got := string(out)
	for _, want := range []string{
		"event: response.created\ndata: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_x\"}}\n\n",
		"event: response.in_progress\ndata: {\"type\":\"response.in_progress\",\"response\":{\"id\":\"resp_x\"}}\n\n",
		"event: response.output_item.added\ndata: {\"type\":\"response.output_item.added\",\"output_index\":0}\n\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("缺少期望事件帧 %q，实际: %q", want, got)
		}
	}
	if strings.Count(got, "event: ") != 3 {
		t.Fatalf("应生成 3 个 event 行（created/in_progress/added），实际: %q", got)
	}
}

type errAfterBytesReader struct {
	buf *bytes.Reader
	err error
}

func (r *errAfterBytesReader) Read(p []byte) (int, error) {
	if r.buf.Len() > 0 {
		return r.buf.Read(p)
	}
	return 0, r.err
}

func (r *errAfterBytesReader) Close() error { return nil }

type statefulMockFirstFrameSession struct {
	proto                 string
	sawPlaceholder        bool
	sawReal               bool
	placeholderOnlyFailed bool
	pending               [][]byte
}

func (s *statefulMockFirstFrameSession) ProcessSSEEvent(_ string, payload []byte) [][]byte {
	trimmed := strings.TrimSpace(string(payload))
	if trimmed == "[DONE]" {
		if s.sawPlaceholder && !s.sawReal {
			s.pending = nil
			s.placeholderOnlyFailed = true
			return nil
		}
		out := append([][]byte(nil), s.pending...)
		s.pending = nil
		return append(out, payload)
	}
	if gjson.GetBytes(payload, "choices").Exists() {
		s.proto = "chat"
		if strings.HasPrefix(gjson.GetBytes(payload, "id").String(), "chatcmpl_subfirst_") {
			s.sawPlaceholder = true
			return nil
		}
		content := gjson.GetBytes(payload, "choices.0.delta.content").String()
		finish := gjson.GetBytes(payload, "choices.0.finish_reason").String()
		if content == " " && !s.sawReal && finish == "" {
			s.pending = [][]byte{append([]byte(nil), payload...)}
			return nil
		}
		if content != "" {
			s.sawReal = true
			s.pending = nil
			return [][]byte{payload}
		}
		if finish != "" {
			if s.sawPlaceholder && !s.sawReal {
				s.pending = nil
				s.placeholderOnlyFailed = true
				return nil
			}
			out := append([][]byte(nil), s.pending...)
			s.pending = nil
			return append(out, payload)
		}
		return nil
	}
	typ := gjson.GetBytes(payload, "type").String()
	switch typ {
	case "message_start", "content_block_start", "content_block_delta", "content_block_stop", "message_delta", "message_stop", "ping":
		s.proto = "anthropic"
		if typ == "message_start" {
			if strings.HasPrefix(gjson.GetBytes(payload, "message.id").String(), "msg_synthetic_") {
				s.sawPlaceholder = true
			}
			s.pending = [][]byte{append([]byte(nil), payload...)}
			return nil
		}
		if gjson.GetBytes(payload, "content_block.sub2api_placeholder").Bool() {
			s.sawPlaceholder = true
			return nil
		}
		if typ == "message_delta" || typ == "message_stop" {
			if s.sawPlaceholder && !s.sawReal {
				s.pending = nil
				s.placeholderOnlyFailed = true
				return nil
			}
			out := append([][]byte(nil), s.pending...)
			s.pending = nil
			return append(out, payload)
		}
		s.sawReal = true
		out := append([][]byte(nil), s.pending...)
		s.pending = nil
		return append(out, payload)
	}
	s.proto = "responses"
	if typ == "response.created" {
		s.pending = [][]byte{append([]byte(nil), payload...)}
		return nil
	}
	if gjson.GetBytes(payload, "item.sub2api_placeholder").Bool() {
		s.sawPlaceholder = true
		return nil
	}
	if typ == "response.completed" {
		if s.sawPlaceholder && !s.sawReal {
			s.pending = nil
			s.placeholderOnlyFailed = true
			return nil
		}
		out := append([][]byte(nil), s.pending...)
		s.pending = nil
		return append(out, payload)
	}
	s.sawReal = true
	out := append([][]byte(nil), s.pending...)
	s.pending = nil
	return append(out, payload)
}

func (s *statefulMockFirstFrameSession) FlushPending() [][]byte {
	out := s.pending
	s.pending = nil
	return out
}

func (s *statefulMockFirstFrameSession) ResetTurn() {
	s.sawPlaceholder = false
	s.sawReal = false
	s.placeholderOnlyFailed = false
	s.pending = nil
}

func (s *statefulMockFirstFrameSession) ProcessNonStream(body []byte) []byte {
	if gjson.GetBytes(body, "sub2api_placeholder").Bool() {
		s.proto = "chat"
		s.sawPlaceholder = true
		s.placeholderOnlyFailed = true
	}
	return body
}

func (s *statefulMockFirstFrameSession) CheckPlaceholderOnlyFailure(atEOF bool) (bool, string) {
	if atEOF && s.sawPlaceholder && !s.sawReal {
		s.placeholderOnlyFailed = true
	}
	if !s.placeholderOnlyFailed {
		return false, ""
	}
	if s.proto == "" {
		return true, "responses"
	}
	return true, s.proto
}

func (s *statefulMockFirstFrameSession) TakePostFirstTokenPlaceholderCount() int { return 0 }

func TestPlusFirstFrameSSEBodyDiscardsPendingAndPartialFrameOnReadError(t *testing.T) {
	// Codex P1-1 回归：上游先发了暂存帧（response.created 或 chat 空格/空壳），随后流读取报错（含半截未结束帧），
	// 严禁把暂存帧或半截帧写进下游，必须 0 字节输出并原样返回读取错误，保留网关首字前换号重试机会。
	cases := []struct {
		name string
		raw  string
	}{
		{
			name: "responses_created_then_read_err",
			raw: "event: response.created\n" +
				"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\",\"output\":[]}}\n\n" +
				"event: response.output_text.delta\n" +
				"data: {\"type\":\"response.output_text.delta\",\"delta\":\"half\"",
		},
		{
			name: "chat_space_then_read_err",
			raw: "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\" \"}}]}\n\n" +
				"data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"content\":\"half\"}}]}",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := &errAfterBytesReader{
				buf: bytes.NewReader([]byte(tc.raw)),
				err: io.ErrUnexpectedEOF,
			}
			body := newPlusFirstFrameSSEBody(src, &statefulMockFirstFrameSession{}, 0, nil)
			out, err := io.ReadAll(body)
			if !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatalf("应返回底层读取错误 io.ErrUnexpectedEOF，实际 err=%v out=%q", err, string(out))
			}
			if len(out) != 0 {
				t.Fatalf("流异常路径不得向下游泄露任何暂存或半截帧（否则会置位 clientOutputStarted 破坏换号），实际收到: %q", string(out))
			}
		})
	}
}

func TestPlusFirstFrameSSEBodyDoesNotFlushUncommittedPendingOnTruncatedEOF(t *testing.T) {
	// 干净 EOF 但未出现任何终态信号（截断流）：不得强刷暂存的空格/created，保持 0 字节以便下游截断检测触发换号。
	raw := "data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"index\":0,\"delta\":{\"role\":\"assistant\",\"content\":\" \"}}]}\n\n"
	body := newPlusFirstFrameSSEBody(io.NopCloser(strings.NewReader(raw)), &statefulMockFirstFrameSession{}, 0, nil)
	out, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("unexpected err: %v", err)
	}
	if len(out) != 0 {
		t.Fatalf("无终态截断流不应刷出缓冲空格块，实际收到: %q", string(out))
	}

	// 合法单空格流（带 [DONE]，即便无尾随空行）仍正常刷出空格 + [DONE]。
	legit := raw + "data: [DONE]"
	bodyOK := newPlusFirstFrameSSEBody(io.NopCloser(strings.NewReader(legit)), &statefulMockFirstFrameSession{}, 0, nil)
	outOK, err := io.ReadAll(bodyOK)
	if err != nil {
		t.Fatalf("legit stream err: %v", err)
	}
	if !strings.Contains(string(outOK), `"content":" "`) || !strings.Contains(string(outOK), "data: [DONE]\n\n") {
		t.Fatalf("合法单空格流应保留空格与 [DONE]，实际: %q", string(outOK))
	}
}

func TestPlusFirstFramePlaceholderOnlyTriggersFailoverAcrossTransports(t *testing.T) {
	acct := &Account{ID: 42, Name: "spoof-acct", Platform: PlatformOpenAI}
	resp := &http.Response{Header: http.Header{"X-Request-Id": []string{"req_spoof_1"}}}

	// 1. Responses SSE：仅发占位 + response.completed(output:[], usage>0) → 不发 created，直接下发 response.failed 供所有 Responses 流式/转换链路触发换号
	respSSE := "event: response.created\n" +
		"data: {\"type\":\"response.created\",\"response\":{\"id\":\"resp_1\",\"output\":[]}}\n\n" +
		"event: response.output_item.added\n" +
		"data: {\"type\":\"response.output_item.added\",\"output_index\":0,\"item\":{\"id\":\"msg_subfirst_1\",\"type\":\"message\",\"sub2api_placeholder\":true}}\n\n" +
		"event: response.completed\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"id\":\"resp_1\",\"output\":[{\"id\":\"msg_subfirst_1\",\"sub2api_placeholder\":true}],\"usage\":{\"input_tokens\":10,\"output_tokens\":1}}}\n\n"
	rBody := newPlusFirstFrameSSEBody(io.NopCloser(strings.NewReader(respSSE)), &statefulMockFirstFrameSession{}, 0, nil, acct, resp)
	rOut, err := io.ReadAll(rBody)
	if err != nil {
		t.Fatalf("responses SSE placeholder-only should emit response.failed event, got err: %v", err)
	}
	if strings.Contains(string(rOut), "response.created") || !strings.Contains(string(rOut), "event: response.failed") || !strings.Contains(string(rOut), plusPlaceholderOnlyErrorCode) {
		t.Fatalf("responses SSE 仅占位时应丢弃 created 并输出 response.failed，实际: %q", string(rOut))
	}

	// 2. Chat SSE：仅发占位 + finish_reason=stop + [DONE] → 0 字节输出并返回 *UpstreamFailoverError
	chatSSE := "data: {\"id\":\"chatcmpl_subfirst_1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"delta\":{\"role\":\"assistant\",\"content\":\" \"}}]}\n\n" +
		"data: {\"id\":\"chatcmpl-1\",\"object\":\"chat.completion.chunk\",\"choices\":[{\"delta\":{},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":8,\"completion_tokens\":1}}\n\n" +
		"data: [DONE]\n\n"
	cBody := newPlusFirstFrameSSEBody(io.NopCloser(strings.NewReader(chatSSE)), &statefulMockFirstFrameSession{}, 0, nil, acct, resp)
	cOut, cErr := io.ReadAll(cBody)
	if len(cOut) != 0 {
		t.Fatalf("chat SSE 仅占位时必须 0 字节输出，实际: %q", string(cOut))
	}
	var foErr *UpstreamFailoverError
	if !plusIsFirstFrameFailoverError(cErr) || !errors.As(cErr, &foErr) || foErr.StatusCode != http.StatusBadGateway {
		t.Fatalf("chat SSE 仅占位时应返回 *UpstreamFailoverError(502)，实际: %T %v", cErr, cErr)
	}

	// 3. Non-stream JSON：仅含占位 choice/item → 返回 *UpstreamFailoverError
	jsonRaw := `{"id":"chatcmpl-x","object":"chat.completion","sub2api_placeholder":true,"choices":[{"index":0,"message":{"role":"assistant","content":" "},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`
	jBody := newPlusFirstFrameJSONBody(io.NopCloser(strings.NewReader(jsonRaw)), &statefulMockFirstFrameSession{}, 1<<20, nil, acct, resp)
	jOut, jErr := io.ReadAll(jBody)
	if len(jOut) != 0 || !plusIsFirstFrameFailoverError(jErr) || !errors.As(jErr, &foErr) {
		t.Fatalf("非流式 JSON 仅占位时应 0 字节并返回 *UpstreamFailoverError，实际 out=%q err=%v", string(jOut), jErr)
	}

	// 4. WebSocket FrameConn：仅发占位 + response.completed → 首字前返回 errPlusFirstFramePlaceholderOnly 触发回退/换号
	wsInner := &fakeFrameConn{frames: []fakeWSFrame{
		{coderws.MessageText, []byte(`{"type":"response.created","response":{"id":"resp_ws_1","output":[]}}`)},
		{coderws.MessageText, []byte(`{"type":"response.output_item.added","output_index":0,"item":{"id":"msg_subfirst_1","type":"message","sub2api_placeholder":true}}`)},
		{coderws.MessageText, []byte(`{"type":"response.completed","response":{"id":"resp_ws_1","output":[{"id":"msg_subfirst_1","sub2api_placeholder":true}]}}`)},
	}}
	wsConn := &plusFirstFrameFrameConn{inner: wsInner, sess: &statefulMockFirstFrameSession{}, account: acct}
	_, wsPayload, wsErr := wsConn.ReadFrame(context.Background())
	if !errors.Is(wsErr, errPlusFirstFramePlaceholderOnly) || len(wsPayload) != 0 {
		t.Fatalf("WS 仅占位时应在首字前返回 errPlusFirstFramePlaceholderOnly，实际 payload=%s err=%v", wsPayload, wsErr)
	}

	// 5. Anthropic (/v1/messages) SSE：仅发占位 + message_delta/message_stop → 0 字节输出并返回 Anthropic 风格 *UpstreamFailoverError(502)
	anthAcct := &Account{ID: 77, Name: "anth-spoof", Platform: PlatformAnthropic}
	anthSSE := "event: message_start\n" +
		"data: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_synthetic_1\",\"type\":\"message\",\"role\":\"assistant\",\"content\":[]}}\n\n" +
		"event: content_block_start\n" +
		"data: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\" \",\"sub2api_placeholder\":true}}\n\n" +
		"event: message_delta\n" +
		"data: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":1}}\n\n" +
		"event: message_stop\n" +
		"data: {\"type\":\"message_stop\"}\n\n"
	aBody := newPlusFirstFrameSSEBody(io.NopCloser(strings.NewReader(anthSSE)), &statefulMockFirstFrameSession{}, 0, nil, anthAcct, resp)
	aOut, aErr := io.ReadAll(aBody)
	if len(aOut) != 0 {
		t.Fatalf("Anthropic SSE 仅占位时必须 0 字节输出以保留换号窗口，实际: %q", string(aOut))
	}
	var anthFoErr *UpstreamFailoverError
	if !plusIsFirstFrameFailoverError(aErr) || !errors.As(aErr, &anthFoErr) || anthFoErr.StatusCode != http.StatusBadGateway {
		t.Fatalf("Anthropic SSE 仅占位时应返回 *UpstreamFailoverError(502)，实际: %T %v", aErr, aErr)
	}
	if gjson.GetBytes(anthFoErr.ResponseBody, "type").String() != "error" || gjson.GetBytes(anthFoErr.ResponseBody, "error.type").String() != "api_error" {
		t.Fatalf("Anthropic 耗尽换号回退体应为 Anthropic error 信封，实际: %s", anthFoErr.ResponseBody)
	}
}

func TestPlusFirstFrameSSEBodyEmitsAnthropicEventLines(t *testing.T) {
	input := "event: content_block_delta\n" +
		"data: {\"trigger\":1}\n\n"
	sess := &splitPayloadSession{
		payloads: [][]byte{
			[]byte(`{"type":"message_start","message":{"id":"msg_01"}}`),
			[]byte(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`),
			[]byte(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}`),
		},
	}
	body := newPlusFirstFrameSSEBody(io.NopCloser(strings.NewReader(input)), sess, 0, nil)
	out, err := io.ReadAll(body)
	if err != nil {
		t.Fatalf("read filtered anthropic sse: %v", err)
	}
	got := string(out)
	for _, want := range []string{
		"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_01\"}}\n\n",
		"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\n",
		"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Hello\"}}\n\n",
	} {
		if !strings.Contains(got, want) {
			t.Fatalf("Anthropic 暂存帧展开时缺少对应 event 行 %q，实际: %q", want, got)
		}
	}
}

type splitPayloadSession struct {
	payloads [][]byte
	asked    bool
}

func (s *splitPayloadSession) ProcessSSEEvent(string, []byte) [][]byte {
	if s.asked {
		return nil
	}
	s.asked = true
	return s.payloads
}
func (s *splitPayloadSession) FlushPending() [][]byte                          { return nil }
func (s *splitPayloadSession) ResetTurn()                                      {}
func (s *splitPayloadSession) ProcessNonStream(b []byte) []byte                { return b }
func (s *splitPayloadSession) CheckPlaceholderOnlyFailure(bool) (bool, string) { return false, "" }
func (s *splitPayloadSession) TakePostFirstTokenPlaceholderCount() int         { return 0 }

type fakeFrameConn struct {
	frames []fakeWSFrame
	idx    int
}

type fakeWSFrame struct {
	msgType coderws.MessageType
	payload []byte
}

func (f *fakeFrameConn) ReadFrame(context.Context) (coderws.MessageType, []byte, error) {
	if f.idx >= len(f.frames) {
		return coderws.MessageText, nil, io.EOF
	}
	fr := f.frames[f.idx]
	f.idx++
	return fr.msgType, fr.payload, nil
}
func (f *fakeFrameConn) WriteFrame(context.Context, coderws.MessageType, []byte) error { return nil }
func (f *fakeFrameConn) Close() error                                                  { return nil }

func TestPlusFirstFrameFrameConnFiltersBinaryAndQueuesExtras(t *testing.T) {
	inner := &fakeFrameConn{frames: []fakeWSFrame{
		{coderws.MessageBinary, []byte(`{"type":"response.created","response":{"id":"resp_1"}}`)},
		{coderws.MessageBinary, []byte(`{"type":"response.output_text.delta","delta":"a"}`)},
		{coderws.MessageBinary, []byte(`{"type":"response.output_text.delta","delta":"b"}`)},
	}}
	sess := &queueSession{outs: [][]byte{
		[]byte(`{"type":"response.created","response":{"id":"resp_1"}}`),
		[]byte(`{"type":"response.output_item.added","output_index":0}`),
	}}
	conn := &plusFirstFrameFrameConn{inner: inner, sess: sess}
	ctx := context.Background()

	// 第一帧收到两个 payload：先返回第一个，第二个排队。
	mt, payload, err := conn.ReadFrame(ctx)
	if err != nil || mt != coderws.MessageBinary || !strings.Contains(string(payload), "response.created") {
		t.Fatalf("第一帧错误: mt=%v payload=%s err=%v", mt, payload, err)
	}
	// 第二帧来自队列，不读取内层。
	mt, payload, err = conn.ReadFrame(ctx)
	if err != nil || mt != coderws.MessageBinary || !strings.Contains(string(payload), "response.output_item.added") {
		t.Fatalf("队列帧错误: mt=%v payload=%s err=%v", mt, payload, err)
	}
	// 第三帧回到内层：binary JSON 帧也经过过滤并保留帧类型。
	mt, payload, err = conn.ReadFrame(ctx)
	if err != nil || mt != coderws.MessageBinary || !strings.Contains(string(payload), `"delta":"a"`) {
		t.Fatalf("二进制帧过滤/透传错误: mt=%v payload=%s err=%v", mt, payload, err)
	}
	if inner.idx != 2 {
		t.Fatalf("应只读取内层两帧，实际 %d", inner.idx)
	}
}

type queueSession struct {
	outs       [][]byte
	resetCount int
}

func (s *queueSession) ProcessSSEEvent(_ string, payload []byte) [][]byte {
	if len(s.outs) > 0 {
		out := s.outs
		s.outs = nil
		return out
	}
	if strings.Contains(string(payload), "response.") {
		return [][]byte{payload}
	}
	return nil
}
func (s *queueSession) FlushPending() [][]byte                          { return nil }
func (s *queueSession) ResetTurn()                                      { s.resetCount++ }
func (s *queueSession) ProcessNonStream(b []byte) []byte                { return b }
func (s *queueSession) CheckPlaceholderOnlyFailure(bool) (bool, string) { return false, "" }
func (s *queueSession) TakePostFirstTokenPlaceholderCount() int         { return 0 }

func TestPlusFirstFrameFrameConnResetsTurnOnErrorEvent(t *testing.T) {
	inner := &fakeFrameConn{frames: []fakeWSFrame{
		{coderws.MessageText, []byte(`{"type":"error","error":{"message":"upstream err"}}`)},
		{coderws.MessageText, []byte(`{"type":"response.created","response":{"id":"resp_2"}}`)},
	}}
	sess := &queueSession{}
	conn := &plusFirstFrameFrameConn{inner: inner, sess: sess}
	ctx := context.Background()

	mt, payload, err := conn.ReadFrame(ctx)
	if err != nil || mt != coderws.MessageText || !strings.Contains(string(payload), `"type":"error"`) {
		t.Fatalf("error 帧应原样返回: mt=%v payload=%s err=%v", mt, payload, err)
	}
	if sess.resetCount != 1 {
		t.Fatalf("收到 error 帧应触发 ResetTurn 一次，实际 %d", sess.resetCount)
	}
	mt, payload, err = conn.ReadFrame(ctx)
	if err != nil || mt != coderws.MessageText || !strings.Contains(string(payload), `"resp_2"`) {
		t.Fatalf("下一轮 response.created 应正常返回: mt=%v payload=%s err=%v", mt, payload, err)
	}
}
