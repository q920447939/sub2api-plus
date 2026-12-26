package firstframe

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync/atomic"
	"time"

	"github.com/tidwall/gjson"
	"github.com/tidwall/sjson"
)

const (
	ProtocolResponses = "responses"
	ProtocolChat      = "chat"
	ProtocolAnthropic = "anthropic"
)

// Session 一次上游响应的首帧过滤状态机。enabled=false 时所有方法原样放行。
type Session struct {
	enabled  bool
	protocol string

	// responses 流式状态
	placeholderItems map[string]bool
	droppedIndexes   map[int]bool
	seq              int
	hasSeq           bool
	responseID       string
	fakeMode         bool
	createdSent      bool     // 已收到 response.created（含暂存/已下发），后续重复 created 丢弃
	createdReal      bool     // createdSent 时暂存的 created 是否携带真实 id
	prelude          [][]byte // 暂存的 response.created / in_progress 等元事件（已分配 sequence_number）
	completedSeen    bool
	responsesSawReal bool // 本轮 responses 是否已出现真实输出事件或非占位 output item

	placeholderItem            bool // 会话累计是否出现过占位 item/chunk（供 SawPlaceholder/日志查询）
	turnPlaceholder            bool // 本轮响应是否出现过占位/伪造事件
	placeholderOnlyFailed      bool // 本轮响应是否“仅出现占位/伪造事件，无任何真实输出”
	postFirstTokenPlaceholders int  // 首字（真实输出开始）后拦截到的新增占位帧数

	// chat 流式状态：缓冲首个可能为占位的单个空格 content、前置 role/meta 与空壳心跳块
	chatPending      []byte // 被缓冲的单个空格 chunk（完整 payload）
	chatPendingMeta  []byte // 缓冲期间暂存的 role/meta chunk（去掉 content 后的 payload）
	chatPendingEmpty []byte // 缓冲期间暂存的无 role 空壳 chunk（如 delta:{"content":""}）
	chatPendingText  string
	chatSawReal      bool

	// anthropic (/v1/messages) 流式状态：暂存 message_start 与疑似占位的首个空/单空格块，直到真实内容到达
	anthropicMessageID          string
	anthropicMessageStartSeen   bool
	anthropicMessageStartReal   bool
	anthropicPrelude            [][]byte
	anthropicPendingBlock       [][]byte // 原样暂存的首块（用于合法纯单空格/空回复在终态原样补发）
	anthropicPendingStartClean  []byte   // 清洗掉占位初值后的 content_block_start（真实增量到达时补发）
	anthropicPendingRawIdx      int
	anthropicPendingRemappedIdx int
	anthropicPendingClosed      bool
	anthropicPendingHasSpace    bool
	anthropicDroppedBlocks      map[int]bool
	anthropicSawReal            bool
	anthropicCompletedSeen      bool
}

// NewSession 创建过滤会话。enabled 由开关判定层给出。
func NewSession(enabled bool) *Session {
	return &Session{
		enabled:                enabled,
		placeholderItems:       map[string]bool{},
		droppedIndexes:         map[int]bool{},
		anthropicDroppedBlocks: map[int]bool{},
		seq:                    -1,
	}
}

func (s *Session) Enabled() bool { return s != nil && s.enabled }

// SawPlaceholder 本次响应是否出现过占位/伪造事件。
func (s *Session) SawPlaceholder() bool { return s != nil && s.placeholderItem }

// PlaceholderOnlyFailed 本轮响应是否在出现占位/伪造事件后直到结束都未产生任何真实输出。
func (s *Session) PlaceholderOnlyFailed() bool { return s != nil && s.placeholderOnlyFailed }

// CheckPlaceholderOnlyFailure 检查本轮是否因“仅占位无真实输出”应当按上游失败换号。
// atEOF=true 用于上游流未发终态事件即干净关闭（如发完占位帧直接断流）的兜底判定。
func (s *Session) CheckPlaceholderOnlyFailure(atEOF bool) (bool, string) {
	if s == nil || !s.enabled {
		return false, ""
	}
	if atEOF && !s.placeholderOnlyFailed && s.turnPlaceholder && !s.responsesSawReal && !s.chatSawReal && !s.anthropicSawReal {
		s.dropChatPending()
		s.dropAnthropicPending()
		s.prelude = nil
		s.anthropicPrelude = nil
		s.placeholderOnlyFailed = true
	}
	if !s.placeholderOnlyFailed {
		return false, ""
	}
	proto := s.protocol
	if proto == "" {
		proto = ProtocolResponses
	}
	return true, proto
}

// TakePostFirstTokenPlaceholderCount 取出并清零本轮在真实首字输出后拦截到的新增占位帧计数。
func (s *Session) TakePostFirstTokenPlaceholderCount() int {
	if s == nil {
		return 0
	}
	n := s.postFirstTokenPlaceholders
	s.postFirstTokenPlaceholders = 0
	return n
}

func (s *Session) notePlaceholder(alreadyCounted bool) {
	s.placeholderItem = true
	s.turnPlaceholder = true
	if !alreadyCounted && (s.responsesSawReal || s.chatSawReal || s.anthropicSawReal) {
		s.postFirstTokenPlaceholders++
	}
}

// ─── responses 流式 ──────────────────────────────────────────────────────────

// ProcessResponsesEvent 处理一条 responses SSE 事件，返回需要依次下发的 payload（nil 表示丢弃）。
// 元事件（response.created / response.in_progress）会先暂存到 prelude，直到第一条真实事件到达
// 时再冠在最前面一起放出，这样既能让转换链路用真实首字时间计算 TTFT，也能在收到真实
// response.created 时用真实 id 覆盖暂存帧，避免首尾 id 撕裂。
func (s *Session) ProcessResponsesEvent(eventType string, payload []byte) [][]byte {
	if s == nil || !s.enabled || len(payload) == 0 || !gjson.ValidBytes(payload) {
		return [][]byte{payload}
	}
	s.protocol = ProtocolResponses
	eventType = strings.TrimSpace(eventType)
	if eventType == "" {
		eventType = gjson.GetBytes(payload, "type").String()
	}
	if eventType == "error" {
		// 裸 error 事件：丢弃尚未下发的 prelude（不阻塞网关首字前换号重试），并重置轮次状态供 WS 下一轮复用。
		s.resetTurn()
		return [][]byte{payload}
	}
	out := payload

	// 假音频帧：占位/伪造上下文中丢弃（allincoding 在空 id created 后发假静音帧）。
	if eventType == "response.audio.delta" && s.fakeMode {
		s.notePlaceholder(false)
		return nil
	}
	if eventType == "response.queued" && s.fakeMode {
		return nil
	}

	// response.created：暂存到 prelude（不立即下发）。
	// 空 id / synthetic id 视为伪造：不能直接丢弃（下游转 Anthropic 需要它来发 message_start），
	// 先换成本次流内稳定的非空 id 暂存；若之后收到携带真实 id 的 response.created，则用真实帧覆盖。
	if eventType == "response.created" {
		if s.completedSeen {
			// 多轮（WS 长连接）：上一轮结束后新的 response.created 属于新一轮，重置状态。
			s.resetTurn()
		}
		id := strings.TrimSpace(gjson.GetBytes(payload, "response.id").String())
		if strings.HasPrefix(id, "resp_synthetic_") {
			s.notePlaceholder(false)
		}
		if s.createdSent {
			// 只有暂存帧还在时才允许用真实 created 覆盖；已放行后的重复 created 一律丢弃。
			if !s.createdReal && !isFakeResponseID(id) && len(s.prelude) > 0 && gjson.GetBytes(s.prelude[0], "type").String() == "response.created" {
				s.replacePreludeCreated(out)
			}
			return nil
		}
		if isFakeResponseID(id) {
			s.fakeMode = true
			if s.responseID == "" {
				s.responseID = newSyntheticResponseID()
			}
			if updated, err := sjson.SetBytes(out, "response.id", s.responseID); err == nil {
				out = updated
			}
		} else {
			s.responseID = id
			s.createdReal = true
		}
		s.createdSent = true
		s.prelude = append(s.prelude, append([]byte(nil), s.rewriteCommon(out)...))
		return nil
	}

	// in_progress / queued 同属元事件：prelude 尚未放行时一并暂存（伪造 id 的伪造帧直接丢弃）。
	if eventType == "response.in_progress" || eventType == "response.queued" {
		if strings.HasPrefix(strings.TrimSpace(payloadResponseID(payload)), "resp_synthetic_") {
			s.notePlaceholder(false)
		}
		if len(s.prelude) > 0 && s.createdSent && !s.completedSeen {
			if s.fakeMode && isFakeResponseID(payloadResponseID(payload)) {
				return nil
			}
			s.prelude = append(s.prelude, append([]byte(nil), s.rewriteCommon(out)...))
			return nil
		}
		if isFakeResponseID(payloadResponseID(payload)) {
			return nil
		}
	}

	// 识别占位 item。
	itemID := responsesItemID(payload)
	idx, hasIdx := responsesOutputIndex(payload)
	if isPlaceholderPayload(payload, itemID) {
		alreadyCounted := itemID != "" && s.placeholderItems[itemID]
		s.notePlaceholder(alreadyCounted)
		if itemID != "" {
			s.placeholderItems[itemID] = true
		}
		if hasIdx {
			s.droppedIndexes[idx] = true
		}
		return nil
	}
	if itemID != "" && s.placeholderItems[itemID] {
		return nil
	}

	// 丢弃与已识别占位 index 绑定但无 item_id 的事件（兜底）。
	if hasIdx && s.droppedIndexes[idx] && itemID == "" {
		return nil
	}

	// 记录真实 response id（非伪造；含覆盖此前生成的 resp_plus_* 占位 id）。
	if id := payloadResponseID(payload); id != "" && !isFakeResponseID(id) {
		if s.responseID == "" || isFakeResponseID(s.responseID) {
			s.responseID = id
		}
	}

	// 重排 output_index。
	if hasIdx {
		newIdx := s.remapIndex(idx)
		if newIdx != idx {
			if updated, err := sjson.SetBytes(out, "output_index", newIdx); err == nil {
				out = updated
			}
		}
	}

	// 终态/聚合事件：清理 response.output 里的占位 item（含用户取消 response.cancelled / response.canceled）。
	isTerminal := eventType == "response.completed" || eventType == "response.done" ||
		eventType == "response.incomplete" || eventType == "response.failed" ||
		eventType == "response.cancelled" || eventType == "response.canceled"
	if isTerminal {
		out = s.filterCompletedOutput(out)
		if output := gjson.GetBytes(out, "response.output"); output.IsArray() && len(output.Array()) > 0 {
			s.responsesSawReal = true
		}
		if (eventType == "response.completed" || eventType == "response.done" || eventType == "response.incomplete") &&
			s.turnPlaceholder && !s.responsesSawReal {
			// 上游发过占位帧但直到终态都没有任何真实输出：丢弃暂存的 prelude 并标记失败，交给网关换号重试。
			s.prelude = nil
			s.completedSeen = true
			s.placeholderOnlyFailed = true
			return nil
		}
	} else if !isResponsesMetaEvent(eventType) {
		s.responsesSawReal = true
	}
	out = s.rewriteResponseID(out)
	out = s.rewriteCommon(out)

	outs := s.flushPrelude()
	outs = append(outs, append([]byte(nil), out...))
	if isTerminal {
		s.completedSeen = true
	}
	return outs
}

// replacePreludeCreated 用携带真实 id 的 response.created 覆盖暂存帧（沿用原 sequence_number）。
func (s *Session) replacePreludeCreated(out []byte) {
	id := strings.TrimSpace(gjson.GetBytes(out, "response.id").String())
	s.fakeMode = false
	s.createdReal = true
	s.responseID = id
	entry := out
	if len(s.prelude) > 0 {
		if oldSeq := gjson.GetBytes(s.prelude[0], "sequence_number"); oldSeq.Exists() && gjson.GetBytes(entry, "sequence_number").Exists() {
			if updated, err := sjson.SetBytes(entry, "sequence_number", oldSeq.Int()); err == nil {
				entry = updated
			}
		}
		s.prelude[0] = append([]byte(nil), entry...)
		return
	}
	s.prelude = append(s.prelude, append([]byte(nil), entry...))
}

// flushPrelude 取出暂存的元事件（created / in_progress 等），按最终 responseID 改写后返回。
func (s *Session) flushPrelude() [][]byte {
	if len(s.prelude) == 0 {
		return nil
	}
	out := make([][]byte, 0, len(s.prelude))
	for _, p := range s.prelude {
		out = append(out, append([]byte(nil), s.rewriteResponseID(p)...))
	}
	s.prelude = nil
	return out
}

// ResetTurn 重置单轮 Responses 状态（供长连接多轮异常结束时显式复位）。
func (s *Session) ResetTurn() {
	if s == nil {
		return
	}
	s.resetTurn()
}

func (s *Session) resetTurn() {
	s.placeholderItems = map[string]bool{}
	s.droppedIndexes = map[int]bool{}
	s.seq = -1
	s.hasSeq = false
	s.responseID = ""
	s.fakeMode = false
	s.createdSent = false
	s.createdReal = false
	s.prelude = nil
	s.completedSeen = false
	s.responsesSawReal = false
	s.turnPlaceholder = false
	s.placeholderOnlyFailed = false
	s.postFirstTokenPlaceholders = 0
	s.dropChatPending()
	s.chatSawReal = false
	s.anthropicMessageID = ""
	s.anthropicMessageStartSeen = false
	s.anthropicMessageStartReal = false
	s.anthropicPrelude = nil
	s.dropAnthropicPending()
	s.anthropicDroppedBlocks = map[int]bool{}
	s.anthropicSawReal = false
	s.anthropicCompletedSeen = false
}

func isResponsesMetaEvent(eventType string) bool {
	return eventType == "response.created" ||
		eventType == "response.in_progress" ||
		eventType == "response.queued" ||
		strings.HasPrefix(eventType, "keepalive")
}

func (s *Session) rewriteCommon(payload []byte) []byte {
	if s == nil || !s.enabled {
		return payload
	}
	out := payload
	// 只对上游原本带 sequence_number 的事件重新连续编号。
	if gjson.GetBytes(payload, "sequence_number").Exists() {
		s.hasSeq = true
		s.seq++
		if updated, err := sjson.SetBytes(out, "sequence_number", s.seq); err == nil {
			out = updated
		}
	}
	return out
}

func (s *Session) remapIndex(idx int) int {
	if len(s.droppedIndexes) == 0 {
		return idx
	}
	shift := 0
	for dropped := range s.droppedIndexes {
		if dropped < idx {
			shift++
		}
	}
	return idx - shift
}

func (s *Session) filterCompletedOutput(payload []byte) []byte {
	output := gjson.GetBytes(payload, "response.output")
	if !output.Exists() || !output.IsArray() {
		return payload
	}
	kept := make([]json.RawMessage, 0, len(output.Array()))
	changed := false
	for _, item := range output.Array() {
		id := item.Get("id").String()
		if isPlaceholderItem(id) || isPlaceholderPayload([]byte(item.Raw), id) {
			alreadyCounted := id != "" && s.placeholderItems[id]
			s.notePlaceholder(alreadyCounted)
			if id != "" {
				s.placeholderItems[id] = true
			}
			changed = true
			continue
		}
		kept = append(kept, json.RawMessage(item.Raw))
	}
	if !changed {
		return payload
	}
	encoded, err := json.Marshal(kept)
	if err != nil {
		return payload
	}
	if updated, err := sjson.SetRawBytes(payload, "response.output", encoded); err == nil {
		return updated
	}
	return payload
}

func (s *Session) rewriteResponseID(payload []byte) []byte {
	if s.responseID == "" {
		return payload
	}
	respID := gjson.GetBytes(payload, "response.id")
	if !respID.Exists() || !isFakeResponseID(respID.String()) {
		return payload
	}
	if updated, err := sjson.SetBytes(payload, "response.id", s.responseID); err == nil {
		return updated
	}
	return payload
}

func responsesItemID(payload []byte) string {
	if v := gjson.GetBytes(payload, "item_id").String(); v != "" {
		return v
	}
	if v := gjson.GetBytes(payload, "item.id").String(); v != "" {
		return v
	}
	return ""
}

func responsesOutputIndex(payload []byte) (int, bool) {
	v := gjson.GetBytes(payload, "output_index")
	if !v.Exists() || v.Type != gjson.Number {
		return 0, false
	}
	return int(v.Int()), true
}

func payloadResponseID(payload []byte) string {
	if v := gjson.GetBytes(payload, "response.id").String(); v != "" {
		return v
	}
	if v := gjson.GetBytes(payload, "response_id").String(); v != "" {
		return v
	}
	return ""
}

func isFakeResponseID(id string) bool {
	id = strings.TrimSpace(id)
	return id == "" || strings.HasPrefix(id, "resp_synthetic_") || strings.HasPrefix(id, "resp_plus_")
}

var syntheticResponseSeq atomic.Uint64

// newSyntheticResponseID 为伪造 response.created 生成一个本次流内稳定、非空的 id。
func newSyntheticResponseID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "resp_plus_" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("resp_plus_%x_%x", time.Now().UnixNano(), syntheticResponseSeq.Add(1))
}

func isPlaceholderPayload(payload []byte, itemID string) bool {
	if gjson.GetBytes(payload, "sub2api_placeholder").Bool() ||
		gjson.GetBytes(payload, "item.sub2api_placeholder").Bool() {
		return true
	}
	if gjson.GetBytes(payload, "synthetic").Bool() ||
		gjson.GetBytes(payload, "item.synthetic").Bool() {
		return true
	}
	if itemID != "" && isPlaceholderItem(itemID) {
		return true
	}
	if id := gjson.GetBytes(payload, "item.id").String(); id != "" && isPlaceholderItem(id) {
		return true
	}
	return false
}

func isPlaceholderItem(id string) bool {
	return strings.HasPrefix(id, "msg_subfirst_") ||
		strings.HasPrefix(id, "msg_synthetic_") ||
		strings.HasPrefix(id, "item_subfirst_")
}

// ─── chat/completions 流式 ───────────────────────────────────────────────────

// ProcessChatChunk 处理一条 chat.completion.chunk。返回需要下发的事件 payload 列表（空表示丢弃）。
// 首个 content 恰为单个空格时先缓冲（疑似占位）；role 等元信息也一并暂存，等首个真实
// content / tool_calls 到达时再一并放出（避免 role 块提前下发把首字耗时刷成伪造的几毫秒）；
// 若一直等不到真实内容，流结束时再作为合法空格回复放行。
func (s *Session) ProcessChatChunk(payload []byte) [][]byte {
	if s == nil || !s.enabled || len(payload) == 0 || !gjson.ValidBytes(payload) {
		return [][]byte{payload}
	}
	s.protocol = ProtocolChat
	if isChatPlaceholderPayload(payload) {
		s.notePlaceholder(false)
		return nil
	}

	hasUsage := gjson.GetBytes(payload, "usage").IsObject()
	choices := gjson.GetBytes(payload, "choices")
	if !choices.Exists() || !choices.IsArray() || len(choices.Array()) == 0 {
		if s.turnPlaceholder && !s.chatSawReal {
			s.dropChatPending()
			s.placeholderOnlyFailed = true
			return nil
		}
		// usage 等收尾 chunk：若还缓冲着空白块/role，先放行再发它。
		outs := s.releaseChatPendingForEnd()
		return append(outs, payload)
	}

	choice := choices.Array()[0]
	delta := choice.Get("delta")
	content := delta.Get("content")
	finish := choice.Get("finish_reason")
	hasFinish := finish.Exists() && finish.Type == gjson.String && finish.String() != ""

	// 非 content 的真实增量（tool_calls / function_call / refusal / reasoning 等）：
	// 一旦出现，说明缓冲的空格不是完整回复，丢弃空格缓冲、保留 role 元信息后放行当前块。
	if hasNonContentDelta(delta) {
		return s.releaseChatReal(payload)
	}

	if content.Exists() && content.Type == gjson.String {
		text := content.String()
		if text != "" && !s.chatSawReal {
			if text == " " {
				if hasFinish || hasUsage {
					if s.turnPlaceholder {
						s.dropChatPending()
						s.placeholderOnlyFailed = true
						return nil
					}
					if chatDeltaRole(payload) == "" {
						if role := chatDeltaRole(s.chatPendingMeta); role != "" {
							if updated, err := sjson.SetBytes(payload, "choices.0.delta.role", role); err == nil {
								payload = updated
							}
						}
					}
					s.dropChatPending()
					s.chatSawReal = true
					return [][]byte{payload}
				}
				// 单个空格：疑似占位。整块先缓冲；role 等元信息也暂存，不提前下发。
				s.chatPending = append([]byte(nil), payload...)
				s.chatPendingText = text
				s.stashChatMeta(payload)
				return nil
			}
			// 真实内容（含缩进等非单个空白）：丢弃之前缓冲的占位空格，带上 role 元信息一起下发。
			return s.releaseChatReal(payload)
		}
	}

	if hasFinish || (hasUsage && !s.chatSawReal) {
		if s.turnPlaceholder && !s.chatSawReal {
			s.dropChatPending()
			s.placeholderOnlyFailed = true
			return nil
		}
		// 终态/用量收尾 chunk：若未出现过显式占位标记且一直没等到其他文本，缓冲的单个空格就是合法完整回复，放行后再发终态。
		outs := s.releaseChatPendingForEnd()
		return append(outs, payload)
	}
	if s.chatSawReal {
		return [][]byte{payload}
	}
	// 无内容的元信息 chunk（如单独的 role chunk）：暂存到 chatPendingMeta，等真实内容一起放出。
	if s.stashChatMeta(payload) {
		return nil
	}
	// 既无文本/工具增量、又无 role/logprobs/finish_reason 的空壳帧（如 delta:{"content":""} 或 delta:{}）：
	// 部分中转站用它抢刷首字，先暂存首帧而不立即下发；后续有真实内容则丢弃，正常终态仍无内容再原样补发。
	if len(s.chatPendingEmpty) == 0 {
		s.chatPendingEmpty = append([]byte(nil), payload...)
	}
	return nil
}

func hasNonContentDelta(delta gjson.Result) bool {
	if !delta.Exists() || !delta.IsObject() {
		return false
	}
	found := false
	delta.ForEach(func(key, value gjson.Result) bool {
		k := key.String()
		if k == "content" || k == "role" {
			return true
		}
		if value.Type != gjson.Null {
			found = true
			return false
		}
		return true
	})
	return found
}

func chatChunkHasMeaningfulMeta(payload []byte) bool {
	delta := gjson.GetBytes(payload, "choices.0.delta")
	if delta.Exists() && delta.IsObject() && len(delta.Map()) > 0 {
		return true
	}
	if finish := gjson.GetBytes(payload, "choices.0.finish_reason"); finish.Exists() && finish.Type == gjson.String && finish.String() != "" {
		return true
	}
	if lp := gjson.GetBytes(payload, "choices.0.logprobs"); lp.Exists() && lp.Type != gjson.Null {
		return true
	}
	return false
}

// stashChatMeta 把 payload 去掉 content 后的 role/meta 字段暂存到 chatPendingMeta。
// 返回 true 表示已缓存（调用方不应立即下发该 chunk）。
func (s *Session) stashChatMeta(payload []byte) bool {
	meta := payload
	if updated, err := sjson.DeleteBytes(meta, "choices.0.delta.content"); err == nil {
		meta = updated
	}
	if !chatChunkHasMeaningfulMeta(meta) {
		return false
	}
	// 已有且不含 role 的 meta 保留不覆盖（例如先收到 role-only 块，再收到无 role 的空格块）。
	if len(s.chatPendingMeta) > 0 && !gjson.GetBytes(meta, "choices.0.delta.role").Exists() {
		return true
	}
	s.chatPendingMeta = append([]byte(nil), meta...)
	return true
}

func chatDeltaRole(payload []byte) string {
	role := gjson.GetBytes(payload, "choices.0.delta.role")
	if role.Exists() && role.Type == gjson.String {
		return role.String()
	}
	return ""
}

// releaseChatReal 首个真实增量到达：先放行暂存的 role/meta 块，再放行当前真实块；占位空格丢弃。
func (s *Session) releaseChatReal(payload []byte) [][]byte {
	s.chatSawReal = true
	var outs [][]byte
	if len(s.chatPendingMeta) > 0 {
		outs = append(outs, append([]byte(nil), s.chatPendingMeta...))
	}
	if len(outs) == 0 && len(s.chatPending) > 0 {
		// 没有单独 meta 时，把待定块里的 role 并入当前真实块，避免丢失 role。
		if role := chatDeltaRole(s.chatPending); role != "" && chatDeltaRole(payload) == "" {
			if updated, err := sjson.SetBytes(payload, "choices.0.delta.role", role); err == nil {
				payload = updated
			}
		}
	}
	s.dropChatPending()
	return append(outs, payload)
}

// releaseChatPendingForEnd 流结束/终态/收尾 chunk 前调用：若一直没等到真实内容，
// 把缓冲的 role 与单个空格作为合法回复放行。
func (s *Session) releaseChatPendingForEnd() [][]byte {
	if s.chatSawReal {
		s.dropChatPending()
		return nil
	}
	var outs [][]byte
	if len(s.chatPending) > 0 {
		pending := append([]byte(nil), s.chatPending...)
		if chatDeltaRole(pending) == "" {
			if role := chatDeltaRole(s.chatPendingMeta); role != "" {
				if updated, err := sjson.SetBytes(pending, "choices.0.delta.role", role); err == nil {
					pending = updated
				}
			}
		}
		outs = append(outs, pending)
	} else if len(s.chatPendingMeta) > 0 {
		outs = append(outs, append([]byte(nil), s.chatPendingMeta...))
	} else if len(s.chatPendingEmpty) > 0 {
		outs = append(outs, append([]byte(nil), s.chatPendingEmpty...))
	}
	s.dropChatPending()
	return outs
}

func (s *Session) dropChatPending() {
	s.chatPending = nil
	s.chatPendingMeta = nil
	s.chatPendingEmpty = nil
	s.chatPendingText = ""
}

// FlushChatPending 在流结束或终态 chunk 前调用：若缓冲的空白块一直没等到真实内容，返回它（合法空格回复）。
func (s *Session) FlushChatPending() [][]byte {
	if s == nil || !s.enabled {
		return nil
	}
	return s.releaseChatPendingForEnd()
}

// ─── anthropic (/v1/messages) 流式 ───────────────────────────────────────────

// ProcessAnthropicEvent 处理一条 Anthropic Messages SSE 事件，返回需要依次下发的 payload（nil 表示丢弃）。
// message_start 与首个疑似占位的空/单空格 content_block 会暂存到第一条真实输出到达时再一并放出，
// 既保证网关按真实首字记录 first_token_ms 并保留首字前换号窗口，也能剔除抢首字的假 block 并重排后续 index。
func (s *Session) ProcessAnthropicEvent(eventType string, payload []byte) [][]byte {
	if s == nil || !s.enabled || len(payload) == 0 || !gjson.ValidBytes(payload) {
		return [][]byte{payload}
	}
	s.protocol = ProtocolAnthropic
	eventType = strings.TrimSpace(eventType)
	if eventType == "" {
		eventType = strings.TrimSpace(gjson.GetBytes(payload, "type").String())
	}

	switch eventType {
	case "ping":
		if !s.anthropicSawReal {
			return nil
		}
		return [][]byte{payload}

	case "error":
		// 首字前遇到流内 error：丢弃尚未下发的 message_start / pending block，让网关走未提交响应的换号重试。
		s.resetTurn()
		return [][]byte{payload}

	case "message_start":
		if s.anthropicCompletedSeen {
			s.resetTurn()
			s.protocol = ProtocolAnthropic
		}
		out := payload
		id := strings.TrimSpace(gjson.GetBytes(payload, "message.id").String())
		hasExplicitPlaceholder := isAnthropicPlaceholderPayload(payload)
		if hasExplicitPlaceholder {
			s.notePlaceholder(false)
			out = stripAnthropicPlaceholderFlags(out)
		}
		if s.anthropicMessageStartSeen {
			if !s.anthropicMessageStartReal && !isFakeAnthropicMessageID(id) && len(s.anthropicPrelude) > 0 {
				s.anthropicMessageStartReal = true
				s.anthropicMessageID = id
				s.anthropicPrelude[0] = append([]byte(nil), out...)
			}
			return nil
		}
		if isFakeAnthropicMessageID(id) {
			if s.anthropicMessageID == "" {
				s.anthropicMessageID = newSyntheticAnthropicMessageID()
			}
			if updated, err := sjson.SetBytes(out, "message.id", s.anthropicMessageID); err == nil {
				out = updated
			}
		} else {
			s.anthropicMessageID = id
			s.anthropicMessageStartReal = true
		}
		s.anthropicMessageStartSeen = true
		s.anthropicPrelude = append(s.anthropicPrelude, append([]byte(nil), out...))
		return nil

	case "content_block_start":
		idx, hasIdx := anthropicBlockIndex(payload)
		if isAnthropicPlaceholderPayload(payload) {
			s.notePlaceholder(false)
			if hasIdx {
				s.anthropicDroppedBlocks[idx] = true
			}
			return nil
		}
		if hasIdx {
			// 若上游复用了此前被丢弃占位块的同一 index，解除该 index 的丢弃标记。
			delete(s.anthropicDroppedBlocks, idx)
		}
		if !s.anthropicSawReal && len(s.anthropicPendingBlock) > 0 && s.anthropicPendingClosed {
			// 先前缓冲的空/单空格首块已关闭，随后又开启了新块：认定先前首块是抢首字占位壳并丢弃，顺带重排后续 index。
			if hasIdx && idx > s.anthropicPendingRawIdx {
				s.anthropicDroppedBlocks[s.anthropicPendingRawIdx] = true
			}
			s.dropAnthropicPending()
		}

		out := payload
		remappedIdx := idx
		if hasIdx {
			remappedIdx = s.remapAnthropicIndex(idx)
			if remappedIdx != idx {
				if updated, err := sjson.SetBytes(out, "index", remappedIdx); err == nil {
					out = updated
				}
			}
		}

		if !s.anthropicSawReal && len(s.anthropicPendingBlock) == 0 {
			cbType := strings.TrimSpace(gjson.GetBytes(out, "content_block.type").String())
			switch cbType {
			case "text":
				txt := gjson.GetBytes(out, "content_block.text").String()
				if txt == "" || txt == " " {
					cleanStart := append([]byte(nil), out...)
					if txt == " " {
						s.anthropicPendingHasSpace = true
						if updated, err := sjson.SetBytes(cleanStart, "content_block.text", ""); err == nil {
							cleanStart = updated
						}
					}
					s.anthropicPendingStartClean = cleanStart
					s.anthropicPendingBlock = [][]byte{append([]byte(nil), out...)}
					s.anthropicPendingRawIdx = idx
					s.anthropicPendingRemappedIdx = remappedIdx
					return nil
				}
			case "thinking":
				if gjson.GetBytes(out, "content_block.thinking").String() == "" {
					s.anthropicPendingStartClean = append([]byte(nil), out...)
					s.anthropicPendingBlock = [][]byte{append([]byte(nil), out...)}
					s.anthropicPendingRawIdx = idx
					s.anthropicPendingRemappedIdx = remappedIdx
					return nil
				}
			}
		}

		var outs [][]byte
		if !s.anthropicSawReal {
			s.anthropicSawReal = true
			outs = append(outs, s.flushAnthropicPrelude()...)
			if len(s.anthropicPendingBlock) > 0 {
				outs = append(outs, s.releaseAnthropicPendingForEnd()...)
			}
		}
		return append(outs, append([]byte(nil), out...))

	case "content_block_delta":
		idx, hasIdx := anthropicBlockIndex(payload)
		if isAnthropicPlaceholderPayload(payload) {
			s.notePlaceholder(false)
			return nil
		}
		if hasIdx && s.anthropicDroppedBlocks[idx] {
			return nil
		}
		out := payload
		if hasIdx {
			remappedIdx := s.remapAnthropicIndex(idx)
			if remappedIdx != idx {
				if updated, err := sjson.SetBytes(out, "index", remappedIdx); err == nil {
					out = updated
				}
			}
		}
		if s.anthropicSawReal {
			return [][]byte{append([]byte(nil), out...)}
		}

		deltaType := strings.TrimSpace(gjson.GetBytes(out, "delta.type").String())
		switch deltaType {
		case "text_delta":
			txt := gjson.GetBytes(out, "delta.text").String()
			if txt == "" {
				return nil
			}
			if txt == " " && !s.anthropicPendingClosed {
				if !s.anthropicPendingHasSpace {
					// 首个单空格 text_delta：疑似抢首字占位，先暂存不发。
					s.anthropicPendingHasSpace = true
					s.anthropicPendingBlock = append(s.anthropicPendingBlock, append([]byte(nil), out...))
					return nil
				}
				// 连续第二个空格（如代码缩进 "  "）：保留第一个空格，连同当前块一并作为真实输出放行。
				s.anthropicSawReal = true
				outs := s.flushAnthropicPrelude()
				outs = append(outs, s.anthropicPendingBlock...)
				s.dropAnthropicPending()
				return append(outs, append([]byte(nil), out...))
			}
		case "thinking_delta":
			if gjson.GetBytes(out, "delta.thinking").String() == "" {
				return nil
			}
		}

		// 首个真实增量到达：放行 message_start + 清洗后的 content_block_start（丢弃此前缓冲的假单空格 delta）+ 当前真实增量。
		s.anthropicSawReal = true
		outs := s.flushAnthropicPrelude()
		if len(s.anthropicPendingStartClean) > 0 {
			outs = append(outs, append([]byte(nil), s.anthropicPendingStartClean...))
		}
		s.dropAnthropicPending()
		return append(outs, append([]byte(nil), out...))

	case "content_block_stop":
		idx, hasIdx := anthropicBlockIndex(payload)
		if isAnthropicPlaceholderPayload(payload) {
			s.notePlaceholder(false)
			return nil
		}
		if hasIdx && s.anthropicDroppedBlocks[idx] {
			return nil
		}
		out := payload
		remappedIdx := idx
		if hasIdx {
			remappedIdx = s.remapAnthropicIndex(idx)
			if remappedIdx != idx {
				if updated, err := sjson.SetBytes(out, "index", remappedIdx); err == nil {
					out = updated
				}
			}
		}
		if !s.anthropicSawReal && len(s.anthropicPendingBlock) > 0 && (!hasIdx || remappedIdx == s.anthropicPendingRemappedIdx) {
			s.anthropicPendingBlock = append(s.anthropicPendingBlock, append([]byte(nil), out...))
			s.anthropicPendingClosed = true
			return nil
		}
		outs := s.flushAnthropicPrelude()
		return append(outs, append([]byte(nil), out...))

	case "message_delta", "message_stop":
		if isAnthropicPlaceholderPayload(payload) {
			s.notePlaceholder(false)
			if !s.anthropicSawReal {
				s.dropAnthropicPending()
				s.anthropicPrelude = nil
				s.placeholderOnlyFailed = true
			}
			return nil
		}
		if s.turnPlaceholder && !s.anthropicSawReal {
			s.dropAnthropicPending()
			s.anthropicPrelude = nil
			s.anthropicCompletedSeen = true
			s.placeholderOnlyFailed = true
			return nil
		}
		outs := s.flushAnthropicPrelude()
		outs = append(outs, s.releaseAnthropicPendingForEnd()...)
		outs = append(outs, append([]byte(nil), payload...))
		if eventType == "message_stop" {
			s.anthropicCompletedSeen = true
		}
		return outs
	}

	return [][]byte{payload}
}

func (s *Session) flushAnthropicPrelude() [][]byte {
	if len(s.anthropicPrelude) == 0 {
		return nil
	}
	out := make([][]byte, 0, len(s.anthropicPrelude))
	for _, p := range s.anthropicPrelude {
		entry := p
		if s.anthropicMessageID != "" {
			if msgID := gjson.GetBytes(entry, "message.id"); msgID.Exists() && isFakeAnthropicMessageID(msgID.String()) {
				if updated, err := sjson.SetBytes(entry, "message.id", s.anthropicMessageID); err == nil {
					entry = updated
				}
			}
		}
		out = append(out, append([]byte(nil), entry...))
	}
	s.anthropicPrelude = nil
	return out
}

func (s *Session) releaseAnthropicPendingForEnd() [][]byte {
	if s.anthropicSawReal || len(s.anthropicPendingBlock) == 0 {
		s.dropAnthropicPending()
		return nil
	}
	outs := make([][]byte, 0, len(s.anthropicPendingBlock))
	for _, item := range s.anthropicPendingBlock {
		outs = append(outs, append([]byte(nil), item...))
	}
	s.dropAnthropicPending()
	return outs
}

func (s *Session) dropAnthropicPending() {
	s.anthropicPendingBlock = nil
	s.anthropicPendingStartClean = nil
	s.anthropicPendingRawIdx = 0
	s.anthropicPendingRemappedIdx = 0
	s.anthropicPendingClosed = false
	s.anthropicPendingHasSpace = false
}

func (s *Session) remapAnthropicIndex(idx int) int {
	if len(s.anthropicDroppedBlocks) == 0 {
		return idx
	}
	shift := 0
	for dropped := range s.anthropicDroppedBlocks {
		if dropped < idx {
			shift++
		}
	}
	return idx - shift
}

func anthropicBlockIndex(payload []byte) (int, bool) {
	v := gjson.GetBytes(payload, "index")
	if !v.Exists() || v.Type != gjson.Number {
		return 0, false
	}
	return int(v.Int()), true
}

func isFakeAnthropicMessageID(id string) bool {
	id = strings.TrimSpace(id)
	return id == "" || strings.HasPrefix(id, "msg_subfirst_") || strings.HasPrefix(id, "msg_synthetic_") || strings.HasPrefix(id, "msg_plus_")
}

func isAnthropicPlaceholderID(id string) bool {
	id = strings.TrimSpace(id)
	return strings.HasPrefix(id, "msg_subfirst_") ||
		strings.HasPrefix(id, "msg_synthetic_") ||
		strings.HasPrefix(id, "toolu_subfirst_") ||
		strings.HasPrefix(id, "toolu_synthetic_") ||
		strings.HasPrefix(id, "srvtoolu_subfirst_") ||
		strings.HasPrefix(id, "srvtoolu_synthetic_") ||
		strings.HasPrefix(id, "block_subfirst_")
}

func isAnthropicPlaceholderPayload(payload []byte) bool {
	for _, flagPath := range []string{
		"sub2api_placeholder",
		"synthetic",
		"message.sub2api_placeholder",
		"message.synthetic",
		"content_block.sub2api_placeholder",
		"content_block.synthetic",
		"delta.sub2api_placeholder",
		"delta.synthetic",
	} {
		if gjson.GetBytes(payload, flagPath).Bool() {
			return true
		}
	}
	for _, idPath := range []string{"id", "message.id", "content_block.id"} {
		if id := gjson.GetBytes(payload, idPath).String(); id != "" && isAnthropicPlaceholderID(id) {
			return true
		}
	}
	return false
}

func stripAnthropicPlaceholderFlags(payload []byte) []byte {
	out := payload
	for _, path := range []string{
		"sub2api_placeholder",
		"synthetic",
		"message.sub2api_placeholder",
		"message.synthetic",
		"content_block.sub2api_placeholder",
		"content_block.synthetic",
	} {
		if gjson.GetBytes(out, path).Exists() {
			if updated, err := sjson.DeleteBytes(out, path); err == nil {
				out = updated
			}
		}
	}
	return out
}

func newSyntheticAnthropicMessageID() string {
	var b [8]byte
	if _, err := rand.Read(b[:]); err == nil {
		return "msg_plus_" + hex.EncodeToString(b[:])
	}
	return fmt.Sprintf("msg_plus_%x_%x", time.Now().UnixNano(), syntheticResponseSeq.Add(1))
}

func isAnthropicSSEEvent(eventType string, payload []byte, currentProto string) bool {
	switch eventType {
	case "message_start", "message_delta", "message_stop",
		"content_block_start", "content_block_delta", "content_block_stop",
		"ping":
		return true
	case "error":
		if currentProto == ProtocolAnthropic {
			return true
		}
		return gjson.GetBytes(payload, "type").String() == "error" &&
			gjson.GetBytes(payload, "error.type").Exists() &&
			!gjson.GetBytes(payload, "sequence_number").Exists()
	default:
		return false
	}
}

// FlushPending 满足 service.PlusFirstFrameSession 接口：显式取出当前暂存的合法缓冲内容。
// 若本轮已识别到显式占位但尚未出现任何真实输出，则不放行疑似占位的缓冲块。
func (s *Session) FlushPending() [][]byte {
	if s == nil || !s.enabled {
		return nil
	}
	if s.turnPlaceholder && !s.chatSawReal && !s.responsesSawReal && !s.anthropicSawReal {
		s.dropChatPending()
		s.dropAnthropicPending()
		s.prelude = nil
		s.anthropicPrelude = nil
		return nil
	}
	if len(s.chatPending) > 0 || len(s.chatPendingMeta) > 0 || len(s.chatPendingEmpty) > 0 {
		return s.releaseChatPendingForEnd()
	}
	if len(s.anthropicPrelude) > 0 || len(s.anthropicPendingBlock) > 0 {
		outs := s.flushAnthropicPrelude()
		return append(outs, s.releaseAnthropicPendingForEnd()...)
	}
	return s.flushPrelude()
}

// ProcessSSEEvent 统一入口：按 payload 形态分派 anthropic、responses 或 chat，返回需要依次下发的事件 payload。
// 返回空切片表示整条事件丢弃。
func (s *Session) ProcessSSEEvent(eventType string, payload []byte) [][]byte {
	if s == nil || !s.enabled || len(payload) == 0 {
		return [][]byte{payload}
	}
	trimmed := strings.TrimSpace(string(payload))
	if trimmed == "[DONE]" {
		if s.turnPlaceholder && !s.chatSawReal && !s.responsesSawReal && !s.anthropicSawReal {
			if s.protocol == "" {
				s.protocol = ProtocolChat
			}
			s.dropChatPending()
			s.dropAnthropicPending()
			s.prelude = nil
			s.anthropicPrelude = nil
			s.placeholderOnlyFailed = true
			return nil
		}
		outs := s.FlushChatPending()
		return append(outs, payload)
	}
	if !gjson.ValidBytes(payload) {
		return [][]byte{payload}
	}
	if isChatChunkPayload(payload) {
		return s.ProcessChatChunk(payload)
	}
	eventType = strings.TrimSpace(eventType)
	if eventType == "" {
		eventType = strings.TrimSpace(gjson.GetBytes(payload, "type").String())
	}
	if isAnthropicSSEEvent(eventType, payload, s.protocol) {
		return s.ProcessAnthropicEvent(eventType, payload)
	}
	if eventType != "" || gjson.GetBytes(payload, "response").Exists() {
		return s.ProcessResponsesEvent(eventType, payload)
	}
	return [][]byte{payload}
}

func isChatChunkPayload(payload []byte) bool {
	if gjson.GetBytes(payload, "choices").Exists() {
		return true
	}
	obj := gjson.GetBytes(payload, "object").String()
	return strings.HasPrefix(obj, "chat.completion")
}

func isChatPlaceholderPayload(payload []byte) bool {
	if gjson.GetBytes(payload, "sub2api_placeholder").Bool() || gjson.GetBytes(payload, "synthetic").Bool() {
		return true
	}
	id := gjson.GetBytes(payload, "id").String()
	return strings.HasPrefix(id, "chatcmpl_subfirst_") || strings.HasPrefix(id, "chatcmpl_synthetic_")
}

// ─── 非流式聚合 ──────────────────────────────────────────────────────────────

// ProcessNonStream 清理非流式 JSON body 里的占位 item/choice/content block。不修改 usage。
func (s *Session) ProcessNonStream(body []byte) []byte {
	if s == nil || !s.enabled || len(body) == 0 || !gjson.ValidBytes(body) {
		return body
	}
	if gjson.GetBytes(body, "output").Exists() || gjson.GetBytes(body, "response.output").Exists() {
		return s.ProcessResponsesNonStream(body)
	}
	if gjson.GetBytes(body, "choices").Exists() {
		return s.ProcessChatNonStream(body)
	}
	if gjson.GetBytes(body, "type").String() == "message" || gjson.GetBytes(body, "content").IsArray() {
		return s.ProcessAnthropicNonStream(body)
	}
	return body
}

// ProcessAnthropicNonStream 清理非流式 Anthropic /v1/messages body 里的占位 content block 与标记。
func (s *Session) ProcessAnthropicNonStream(body []byte) []byte {
	if s == nil || !s.enabled || len(body) == 0 || !gjson.ValidBytes(body) {
		return body
	}
	s.protocol = ProtocolAnthropic
	topPlaceholder := isAnthropicPlaceholderPayload(body)
	if topPlaceholder {
		s.notePlaceholder(false)
	}
	out := body
	if topPlaceholder {
		out = stripAnthropicPlaceholderFlags(out)
	}
	content := gjson.GetBytes(out, "content")
	if !content.Exists() || !content.IsArray() {
		if s.turnPlaceholder {
			s.placeholderOnlyFailed = true
		}
		return out
	}

	rawBlocks := content.Array()
	kept := make([]json.RawMessage, 0, len(rawBlocks))
	changed := topPlaceholder
	for _, blk := range rawBlocks {
		raw := []byte(blk.Raw)
		if isAnthropicPlaceholderPayload(raw) {
			s.notePlaceholder(false)
			changed = true
			continue
		}
		if topPlaceholder {
			raw = stripAnthropicPlaceholderFlags(raw)
			if blk.Get("type").String() == "text" {
				if txt := gjson.GetBytes(raw, "text"); txt.Exists() && txt.Type == gjson.String && txt.String() != "" && strings.TrimSpace(txt.String()) == "" {
					if updated, err := sjson.SetBytes(raw, "text", ""); err == nil {
						raw = updated
					}
				}
			}
		}
		kept = append(kept, json.RawMessage(raw))
	}

	// 若首块为空/单空格 text 壳且后面紧跟其它真实输出块，剥离前置占位空壳。
	if len(kept) > 1 && anthropicBlockIsEmptyOrSingleSpaceText(kept[0]) && anthropicBlocksHaveRealOutput(kept[1:]) {
		kept = kept[1:]
		changed = true
	}

	if changed {
		if encoded, err := json.Marshal(kept); err == nil {
			if updated, err := sjson.SetRawBytes(out, "content", encoded); err == nil {
				out = updated
			}
		}
	}
	if s.turnPlaceholder && !anthropicBodyHasRealOutput(out) {
		s.placeholderOnlyFailed = true
	} else if topPlaceholder {
		if id := gjson.GetBytes(out, "id"); id.Exists() && isFakeAnthropicMessageID(id.String()) {
			if updated, err := sjson.SetBytes(out, "id", newSyntheticAnthropicMessageID()); err == nil {
				out = updated
			}
		}
	}
	return out
}

func anthropicBlockIsEmptyOrSingleSpaceText(raw []byte) bool {
	if gjson.GetBytes(raw, "type").String() != "text" {
		return false
	}
	txt := gjson.GetBytes(raw, "text").String()
	return txt == "" || txt == " "
}

func anthropicBlocksHaveRealOutput(blocks []json.RawMessage) bool {
	for _, raw := range blocks {
		if anthropicBlockHasRealOutput(gjson.ParseBytes(raw)) {
			return true
		}
	}
	return false
}

func anthropicBodyHasRealOutput(body []byte) bool {
	content := gjson.GetBytes(body, "content")
	if !content.Exists() || !content.IsArray() {
		return false
	}
	for _, blk := range content.Array() {
		if anthropicBlockHasRealOutput(blk) {
			return true
		}
	}
	return false
}

func anthropicBlockHasRealOutput(blk gjson.Result) bool {
	switch strings.TrimSpace(blk.Get("type").String()) {
	case "text":
		return blk.Get("text").String() != ""
	case "thinking":
		return blk.Get("thinking").String() != ""
	case "redacted_thinking":
		return blk.Get("data").String() != ""
	case "":
		return false
	default:
		// tool_use / server_tool_use / web_search_tool_result 等结构化输出块
		return true
	}
}

// ProcessResponsesNonStream 清理非流式 responses body 里的占位 item。
func (s *Session) ProcessResponsesNonStream(body []byte) []byte {
	if s == nil || !s.enabled || len(body) == 0 || !gjson.ValidBytes(body) {
		return body
	}
	s.protocol = ProtocolResponses
	if gjson.GetBytes(body, "sub2api_placeholder").Bool() || gjson.GetBytes(body, "synthetic").Bool() ||
		strings.HasPrefix(strings.TrimSpace(gjson.GetBytes(body, "id").String()), "resp_synthetic_") {
		s.notePlaceholder(false)
	}
	out := s.filterOutputArray(body, "output")
	out = s.filterOutputArray(out, "response.output")
	if s.turnPlaceholder && !responsesBodyHasRealOutput(out) {
		s.placeholderOnlyFailed = true
	}
	return out
}

// ProcessChatNonStream 清理非流式 chat body 里的占位 choice/标记。
func (s *Session) ProcessChatNonStream(body []byte) []byte {
	if s == nil || !s.enabled || len(body) == 0 || !gjson.ValidBytes(body) {
		return body
	}
	s.protocol = ProtocolChat
	topPlaceholder := isChatPlaceholderPayload(body)
	if topPlaceholder {
		s.notePlaceholder(false)
	}
	out := body
	if topPlaceholder {
		// 不伪造 error JSON（HTTP 状态仍是 200，会误导客户端）；清理占位标记与空白占位正文，
		// 网关层会通过 PlaceholderOnlyFailed 识别无真实输出并触发换号。
		for _, key := range []string{"sub2api_placeholder", "synthetic"} {
			if updated, err := sjson.DeleteBytes(out, key); err == nil {
				out = updated
			}
		}
	}
	choices := gjson.GetBytes(out, "choices")
	if !choices.Exists() || !choices.IsArray() {
		if s.turnPlaceholder {
			s.placeholderOnlyFailed = true
		}
		return out
	}
	kept := make([]json.RawMessage, 0, len(choices.Array()))
	changed := topPlaceholder
	for _, ch := range choices.Array() {
		if ch.Get("sub2api_placeholder").Bool() || ch.Get("synthetic").Bool() || isChatPlaceholderPayload([]byte(ch.Raw)) {
			s.notePlaceholder(false)
			changed = true
			continue
		}
		item := []byte(ch.Raw)
		if topPlaceholder {
			// 清掉 choice/message 上的占位标记；若正文只是空白占位，置为空串。
			for _, path := range []string{"sub2api_placeholder", "synthetic", "message.sub2api_placeholder", "message.synthetic"} {
				if it := gjson.GetBytes(item, path); it.Exists() {
					if updated, err := sjson.DeleteBytes(item, path); err == nil {
						item = updated
					}
				}
			}
			for _, path := range []string{"message.content", "delta.content"} {
				if c := gjson.GetBytes(item, path); c.Exists() && c.Type == gjson.String && c.String() != "" && strings.TrimSpace(c.String()) == "" {
					if updated, err := sjson.SetBytes(item, path, ""); err == nil {
						item = updated
					}
				}
			}
		}
		kept = append(kept, json.RawMessage(item))
	}
	if changed {
		if encoded, err := json.Marshal(kept); err == nil {
			if updated, err := sjson.SetRawBytes(out, "choices", encoded); err == nil {
				out = updated
			}
		}
	}
	if s.turnPlaceholder && !chatBodyHasRealOutput(out) {
		s.placeholderOnlyFailed = true
	}
	return out
}

func (s *Session) filterOutputArray(body []byte, path string) []byte {
	output := gjson.GetBytes(body, path)
	if !output.Exists() || !output.IsArray() {
		return body
	}
	kept := make([]json.RawMessage, 0, len(output.Array()))
	changed := false
	for _, item := range output.Array() {
		id := item.Get("id").String()
		if isPlaceholderItem(id) || isPlaceholderPayload([]byte(item.Raw), id) {
			s.notePlaceholder(false)
			changed = true
			continue
		}
		kept = append(kept, json.RawMessage(item.Raw))
	}
	if !changed {
		return body
	}
	encoded, err := json.Marshal(kept)
	if err != nil {
		return body
	}
	if updated, err := sjson.SetRawBytes(body, path, encoded); err == nil {
		return updated
	}
	return body
}

func responsesBodyHasRealOutput(body []byte) bool {
	for _, path := range []string{"output", "response.output"} {
		if arr := gjson.GetBytes(body, path); arr.Exists() && arr.IsArray() && len(arr.Array()) > 0 {
			return true
		}
	}
	for _, path := range []string{"output_text", "response.output_text"} {
		if txt := gjson.GetBytes(body, path); txt.Exists() && txt.Type == gjson.String && strings.TrimSpace(txt.String()) != "" {
			return true
		}
	}
	return false
}

func chatBodyHasRealOutput(body []byte) bool {
	choices := gjson.GetBytes(body, "choices")
	if !choices.Exists() || !choices.IsArray() {
		return false
	}
	for _, ch := range choices.Array() {
		for _, textPath := range []string{
			"message.content",
			"delta.content",
			"text",
			"message.refusal",
			"message.reasoning_content",
			"message.reasoning",
			"message.thinking",
		} {
			if v := ch.Get(textPath); v.Exists() {
				if v.Type == gjson.String && v.String() != "" {
					return true
				}
				if v.IsArray() && len(v.Array()) > 0 {
					return true
				}
			}
		}
		if tc := ch.Get("message.tool_calls"); tc.Exists() && tc.IsArray() && len(tc.Array()) > 0 {
			return true
		}
		if fc := ch.Get("message.function_call"); fc.Exists() && fc.IsObject() && len(fc.Map()) > 0 {
			return true
		}
		if audio := ch.Get("message.audio"); audio.Exists() && audio.IsObject() && len(audio.Map()) > 0 {
			return true
		}
	}
	return false
}
