// plus_first_frame.go — [plus] 首帧过滤钩子。
//
// plus/firstframe 模块启动时注册过滤器；网关在各条 OpenAI 响应路径拿到上游响应后调用
// plusWrapFirstFrameResponse，把 resp.Body 包一层按 SSE 事件/JSON 文档过滤的流，
// 上游原有的扫描、staging、TTFT、usage 解析逻辑完全不用改。
// 没有注册过滤器或开关关闭时直接返回，行为与上游完全一致。
package service

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync/atomic"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/pkg/logger"
	openaiwsv2 "github.com/Wei-Shaw/sub2api/internal/service/openai_ws_v2"
	coderws "github.com/coder/websocket"
	"github.com/gin-gonic/gin"
	"github.com/tidwall/gjson"
	"go.uber.org/zap"
)

const (
	plusPlaceholderOnlyErrorCode = "upstream_placeholder_only"
	plusPlaceholderOnlyMessage   = "Upstream returned only placeholder first-frame output"
)

var errPlusFirstFramePlaceholderOnly = errors.New(plusPlaceholderOnlyMessage)

// PlusFirstFrameFilter 由 plus/firstframe 实现
type PlusFirstFrameFilter interface {
	// Enabled 本次请求是否启用首帧过滤（全局关全关；开时 账号 > 分组 > 全局）
	Enabled(ctx context.Context, groupID int64, accountExtra map[string]any) bool
	NewSession(enabled bool) PlusFirstFrameSession
}

// PlusFirstFrameSession 一次响应的过滤会话
type PlusFirstFrameSession interface {
	// ProcessSSEEvent 处理一条 SSE 事件 payload，返回需要依次下发的 payload；空切片表示整条事件丢弃
	ProcessSSEEvent(eventType string, payload []byte) [][]byte
	// FlushPending 显式取出当前暂存的缓冲内容（仅供单测或显式调用；SSE 读取器在异常或无终态截断 EOF 时不得调用）
	FlushPending() [][]byte
	// ResetTurn 重置单轮 Responses 状态（供长连接多轮异常结束时复位）
	ResetTurn()
	// ProcessNonStream 处理非流式 JSON body
	ProcessNonStream(body []byte) []byte
	// CheckPlaceholderOnlyFailure 检查本轮是否“出现过占位但直到结束都无任何真实输出”，返回是否失败及协议族（"responses" / "chat"）
	CheckPlaceholderOnlyFailure(atEOF bool) (failed bool, protocol string)
	// TakePostFirstTokenPlaceholderCount 取出并清零本轮在真实首字输出后拦截到的新增占位帧计数
	TakePostFirstTokenPlaceholderCount() int
}

type plusFirstFrameFailoverError struct {
	failover *UpstreamFailoverError
}

func (e *plusFirstFrameFailoverError) Error() string { return plusPlaceholderOnlyMessage }
func (e *plusFirstFrameFailoverError) Unwrap() error { return e.failover }

func plusIsFirstFrameFailoverError(err error) bool {
	var target *plusFirstFrameFailoverError
	return errors.As(err, &target)
}

func plusPlaceholderOnlyErrorBody(platform string) []byte {
	if platform == PlatformAnthropic {
		body, err := json.Marshal(map[string]any{
			"type": "error",
			"error": map[string]any{
				"type":    "api_error",
				"message": plusPlaceholderOnlyMessage,
			},
		})
		if err != nil {
			return []byte(`{"type":"error","error":{"type":"api_error","message":"Upstream returned only placeholder first-frame output"}}`)
		}
		return body
	}
	body, err := json.Marshal(map[string]any{
		"error": map[string]any{
			"type":    "upstream_error",
			"code":    plusPlaceholderOnlyErrorCode,
			"message": plusPlaceholderOnlyMessage,
		},
	})
	if err != nil {
		return []byte(`{"error":{"type":"upstream_error","code":"upstream_placeholder_only","message":"Upstream returned only placeholder first-frame output"}}`)
	}
	return body
}

func plusPlaceholderOnlyResponsesFailedPayload() []byte {
	body, err := json.Marshal(map[string]any{
		"type": "response.failed",
		"response": map[string]any{
			"status": "failed",
			"error": map[string]any{
				"type":    "server_error",
				"code":    plusPlaceholderOnlyErrorCode,
				"message": plusPlaceholderOnlyMessage,
			},
		},
	})
	if err != nil {
		return []byte(`{"type":"response.failed","response":{"status":"failed","error":{"type":"server_error","code":"upstream_placeholder_only","message":"Upstream returned only placeholder first-frame output"}}}`)
	}
	return body
}

func plusUpstreamRequestID(resp *http.Response) string {
	if resp == nil || resp.Header == nil {
		return ""
	}
	return strings.TrimSpace(firstNonEmpty(resp.Header.Get("x-request-id"), resp.Header.Get("xai-request-id")))
}

func plusNewPlaceholderOnlyFailoverError(c *gin.Context, account *Account, resp *http.Response) error {
	requestID := plusUpstreamRequestID(resp)
	accountID := int64(0)
	accountName := ""
	platform := PlatformOpenAI
	if account != nil {
		accountID = account.ID
		accountName = account.Name
		if account.Platform != "" {
			platform = account.Platform
		}
	}
	logger.L().Warn("[plus.firstframe] upstream returned only placeholder first-frame output, triggering failover",
		zap.Int64("account_id", accountID),
		zap.String("account_name", accountName),
		zap.String("upstream_request_id", requestID),
	)
	if c != nil {
		setOpsUpstreamError(c, http.StatusBadGateway, plusPlaceholderOnlyMessage, "")
		appendOpsUpstreamError(c, OpsUpstreamErrorEvent{
			ProxyID:            opsUpstreamProxyID(account),
			ProxyName:          opsUpstreamProxyName(account),
			Platform:           platform,
			AccountID:          accountID,
			AccountName:        accountName,
			UpstreamStatusCode: http.StatusBadGateway,
			UpstreamRequestID:  requestID,
			Kind:               "failover",
			Message:            plusPlaceholderOnlyMessage,
		})
	}
	headers := http.Header{}
	if resp != nil && resp.Header != nil {
		headers = resp.Header.Clone()
	}
	if requestID != "" && headers.Get("x-request-id") == "" {
		headers.Set("x-request-id", requestID)
	}
	return &plusFirstFrameFailoverError{
		failover: &UpstreamFailoverError{
			StatusCode:      http.StatusBadGateway,
			ResponseBody:    plusPlaceholderOnlyErrorBody(platform),
			ResponseHeaders: headers,
		},
	}
}

func plusLogPostFirstTokenPlaceholder(account *Account, resp *http.Response, count int) {
	if count <= 0 {
		return
	}
	accountID := int64(0)
	accountName := ""
	if account != nil {
		accountID = account.ID
		accountName = account.Name
	}
	logger.L().Info("[plus.firstframe] intercepted placeholder frame after first real output",
		zap.Int64("account_id", accountID),
		zap.String("account_name", accountName),
		zap.String("upstream_request_id", plusUpstreamRequestID(resp)),
		zap.Int("intercepted_count", count),
	)
}

type plusFirstFrameHolder struct{ f PlusFirstFrameFilter }

var plusFirstFrame atomic.Pointer[plusFirstFrameHolder]

// SetPlusFirstFrameFilter 注册过滤器（plus 模块启动时调用一次）
func SetPlusFirstFrameFilter(f PlusFirstFrameFilter) {
	if f == nil {
		return
	}
	plusFirstFrame.Store(&plusFirstFrameHolder{f: f})
}

func plusFirstFrameFilter() PlusFirstFrameFilter {
	if h := plusFirstFrame.Load(); h != nil {
		return h.f
	}
	return nil
}

// plusWrapFirstFrameResponse 若本次请求开启首帧过滤，按响应类型包装 resp.Body。
// 调用方在拿到上游响应后调用一次；开关关闭或未注册时不做任何事。
func (s *OpenAIGatewayService) plusWrapFirstFrameResponse(ctx context.Context, account *Account, resp *http.Response, ginCtx ...*gin.Context) {
	var cfg *config.Config
	if s != nil {
		cfg = s.cfg
	}
	plusWrapUpstreamFirstFrameResponse(ctx, cfg, account, resp, ginCtx...)
}

// plusWrapFirstFrameResponse Anthropic 网关（GatewayService）首帧过滤入口。
func (s *GatewayService) plusWrapFirstFrameResponse(ctx context.Context, account *Account, resp *http.Response, ginCtx ...*gin.Context) {
	var cfg *config.Config
	if s != nil {
		cfg = s.cfg
	}
	plusWrapUpstreamFirstFrameResponse(ctx, cfg, account, resp, ginCtx...)
}

func plusWrapUpstreamFirstFrameResponse(ctx context.Context, cfg *config.Config, account *Account, resp *http.Response, ginCtx ...*gin.Context) {
	if resp == nil || resp.Body == nil {
		return
	}
	var c *gin.Context
	if len(ginCtx) > 0 {
		c = ginCtx[0]
	}
	if ctx == nil && c != nil && c.Request != nil {
		ctx = c.Request.Context()
	}
	sess := plusNewUpstreamFirstFrameSession(ctx, account)
	if sess == nil {
		return
	}
	if isEventStreamResponse(resp.Header) {
		maxLineSize := defaultMaxLineSize
		if cfg != nil && cfg.Gateway.MaxLineSize > 0 {
			maxLineSize = cfg.Gateway.MaxLineSize
		}
		resp.Body = newPlusFirstFrameSSEBody(resp.Body, sess, maxLineSize, cfg, c, account, resp)
		resp.ContentLength = -1
		resp.Header.Del("Content-Length")
		return
	}
	if strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "json") {
		resp.Body = newPlusFirstFrameJSONBody(resp.Body, sess, resolveUpstreamResponseReadLimit(cfg), c, account, resp)
		resp.ContentLength = -1
		resp.Header.Del("Content-Length")
	}
}

// plusNewFirstFrameSession 按请求上下文与账号判定本次是否开启首帧过滤，并创建会话。
func (s *OpenAIGatewayService) plusNewFirstFrameSession(ctx context.Context, account *Account) PlusFirstFrameSession {
	return plusNewUpstreamFirstFrameSession(ctx, account)
}

func plusNewUpstreamFirstFrameSession(ctx context.Context, account *Account) PlusFirstFrameSession {
	f := plusFirstFrameFilter()
	if f == nil {
		return nil
	}
	var groupID int64
	if ctx != nil {
		if g, ok := ctx.Value(ctxkey.Group).(*Group); ok && g != nil {
			groupID = g.ID
		}
	}
	var extra map[string]any
	if account != nil {
		extra = account.Extra
	}
	if !f.Enabled(ctx, groupID, extra) {
		return nil
	}
	return f.NewSession(true)
}

// plusFilterWSResponsesMessage 过滤单条上游 WebSocket Responses 事件；
// 若本轮仅收到占位事件而无任何真实输出即告结束，返回 errPlusFirstFramePlaceholderOnly 供调用方触发首字前回退/换号。
func plusFilterWSResponsesMessage(sess PlusFirstFrameSession, account *Account, payload []byte) ([][]byte, error) {
	if sess == nil {
		return [][]byte{payload}, nil
	}
	outs := sess.ProcessSSEEvent("", payload)
	if n := sess.TakePostFirstTokenPlaceholderCount(); n > 0 {
		plusLogPostFirstTokenPlaceholder(account, nil, n)
	}
	if failed, _ := sess.CheckPlaceholderOnlyFailure(false); failed {
		accountID := int64(0)
		accountName := ""
		if account != nil {
			accountID = account.ID
			accountName = account.Name
		}
		logger.L().Warn("[plus.firstframe] websocket turn returned only placeholder events without real output, triggering fallback/failover",
			zap.Int64("account_id", accountID),
			zap.String("account_name", accountName),
		)
		sess.ResetTurn()
		return nil, errPlusFirstFramePlaceholderOnly
	}
	return outs, nil
}

// plusFirstFrameFrame 队列里待下发的帧（保留原始帧类型，兼容文本与二进制 JSON 帧）。
type plusFirstFrameFrame struct {
	msgType coderws.MessageType
	payload []byte
}

// plusFirstFrameFrameConn 在 WebSocket 上游→客户端帧读取处过滤 Responses 事件。
type plusFirstFrameFrameConn struct {
	inner   openaiwsv2.FrameConn
	sess    PlusFirstFrameSession
	account *Account
	queue   []plusFirstFrameFrame
}

func (c *plusFirstFrameFrameConn) ReadFrame(ctx context.Context) (coderws.MessageType, []byte, error) {
	if c == nil || c.inner == nil || c.sess == nil {
		if c == nil || c.inner == nil {
			return coderws.MessageText, nil, io.EOF
		}
		return c.inner.ReadFrame(ctx)
	}
	if len(c.queue) > 0 {
		f := c.queue[0]
		c.queue = c.queue[1:]
		return f.msgType, f.payload, nil
	}
	for {
		msgType, payload, err := c.inner.ReadFrame(ctx)
		if err != nil || (msgType != coderws.MessageText && msgType != coderws.MessageBinary) {
			return msgType, payload, err
		}
		typ := strings.TrimSpace(gjson.GetBytes(payload, "type").String())
		if typ == "error" {
			c.sess.ResetTurn()
			return msgType, payload, nil
		}
		if !strings.HasPrefix(typ, "response.") {
			return msgType, payload, nil
		}
		outs, ferr := plusFilterWSResponsesMessage(c.sess, c.account, payload)
		if ferr != nil {
			return msgType, nil, ferr
		}
		if len(outs) == 0 {
			continue
		}
		for _, extra := range outs[1:] {
			c.queue = append(c.queue, plusFirstFrameFrame{msgType: msgType, payload: extra})
		}
		return msgType, outs[0], nil
	}
}

func (c *plusFirstFrameFrameConn) WriteFrame(ctx context.Context, msgType coderws.MessageType, payload []byte) error {
	if c == nil || c.inner == nil {
		return errOpenAIWSConnClosed
	}
	return c.inner.WriteFrame(ctx, msgType, payload)
}

func (c *plusFirstFrameFrameConn) Close() error {
	if c == nil || c.inner == nil {
		return nil
	}
	return c.inner.Close()
}

// plusWrapFirstFrameFrameConn 开启过滤时包装 WebSocket FrameConn；否则原样返回。
func (s *OpenAIGatewayService) plusWrapFirstFrameFrameConn(ctx context.Context, account *Account, inner openaiwsv2.FrameConn) openaiwsv2.FrameConn {
	sess := s.plusNewFirstFrameSession(ctx, account)
	if sess == nil || inner == nil {
		return inner
	}
	return &plusFirstFrameFrameConn{inner: inner, sess: sess, account: account}
}

// plusWrapFirstFrameResponseForGin 供只拿得到 *gin.Context 的路径使用。
func (s *OpenAIGatewayService) plusWrapFirstFrameResponseForGin(c *gin.Context, account *Account, resp *http.Response) {
	if c == nil || c.Request == nil {
		return
	}
	s.plusWrapFirstFrameResponse(c.Request.Context(), account, resp, c)
}

type plusFirstFrameSSEBody struct {
	*io.PipeReader
	src io.Closer
}

func (b *plusFirstFrameSSEBody) Close() error {
	rerr := b.PipeReader.Close()
	serr := b.src.Close()
	if rerr != nil {
		return rerr
	}
	return serr
}

func newPlusFirstFrameSSEBody(
	src io.ReadCloser,
	sess PlusFirstFrameSession,
	maxLineSize int,
	cfg *config.Config,
	ginCtx ...any,
) io.ReadCloser {
	var (
		c       *gin.Context
		account *Account
		resp    *http.Response
	)
	for _, arg := range ginCtx {
		switch v := arg.(type) {
		case *gin.Context:
			c = v
		case *Account:
			account = v
		case *http.Response:
			resp = v
		}
	}
	reader, writer := io.Pipe()
	body := &plusFirstFrameSSEBody{PipeReader: reader, src: src}
	go transformPlusFirstFrameSSE(src, writer, sess, maxLineSize, cfg, c, account, resp)
	return body
}

func transformPlusFirstFrameSSE(
	src io.ReadCloser,
	dst *io.PipeWriter,
	sess PlusFirstFrameSession,
	maxLineSize int,
	cfg *config.Config,
	c *gin.Context,
	account *Account,
	resp *http.Response,
) {
	defer func() { _ = src.Close() }()
	if maxLineSize <= 0 {
		maxLineSize = defaultMaxLineSize
	}
	scanner := bufio.NewScanner(src)
	scanBuf := getSSEScannerBuf64K()
	defer putSSEScannerBuf64K(scanBuf)
	scanner.Buffer(scanBuf[:0], maxLineSize)
	scanner.Split(newBoundedSSESplit(cfg, maxLineSize, nil))
	out := bufio.NewWriterSize(dst, 4*1024)

	writeLine := func(line string) error {
		if _, err := out.WriteString(line); err != nil {
			return err
		}
		return out.WriteByte('\n')
	}

	finishPlaceholderOnly := func(proto string) {
		if proto == "chat" || proto == "anthropic" {
			_ = dst.CloseWithError(plusNewPlaceholderOnlyFailoverError(c, account, resp))
			return
		}
		accountID := int64(0)
		accountName := ""
		if account != nil {
			accountID = account.ID
			accountName = account.Name
		}
		logger.L().Warn("[plus.firstframe] responses stream returned only placeholder events without real output, emitting response.failed for failover",
			zap.Int64("account_id", accountID),
			zap.String("account_name", accountName),
			zap.String("upstream_request_id", plusUpstreamRequestID(resp)),
		)
		payload := plusPlaceholderOnlyResponsesFailedPayload()
		if err := writeLine("event: response.failed"); err != nil {
			_ = dst.CloseWithError(err)
			return
		}
		if err := writeLine("data: " + string(payload)); err != nil {
			_ = dst.CloseWithError(err)
			return
		}
		if err := writeLine(""); err != nil {
			_ = dst.CloseWithError(err)
			return
		}
		if err := out.Flush(); err != nil {
			_ = dst.CloseWithError(err)
			return
		}
		_ = dst.Close()
	}

	type frameLine struct {
		text   string
		data   string
		isData bool
	}
	var frame []frameLine
	abortedPlaceholderProto := ""

	emitFrame := func() error {
		if len(frame) == 0 {
			return nil
		}
		eventType := ""
		hasData := false
		for _, fl := range frame {
			if ev, ok := extractOpenAISSEEventLine(fl.text); ok {
				eventType = strings.TrimSpace(ev)
			}
			if fl.isData {
				hasData = true
			}
		}
		if !hasData {
			for _, fl := range frame {
				if err := writeLine(fl.text); err != nil {
					return err
				}
			}
			if err := writeLine(""); err != nil {
				return err
			}
			frame = frame[:0]
			return out.Flush()
		}

		nonData := make([]string, 0, len(frame))
		outputs := make([][][]byte, 0, 1)
		anyKept := false
		for _, fl := range frame {
			if !fl.isData {
				nonData = append(nonData, fl.text)
				continue
			}
			payloads := sess.ProcessSSEEvent(eventType, []byte(fl.data))
			if n := sess.TakePostFirstTokenPlaceholderCount(); n > 0 {
				plusLogPostFirstTokenPlaceholder(account, resp, n)
			}
			if failed, proto := sess.CheckPlaceholderOnlyFailure(false); failed {
				frame = frame[:0]
				abortedPlaceholderProto = proto
				return nil
			}
			if len(payloads) == 0 {
				continue
			}
			anyKept = true
			outputs = append(outputs, payloads)
		}
		if !anyKept {
			frame = frame[:0]
			return nil
		}
		// 保留非 data / 非 event 行（id、retry 等）；event 行按每个 payload 自身的 type 生成，
		// 因为一次上游事件可能展开成多个不同 event 的事件（如暂存的 response.created + 真实事件）。
		otherNonData := make([]string, 0, len(nonData))
		for _, line := range nonData {
			if _, ok := extractOpenAISSEEventLine(line); ok {
				continue
			}
			otherNonData = append(otherNonData, line)
		}
		wroteOther := false
		for _, payloads := range outputs {
			for _, payload := range payloads {
				if !wroteOther {
					for _, line := range otherNonData {
						if err := writeLine(line); err != nil {
							return err
						}
					}
					wroteOther = true
				}
				evt := strings.TrimSpace(gjson.GetBytes(payload, "type").String())
				if !isTypedSSEEvent(evt) {
					evt = eventType
				}
				if evt != "" && isTypedSSEEvent(evt) {
					if err := writeLine("event: " + evt); err != nil {
						return err
					}
				}
				if err := writeLine("data: " + string(payload)); err != nil {
					return err
				}
				if err := writeLine(""); err != nil {
					return err
				}
			}
		}
		frame = frame[:0]
		return out.Flush()
	}

	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if err := emitFrame(); err != nil {
				_ = dst.CloseWithError(err)
				return
			}
			if abortedPlaceholderProto != "" {
				finishPlaceholderOnly(abortedPlaceholderProto)
				return
			}
			continue
		}
		if data, ok := extractOpenAISSEDataLine(line); ok {
			frame = append(frame, frameLine{text: line, data: data, isData: true})
			continue
		}
		frame = append(frame, frameLine{text: line})
	}
	// 上游读取异常：丢弃残帧与所有尚未等到真实首字的暂存缓冲（prelude / chatPending*），
	// 直接返回读取错误，保证网关不会误判 clientOutputStarted 而丧失首字前换号机会。
	if err := scanner.Err(); err != nil {
		_ = dst.CloseWithError(err)
		return
	}
	// 正常 EOF：仅处理末尾可能缺少尾随空行的最后一帧（如末尾 [DONE] 或终态事件）。
	if err := emitFrame(); err != nil {
		_ = dst.CloseWithError(err)
		return
	}
	if abortedPlaceholderProto != "" {
		finishPlaceholderOnly(abortedPlaceholderProto)
		return
	}
	// 上游发过占位帧但直到干净 EOF 都没有任何真实输出（甚至未发终态即断流）：按失败触发换号。
	// 同时不再在无终态的裸 EOF 处调用 FlushPending() 强刷暂存的空格/空壳/created 帧，
	// 避免把上游中途截断伪装成已输出内容而破坏网关的截断换号检测。
	if failed, proto := sess.CheckPlaceholderOnlyFailure(true); failed {
		finishPlaceholderOnly(proto)
		return
	}
	if err := out.Flush(); err != nil {
		_ = dst.CloseWithError(err)
		return
	}
	_ = dst.Close()
}

func isTypedSSEEvent(eventType string) bool {
	if strings.HasPrefix(eventType, "response") || strings.HasPrefix(eventType, "keepalive") {
		return true
	}
	switch eventType {
	case "message_start", "message_delta", "message_stop",
		"content_block_start", "content_block_delta", "content_block_stop",
		"ping", "error":
		return true
	default:
		return false
	}
}

type plusFirstFrameJSONBody struct {
	io.Reader
	closer io.Closer
}

func (b *plusFirstFrameJSONBody) Close() error {
	if b.closer != nil {
		return b.closer.Close()
	}
	return nil
}

func newPlusFirstFrameJSONBody(
	src io.ReadCloser,
	sess PlusFirstFrameSession,
	maxBytes int64,
	c *gin.Context,
	account *Account,
	resp *http.Response,
) io.ReadCloser {
	if maxBytes <= 0 {
		maxBytes = 64 << 20
	}
	body, err := io.ReadAll(io.LimitReader(src, maxBytes+1))
	if err == nil && int64(len(body)) > maxBytes {
		// 超过上游响应大小上限：原样交回下游（下游的 ReadUpstreamResponseBody 会按原逻辑报超限）
		return &plusFirstFrameJSONBody{Reader: io.MultiReader(bytes.NewReader(body), src), closer: src}
	}
	_ = src.Close()
	if err != nil {
		return &plusFirstFrameJSONBody{Reader: &plusFirstFrameErrReader{err: err}}
	}
	filtered := sess.ProcessNonStream(body)
	if n := sess.TakePostFirstTokenPlaceholderCount(); n > 0 {
		plusLogPostFirstTokenPlaceholder(account, resp, n)
	}
	if failed, _ := sess.CheckPlaceholderOnlyFailure(false); failed {
		return &plusFirstFrameJSONBody{
			Reader: &plusFirstFrameErrReader{err: plusNewPlaceholderOnlyFailoverError(c, account, resp)},
		}
	}
	return &plusFirstFrameJSONBody{Reader: bytes.NewReader(filtered)}
}

type plusFirstFrameErrReader struct{ err error }

func (r *plusFirstFrameErrReader) Read([]byte) (int, error) { return 0, r.err }
