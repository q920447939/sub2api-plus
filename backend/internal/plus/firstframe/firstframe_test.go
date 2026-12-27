//go:build unit

package firstframe

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/DATA-DOG/go-sqlmock"
	"github.com/Wei-Shaw/sub2api/internal/domain"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/tidwall/gjson"
)

func TestEffectivePrecedence(t *testing.T) {
	off := Config{
		Enabled:           false,
		Groups:            map[string]bool{"2": true},
		GroupAccounts:     map[string]map[string]bool{"2": {"10": true}},
		UngroupedAccounts: map[string]bool{"10": true},
	}
	if Effective(off, 2, 10, 0) || Effective(off, 0, 10, 0) {
		t.Fatal("全局总开关关闭时必须一律关闭")
	}

	// 分组 2 与分组 5 均开启，但账号 10 仅在分组 2 下开启、在共用分组 5 下未开启（彻底跨组隔离）
	on := Config{
		Enabled:           true,
		Groups:            map[string]bool{"2": true, "5": true},
		GroupAccounts:     map[string]map[string]bool{"2": {"10": true}, "1": {"10": true}},
		UngroupedAccounts: map[string]bool{"30": true},
	}
	cases := []struct {
		name      string
		groupID   int64
		accountID int64
		parentID  int64
		want      bool
	}{
		{"新建/未配置分组与账号默认均关闭", 3, 20, 0, false},
		{"分组 2 已开 + 组内未开启的新账号 20 → 默认关闭", 2, 20, 0, false},
		{"分组 1 未开 + 分组 1 内账号 10 已开 → 关闭（AND 门禁）", 1, 10, 0, false},
		{"分组 2 已开 + 分组 2 内账号 10 已开 → 开启过滤", 2, 10, 0, true},
		{"多分组共用隔离：分组 5 虽已开启，但共用账号 10 未在分组 5 下开启 → 必须关闭", 5, 10, 0, false},
		{"分组内已开启账号 10 在无分组请求下未开启 UngroupedAccounts → 关闭", 0, 10, 0, false},
		{"无分组请求 + UngroupedAccounts 已开启账号 30 → 开启过滤", 0, 30, 0, true},
		{"Spark 影子子账号在分组 2 下实时跟随母账号 10 → 开启", 2, 999, 10, true},
		{"Spark 影子子账号在共用分组 5 下实时跟随母账号 10（未在组 5 开启）→ 关闭", 5, 999, 10, false},
	}
	for _, tc := range cases {
		if got := Effective(on, tc.groupID, tc.accountID, tc.parentID); got != tc.want {
			t.Errorf("%s: got %v want %v", tc.name, got, tc.want)
		}
	}

	// Validate 应自动剔除 false 冗余项与空子表，并校验正整数 ID
	cfg := Config{
		Enabled: true,
		Groups:  map[string]bool{" 10 ": true, "11": false},
		GroupAccounts: map[string]map[string]bool{
			" 10 ": {" 20 ": true, "21": false},
			"12":   {"22": false},
		},
		UngroupedAccounts: map[string]bool{" 30 ": true, "31": false},
	}
	if err := cfg.Validate(); err != nil {
		t.Fatalf("Validate unexpected err: %v", err)
	}
	if len(cfg.Groups) != 1 || !cfg.Groups["10"] ||
		len(cfg.GroupAccounts) != 1 || len(cfg.GroupAccounts["10"]) != 1 || !cfg.GroupAccounts["10"]["20"] ||
		len(cfg.UngroupedAccounts) != 1 || !cfg.UngroupedAccounts["30"] {
		t.Fatalf("Validate 应仅保留非空 true 条目: %+v", cfg)
	}
	bad := Config{GroupAccounts: map[string]map[string]bool{"10": {"0": true}}}
	if err := bad.Validate(); err == nil {
		t.Fatal("非法账号 ID 0 应校验报错")
	}
}

type sseSample struct {
	event string
	data  string
}

func runResponses(t *testing.T, enabled bool, events []sseSample) ([]sseSample, *Session) {
	t.Helper()
	s := NewSession(enabled)
	out := make([]sseSample, 0, len(events))
	for _, ev := range events {
		payloads := s.ProcessSSEEvent(ev.event, []byte(ev.data))
		for _, p := range payloads {
			name := ev.event
			if t := strings.TrimSpace(gjson.GetBytes(p, "type").String()); t != "" {
				name = t
			}
			out = append(out, sseSample{event: name, data: string(p)})
		}
	}
	return out, s
}

func TestResponsesPlaceholderGroupDroppedAndRemapped(t *testing.T) {
	events := []sseSample{
		{"response.created", `{"type":"response.created","sequence_number":0,"response":{"id":"resp_ft_abc","output":[]}}`},
		{"response.output_item.added", `{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"id":"msg_subfirst_1","type":"message","status":"in_progress","content":[],"sub2api_placeholder":true}}`},
		{"response.content_part.added", `{"type":"response.content_part.added","sequence_number":2,"item_id":"msg_subfirst_1","output_index":0,"content_index":0,"part":{"type":"output_text","text":""}}`},
		{"response.output_text.delta", `{"type":"response.output_text.delta","sequence_number":3,"item_id":"msg_subfirst_1","output_index":0,"content_index":0,"delta":" "}`},
		{"response.output_text.done", `{"type":"response.output_text.done","sequence_number":4,"item_id":"msg_subfirst_1","output_index":0,"content_index":0,"text":" "}`},
		{"response.content_part.done", `{"type":"response.content_part.done","sequence_number":5,"item_id":"msg_subfirst_1","output_index":0,"content_index":0,"part":{"type":"output_text","text":" "}}`},
		{"response.output_item.done", `{"type":"response.output_item.done","sequence_number":6,"output_index":0,"item":{"id":"msg_subfirst_1","type":"message","status":"completed","content":[{"type":"output_text","text":" "}],"sub2api_placeholder":true}}`},
		{"response.output_item.added", `{"type":"response.output_item.added","sequence_number":7,"output_index":1,"item":{"id":"msg_real_1","type":"message","status":"in_progress","content":[]}}`},
		{"response.output_text.delta", `{"type":"response.output_text.delta","sequence_number":8,"item_id":"msg_real_1","output_index":1,"content_index":0,"delta":"你好"}`},
		{"response.output_item.done", `{"type":"response.output_item.done","sequence_number":9,"output_index":1,"item":{"id":"msg_real_1","type":"message","status":"completed","content":[{"type":"output_text","text":"你好"}]}}`},
		{"response.completed", `{"type":"response.completed","sequence_number":10,"response":{"id":"resp_ft_abc","output":[{"id":"msg_subfirst_1","sub2api_placeholder":true,"type":"message","content":[{"type":"output_text","text":" "}]},{"id":"msg_real_1","type":"message","content":[{"type":"output_text","text":"你好"}]}],"usage":{"input_tokens":10,"output_tokens":3}}}`},
	}
	out, s := runResponses(t, true, events)
	if !s.SawPlaceholder() {
		t.Fatal("应识别到占位事件")
	}
	if len(out) != 5 {
		t.Fatalf("期望保留 5 条真实事件，实际 %d: %+v", len(out), out)
	}
	// 所有保留事件不应再含占位 id / 标记
	for _, ev := range out {
		if strings.Contains(ev.data, "msg_subfirst_") || strings.Contains(ev.data, "sub2api_placeholder") {
			t.Fatalf("占位内容未清理: %s", ev.data)
		}
	}
	// output_index 应重排为 0
	for _, ev := range out {
		if gjson.Get(ev.data, "output_index").Exists() {
			if idx := gjson.Get(ev.data, "output_index").Int(); idx != 0 {
				t.Fatalf("output_index 未重排: %s", ev.data)
			}
		}
	}
	// sequence_number 连续从 0 递增
	for i, ev := range out {
		if gjson.Get(ev.data, "sequence_number").Exists() {
			if got := gjson.Get(ev.data, "sequence_number").Int(); got != int64(i) {
				t.Fatalf("sequence_number 第 %d 条应为 %d，实际 %d: %s", i, i, got, ev.data)
			}
		}
	}
	// completed 的 output 只剩真实 item，usage 不变
	last := out[len(out)-1]
	if last.event != "response.completed" {
		t.Fatalf("最后一条应为 completed: %+v", last)
	}
	output := gjson.Get(last.data, "response.output")
	if !output.IsArray() || len(output.Array()) != 1 || output.Array()[0].Get("id").String() != "msg_real_1" {
		t.Fatalf("completed.output 清洗错误: %s", last.data)
	}
	if gjson.Get(last.data, "response.usage.input_tokens").Int() != 10 || gjson.Get(last.data, "response.usage.output_tokens").Int() != 3 {
		t.Fatalf("usage 不应被修改: %s", last.data)
	}
}

func TestResponsesAllincodingSynthetic(t *testing.T) {
	events := []sseSample{
		{"response.created", `{"type":"response.created","sequence_number":0,"response":{"id":"","output":[]}}`},
		{"response.queued", `{"type":"response.queued","sequence_number":1}`},
		{"response.audio.delta", `{"type":"response.audio.delta","sequence_number":2,"delta":"AAAA"}`},
		{"response.created", `{"type":"response.created","sequence_number":0,"response":{"id":"resp_synthetic_1","output":[]}}`},
		{"response.in_progress", `{"type":"response.in_progress","sequence_number":1,"response":{"id":"resp_synthetic_1"}}`},
		{"response.output_item.added", `{"type":"response.output_item.added","sequence_number":1,"output_index":0,"synthetic":true,"item":{"id":"msg_synthetic_space_synthetic_1","type":"message","status":"in_progress","content":[]}}`},
		{"response.output_text.delta", `{"type":"response.output_text.delta","sequence_number":2,"item_id":"msg_synthetic_space_synthetic_1","output_index":0,"content_index":0,"delta":" ","synthetic":true}`},
		{"response.output_item.done", `{"type":"response.output_item.done","sequence_number":3,"output_index":0,"synthetic":true,"item":{"id":"msg_synthetic_space_synthetic_1","type":"message","status":"completed","content":[{"type":"output_text","text":" "}]}}`},
		{"response.output_item.added", `{"type":"response.output_item.added","sequence_number":4,"output_index":1,"item":{"id":"msg_01real","type":"message","status":"in_progress","content":[]}}`},
		{"response.output_text.delta", `{"type":"response.output_text.delta","sequence_number":5,"item_id":"msg_01real","output_index":1,"content_index":0,"delta":"真话"}`},
		{"response.output_item.done", `{"type":"response.output_item.done","sequence_number":6,"output_index":1,"item":{"id":"msg_01real","type":"message","status":"completed","content":[{"type":"output_text","text":"真话"}]}}`},
		{"response.completed", `{"type":"response.completed","sequence_number":7,"response":{"id":"resp_synthetic_1","output":[{"id":"msg_synthetic_space_synthetic_1","type":"message","content":[{"type":"output_text","text":" "}]},{"id":"msg_01real","type":"message","content":[{"type":"output_text","text":"真话"}]}],"usage":{"input_tokens":5,"output_tokens":2}}}`},
	}
	out, _ := runResponses(t, true, events)
	for _, ev := range out {
		if strings.Contains(ev.data, `"synthetic":true`) || strings.Contains(ev.data, "msg_synthetic_") || strings.Contains(ev.data, "response.queued") || strings.Contains(ev.data, "resp_synthetic_") {
			t.Fatalf("伪造事件未清理: %+v", ev)
		}
		if ev.event == "response.audio.delta" || ev.event == "response.in_progress" {
			t.Fatalf("伪造事件未清理: %+v", ev)
		}
	}
	if len(out) != 5 {
		t.Fatalf("期望保留 created + 4 条真实事件，实际 %d: %+v", len(out), out)
	}
	// 伪造的 response.created 必须保留一条（下游转 Anthropic 依赖它发 message_start），且 id 必须非空。
	if out[0].event != "response.created" {
		t.Fatalf("第一条应为 response.created: %+v", out[0])
	}
	if id := gjson.Get(out[0].data, "response.id").String(); id == "" || strings.HasPrefix(id, "resp_synthetic_") {
		t.Fatalf("response.created id 应被替换为非空 id: %s", out[0].data)
	}
	for i, ev := range out {
		if gjson.Get(ev.data, "output_index").Exists() && gjson.Get(ev.data, "output_index").Int() != 0 {
			t.Fatalf("output_index 未重排: %s", ev.data)
		}
		if gjson.Get(ev.data, "sequence_number").Exists() && gjson.Get(ev.data, "sequence_number").Int() != int64(i) {
			t.Fatalf("sequence_number 不连续: %s", ev.data)
		}
	}
}

func TestResponsesMultiTurnReset(t *testing.T) {
	s := NewSession(true)
	// 第一轮：created 暂存，直到真实事件到达时一起放出。
	if outs := s.ProcessSSEEvent("response.created", []byte(`{"type":"response.created","sequence_number":0,"response":{"id":"resp_1","output":[]}}`)); len(outs) != 0 {
		t.Fatalf("response.created 应暂存: %+v", outs)
	}
	outs := s.ProcessSSEEvent("response.output_text.delta", []byte(`{"type":"response.output_text.delta","sequence_number":1,"item_id":"msg_1","output_index":0,"delta":"a"}`))
	if len(outs) != 2 || gjson.GetBytes(outs[0], "type").String() != "response.created" || noJSONSpace(gjson.GetBytes(outs[0], "response.id").String()) != "resp_1" {
		t.Fatalf("首个真实事件应带出暂存的 created: %+v", outs)
	}
	if outs := s.ProcessSSEEvent("response.completed", []byte(`{"type":"response.completed","sequence_number":2,"response":{"id":"resp_1","output":[{"id":"msg_1","type":"message","content":[{"type":"output_text","text":"a"}]}]}}`)); len(outs) != 1 {
		t.Fatalf("终态事件应保留: %+v", outs)
	}
	// 第二轮新的 response.created 不应被当成重复 created 丢弃（先暂存，由下一真实事件带出）。
	outs = s.ProcessSSEEvent("response.created", []byte(`{"type":"response.created","sequence_number":0,"response":{"id":"resp_2","output":[]}}`))
	if len(outs) != 0 {
		t.Fatalf("新一轮 response.created 应暂存: %+v", outs)
	}
	outs = s.ProcessSSEEvent("response.output_text.delta", []byte(`{"type":"response.output_text.delta","sequence_number":1,"item_id":"msg_2","output_index":0,"delta":"b"}`))
	if len(outs) != 2 || gjson.GetBytes(outs[0], "response.id").String() != "resp_2" {
		t.Fatalf("新一轮 created 应随真实事件放出: %+v", outs)
	}
}

// noJSONSpace trims outer whitespace of an id for test readability.
func noJSONSpace(s string) string { return strings.TrimSpace(s) }

func TestServiceFilterRuntimeGuards(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	mock.ExpectQuery(`SELECT version, data FROM plus_settings WHERE key = \$1`).
		WithArgs("first_frame").
		WillReturnRows(sqlmock.NewRows([]string{"version", "data"}).
			AddRow(int64(2), []byte(`{"enabled":true,"groups":{"10":true,"11":true,"12":true,"13":true},"group_accounts":{"10":{"100":true,"101":true},"11":{"100":true},"12":{"100":true}},"legacy_extra_migrated":true,"scoped_accounts_migrated":true}`)))

	svc := NewService(db)
	filter := &serviceFilter{svc: svc}
	ctx := context.Background()

	// 1. 适用分组（OpenAI / Composite）+ 该分组下已开启账号 → true；共用账号在另一已开启分组 13 下未开启 → false
	if !filter.Enabled(ctx, &service.Group{ID: 10, Platform: domain.PlatformOpenAI}, &service.Account{ID: 100, Platform: domain.PlatformOpenAI}) {
		t.Fatal("总开关、分组 10、组 10 下账号 100 均开启时应返回 true")
	}
	if !filter.Enabled(ctx, &service.Group{ID: 11, Platform: domain.PlatformComposite}, &service.Account{ID: 100, Platform: domain.PlatformAnthropic}) {
		t.Fatal("Composite 分组 11 与组 11 下账号 100 均开启时应返回 true")
	}
	if filter.Enabled(ctx, &service.Group{ID: 13, Platform: domain.PlatformOpenAI}, &service.Account{ID: 100, Platform: domain.PlatformOpenAI}) {
		t.Fatal("共用账号 100 在分组 13 下未开启，必须返回 false（跨分组隔离）")
	}

	// 2. 分组平台被管理员调整为不适用平台（如 gemini），热路径必须立即拦截返回 false
	if filter.Enabled(ctx, &service.Group{ID: 10, Platform: domain.PlatformGemini}, &service.Account{ID: 100, Platform: domain.PlatformOpenAI}) {
		t.Fatal("分组平台变为不适用平台后热路径必须立即返回 false")
	}

	// 3. 账号平台不适用（如 antigravity 混绑进 anthropic 分组）→ 必须返回 false
	if filter.Enabled(ctx, &service.Group{ID: 10, Platform: domain.PlatformAnthropic}, &service.Account{ID: 101, Platform: domain.PlatformAntigravity}) {
		t.Fatal("不适用平台账号即使被加入分组或配置也不得启用首帧过滤")
	}

	// 4. 非法/未水合分组对象（ID<=0 或 Platform 为空）不得退化为 groupID=0 的无分组直通
	if filter.Enabled(ctx, &service.Group{ID: 0, Platform: domain.PlatformOpenAI}, &service.Account{ID: 100, Platform: domain.PlatformOpenAI}) {
		t.Fatal("带分组上下文但 ID 非法时必须返回 false，不得退化为无分组放行")
	}
	if filter.Enabled(ctx, &service.Group{ID: 12, Platform: ""}, &service.Account{ID: 100, Platform: domain.PlatformOpenAI}) {
		t.Fatal("分组缺少平台标识时必须返回 false，不得退化为无分组放行")
	}

	// 5. Spark 影子子账号按所属分组与母账号 ID 判定
	parentID := int64(100)
	if !filter.Enabled(ctx, &service.Group{ID: 10, Platform: domain.PlatformOpenAI}, &service.Account{ID: 888, Platform: domain.PlatformOpenAI, ParentAccountID: &parentID}) {
		t.Fatal("Spark 影子子账号在分组 10 下应跟随母账号 100 生效")
	}
	if filter.Enabled(ctx, &service.Group{ID: 13, Platform: domain.PlatformOpenAI}, &service.Account{ID: 888, Platform: domain.PlatformOpenAI, ParentAccountID: &parentID}) {
		t.Fatal("Spark 影子子账号在分组 13 下母账号 100 未开启，必须关闭")
	}

	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock expectations: %v", err)
	}
}

func TestLegacyAccountExtraMigrationAndOrphanPruning(t *testing.T) {
	db, mock, err := sqlmock.New()
	if err != nil {
		t.Fatalf("sqlmock.New: %v", err)
	}
	defer db.Close()

	// 初始存量配置：
	// - 分组 59（已开启 openai）、分组 2（已改为 gemini 不适用）
	// - 全局 accounts 中含账号 1213（同时绑定已开启分组 59 与未开启分组 60）与账号 1500（无分组账号）
	mock.ExpectQuery(`SELECT version, data FROM plus_settings WHERE key = \$1`).
		WithArgs("first_frame").
		WillReturnRows(sqlmock.NewRows([]string{"version", "data"}).
			AddRow(int64(7), []byte(`{"enabled":true,"groups":{"59":true,"2":true},"accounts":{"1213":true,"1500":true},"legacy_extra_migrated":true}`)))

	// migrateGlobalAccountsToScoped：
	// - 账号 1213 同时属于分组 59（已开启）和分组 60（未开启）→ 仅迁入 group_accounts["59"]["1213"]，绝不污染分组 60！
	// - 账号 1500 未绑定任何分组 → 迁入 ungrouped_accounts["1500"]
	mock.ExpectQuery(`SELECT a\.id, COALESCE\(g\.id, 0\), COALESCE\(g\.platform, ''\)`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "group_id", "group_platform"}).
			AddRow(int64(1213), int64(59), "openai").
			AddRow(int64(1213), int64(60), "openai").
			AddRow(int64(1500), int64(0), ""))

	// pruneConfigInPlace 校验分组 59（openai）与分组 2（gemini -> 剔除）
	mock.ExpectQuery(`SELECT id, COALESCE\(platform, ''\) FROM groups WHERE id = ANY\(\$1\) AND deleted_at IS NULL`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "platform"}).
			AddRow(int64(59), "openai").
			AddRow(int64(2), "gemini"))

	// pruneConfigInPlace 校验 group_accounts 绑定关系 (59, 1213) 存活且适用
	mock.ExpectQuery(`SELECT ag\.group_id, ag\.account_id, COALESCE\(g\.platform, ''\), COALESCE\(a\.platform, ''\)`).
		WillReturnRows(sqlmock.NewRows([]string{"group_id", "account_id", "group_platform", "account_platform"}).
			AddRow(int64(59), int64(1213), "openai", "openai"))

	// pruneConfigInPlace 校验 ungrouped_accounts 1500 存活且确无分组
	mock.ExpectQuery(`SELECT a\.id, COALESCE\(a\.platform, ''\) FROM accounts a WHERE a\.id = ANY\(\$1\)`).
		WillReturnRows(sqlmock.NewRows([]string{"id", "platform"}).
			AddRow(int64(1500), "openai"))

	// 保存迁移结果（ver: 7 -> 8）
	mock.ExpectQuery(`UPDATE plus_settings SET version = version \+ 1, data = \$2, updated_at = NOW\(\) WHERE key = \$1 AND version = \$3 RETURNING version`).
		WithArgs("first_frame", sqlmock.AnyArg(), int64(7)).
		WillReturnRows(sqlmock.NewRows([]string{"version"}).AddRow(int64(8)))

	// Save 后重新读取
	mock.ExpectQuery(`SELECT version, data FROM plus_settings WHERE key = \$1`).
		WithArgs("first_frame").
		WillReturnRows(sqlmock.NewRows([]string{"version", "data"}).
			AddRow(int64(8), []byte(`{"enabled":true,"groups":{"59":true},"group_accounts":{"59":{"1213":true}},"ungrouped_accounts":{"1500":true},"legacy_extra_migrated":true,"scoped_accounts_migrated":true}`)))

	svc := NewService(db)
	cfg, ver, err := svc.Config(context.Background())
	if err != nil {
		t.Fatalf("svc.Config err: %v", err)
	}
	if ver != 8 || !cfg.ScopedAccountsMigrated || len(cfg.Accounts) != 0 {
		t.Fatalf("期望迁移至 ScopedAccountsMigrated 且清空旧 Accounts，实际 ver=%d cfg=%+v", ver, cfg)
	}
	if !GroupAccountEnabled(cfg, 59, 1213, 0) || GroupAccountEnabled(cfg, 60, 1213, 0) {
		t.Fatalf("共用账号 1213 应仅在已开启分组 59 下开启，在未开启分组 60 下必须关闭: %+v", cfg.GroupAccounts)
	}
	if !GroupAccountEnabled(cfg, 0, 1500, 0) {
		t.Fatalf("未分组账号 1500 应迁入 UngroupedAccounts: %+v", cfg.UngroupedAccounts)
	}

	_ = sql.ErrNoRows
	if err := mock.ExpectationsWereMet(); err != nil {
		t.Fatalf("sqlmock expectations: %v", err)
	}
}

func TestResponsesLegitimateSpaceAndToolCallUntouched(t *testing.T) {
	events := []sseSample{
		{"response.created", `{"type":"response.created","sequence_number":0,"response":{"id":"resp_ok","output":[]}}`},
		{"response.output_item.added", `{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"id":"msg_ok","type":"message","status":"in_progress","content":[]}}`},
		{"response.output_text.delta", `{"type":"response.output_text.delta","sequence_number":2,"item_id":"msg_ok","output_index":0,"content_index":0,"delta":" "}`},
		{"response.output_item.done", `{"type":"response.output_item.done","sequence_number":3,"output_index":0,"item":{"id":"msg_ok","type":"message","status":"completed","content":[{"type":"output_text","text":" "}]}}`},
		{"response.completed", `{"type":"response.completed","sequence_number":4,"response":{"id":"resp_ok","output":[{"id":"msg_ok","type":"message","content":[{"type":"output_text","text":" "}]}],"usage":{"input_tokens":1,"output_tokens":1}}}`},
	}
	out, s := runResponses(t, true, events)
	if s.SawPlaceholder() {
		t.Fatal("未标记的普通空格回复不应被判为占位")
	}
	if len(out) != len(events) {
		t.Fatalf("合法流应原样通过，实际 %d/%d", len(out), len(events))
	}
	for i := range events {
		if out[i].data != events[i].data {
			t.Fatalf("第 %d 条被改写:\n got %s\nwant %s", i, out[i].data, events[i].data)
		}
	}

	toolEvents := []sseSample{
		{"response.created", `{"type":"response.created","sequence_number":0,"response":{"id":"resp_tool","output":[]}}`},
		{"response.output_item.added", `{"type":"response.output_item.added","sequence_number":1,"output_index":0,"item":{"id":"fc_1","type":"function_call","status":"in_progress"}}`},
		{"response.function_call_arguments.delta", `{"type":"response.function_call_arguments.delta","sequence_number":2,"item_id":"fc_1","output_index":0,"delta":"{\"a\":1}"}`},
		{"response.output_item.done", `{"type":"response.output_item.done","sequence_number":3,"output_index":0,"item":{"id":"fc_1","type":"function_call","status":"completed"}}`},
		{"response.completed", `{"type":"response.completed","sequence_number":4,"response":{"id":"resp_tool","output":[{"id":"fc_1","type":"function_call"}]}}`},
	}
	toolOut, _ := runResponses(t, true, toolEvents)
	if len(toolOut) != len(toolEvents) {
		t.Fatalf("工具调用事件被误删: %d/%d", len(toolOut), len(toolEvents))
	}
}

func TestResponsesDisabledPassThrough(t *testing.T) {
	event := sseSample{"response.output_text.delta", `{"type":"response.output_text.delta","sequence_number":0,"item_id":"msg_subfirst_1","delta":" ","sub2api_placeholder":true}`}
	out, _ := runResponses(t, false, []sseSample{event})
	if len(out) != 1 || out[0].data != event.data {
		t.Fatalf("关闭时应原样放行: %+v", out)
	}
}

func TestChatPlaceholderAndWhitespaceBuffer(t *testing.T) {
	s := NewSession(true)
	// 带标记的占位 chunk 直接丢弃
	if got := s.ProcessSSEEvent("", []byte(`{"id":"chatcmpl_subfirst_1","object":"chat.completion.chunk","choices":[{"delta":{"content":" "}}]}`)); len(got) != 0 {
		t.Fatalf("带标记占位 chunk 应丢弃: %+v", got)
	}
	// 首个内容是空白 → 缓冲；随后真实内容到达 → 丢弃缓冲，仅发真实
	if got := s.ProcessSSEEvent("", []byte(`{"object":"chat.completion.chunk","choices":[{"delta":{"content":" "}}]}`)); len(got) != 0 {
		t.Fatalf("空白首块应缓冲: %+v", got)
	}
	got := s.ProcessSSEEvent("", []byte(`{"object":"chat.completion.chunk","choices":[{"delta":{"content":"你好"}}]}`))
	if len(got) != 1 || !strings.Contains(string(got[0]), "你好") {
		t.Fatalf("真实块应下发: %+v", got)
	}
	// 整个响应只有空格：FlushPending 放行
	s2 := NewSession(true)
	if got := s2.ProcessSSEEvent("", []byte(`{"object":"chat.completion.chunk","choices":[{"delta":{"content":" "}}]}`)); len(got) != 0 {
		t.Fatalf("空白首块应缓冲: %+v", got)
	}
	if pending := s2.FlushPending(); len(pending) != 1 || !strings.Contains(string(pending[0]), `" "`) {
		t.Fatalf("纯空格回复应保留: %v", pending)
	}
	// [DONE] 前放行缓冲块
	s3 := NewSession(true)
	s3.ProcessSSEEvent("", []byte(`{"object":"chat.completion.chunk","choices":[{"delta":{"content":" "}}]}`))
	done := s3.ProcessSSEEvent("", []byte("[DONE]"))
	if len(done) != 2 || strings.TrimSpace(string(done[1])) != "[DONE]" {
		t.Fatalf("[DONE] 前应先放行缓冲块: %+v", done)
	}
}

func TestChatBufferingPreservesRoleAndOtherDelta(t *testing.T) {
	// ① 首块 role + 单个空格：role 与空格一起缓冲（不提前下发），随后真实内容到达时
	// 先放出 role 元信息块、再放出真实内容块，且真实内容替换占位空格。
	s := NewSession(true)
	outs := s.ProcessSSEEvent("", []byte(`{"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":" "}}]}`))
	if len(outs) != 0 {
		t.Fatalf("role + 空格应一起缓冲，不能提前下发: %+v", outs)
	}
	outs = s.ProcessSSEEvent("", []byte(`{"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"你好"}}]}`))
	if len(outs) != 2 {
		t.Fatalf("真实内容到达时应放出 role 元信息 + 真实块: %+v", outs)
	}
	if !strings.Contains(string(outs[0]), `"role":"assistant"`) || strings.Contains(string(outs[0]), `"content"`) {
		t.Fatalf("第一块应为 role 元信息且不含占位空格: %s", outs[0])
	}
	if !strings.Contains(string(outs[1]), "你好") || strings.Contains(string(outs[1]), `" "`) {
		t.Fatalf("真实内容应替换缓冲空格: %s", outs[1])
	}

	// ①b 单独的 role chunk 也不提前下发，等真实内容一起放出。
	sRole := NewSession(true)
	if outs := sRole.ProcessSSEEvent("", []byte(`{"id":"chatcmpl-r","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant"}}]}`)); len(outs) != 0 {
		t.Fatalf("role-only chunk 应缓冲: %+v", outs)
	}
	outs = sRole.ProcessSSEEvent("", []byte(`{"id":"chatcmpl-r","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"hi"}}]}`))
	if len(outs) != 2 || !strings.Contains(string(outs[0]), `"role":"assistant"`) || !strings.Contains(string(outs[1]), "hi") {
		t.Fatalf("role-only chunk 应随首个真实内容放出: %+v", outs)
	}

	// ② tool_calls 流：空格缓冲后出现 tool_calls，应丢弃缓冲空格、保留 role，结尾不能补发空格。
	s2 := NewSession(true)
	if outs := s2.ProcessSSEEvent("", []byte(`{"id":"chatcmpl-2","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":" "}}]}`)); len(outs) != 0 {
		t.Fatalf("role + 空格应缓冲: %+v", outs)
	}
	outs = s2.ProcessSSEEvent("", []byte(`{"id":"chatcmpl-2","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"f","arguments":""}}]}}]}`))
	if len(outs) != 2 || !strings.Contains(string(outs[0]), `"role":"assistant"`) || !strings.Contains(string(outs[1]), "tool_calls") {
		t.Fatalf("tool_calls 应带上 role 元信息直接下发: %+v", outs)
	}
	outs = s2.ProcessSSEEvent("", []byte(`{"id":"chatcmpl-2","object":"chat.completion.chunk","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`))
	if len(outs) != 1 || strings.Contains(string(outs[0]), `"content"`) {
		t.Fatalf("tool_calls 之后不应补发空格: %+v", outs)
	}
	if pending := s2.FlushPending(); len(pending) != 0 {
		t.Fatalf("缓冲应已丢弃: %v", pending)
	}

	// ③ 合法缩进（多个空格）不能被当成占位吞掉。
	s3 := NewSession(true)
	outs = s3.ProcessSSEEvent("", []byte(`{"id":"chatcmpl-3","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"    "}}]}`))
	if len(outs) != 1 || !strings.Contains(string(outs[0]), `"    "`) {
		t.Fatalf("缩进应原样放行: %+v", outs)
	}
	outs = s3.ProcessSSEEvent("", []byte(`{"id":"chatcmpl-3","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"def foo():"}}]}`))
	if len(outs) != 1 || !strings.Contains(string(outs[0]), "def foo():") {
		t.Fatalf("后续真实内容应下发: %+v", outs)
	}
}

func TestChatNonStreamPlaceholderNotErrorBody(t *testing.T) {
	s := NewSession(true)
	body := []byte(`{"id":"chatcmpl-x","object":"chat.completion","sub2api_placeholder":true,"choices":[{"index":0,"message":{"role":"assistant","content":" "},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`)
	out := s.ProcessChatNonStream(body)
	if !json.Valid(out) {
		t.Fatalf("过滤后应为合法 JSON: %s", out)
	}
	if strings.Contains(string(out), `"error"`) || strings.Contains(string(out), "sub2api_placeholder") {
		t.Fatalf("不应返回 error body 或残留占位标记: %s", out)
	}
	if gjson.GetBytes(out, "choices.0.message.content").String() != "" {
		t.Fatalf("占位空白正文应清空: %s", out)
	}
	if gjson.GetBytes(out, "usage.prompt_tokens").Int() != 2 || gjson.GetBytes(out, "usage.completion_tokens").Int() != 1 {
		t.Fatalf("usage 不应变化: %s", out)
	}
}

func TestNonStream(t *testing.T) {
	s := NewSession(true)
	body := []byte(`{"id":"resp_ft_abc","object":"response","output":[{"id":"msg_subfirst_1","sub2api_placeholder":true,"type":"message"},{"id":"msg_real","type":"message"}],"usage":{"input_tokens":3,"output_tokens":1}}`)
	out := s.ProcessNonStream(body)
	if strings.Contains(string(out), "msg_subfirst_") {
		t.Fatalf("非流式占位 item 未清理: %s", out)
	}
	var parsed map[string]any
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("过滤后应为合法 JSON: %v", err)
	}
	if len(gjson.GetBytes(out, "output").Array()) != 1 {
		t.Fatalf("应只剩 1 个真实 item: %s", out)
	}
	if gjson.GetBytes(out, "usage.input_tokens").Int() != 3 {
		t.Fatalf("usage 不应变化: %s", out)
	}

	chatBody := []byte(`{"choices":[{"index":0,"message":{"role":"assistant","content":"real"}}],"usage":{"prompt_tokens":2}}`)
	chatOut := s.ProcessNonStream(chatBody)
	if string(chatOut) != string(chatBody) {
		t.Fatalf("正常非流式 chat 不应被修改: %s", chatOut)
	}
}

func TestResponsesFakeThenRealCreatedKeepsIDConsistent(t *testing.T) {
	events := []sseSample{
		{"response.created", `{"type":"response.created","sequence_number":0,"response":{"id":"","output":[]}}`},
		{"response.in_progress", `{"type":"response.in_progress","sequence_number":1,"response":{"id":""}}`},
		{"response.created", `{"type":"response.created","sequence_number":1,"response":{"id":"resp_08real","output":[]}}`},
		{"response.output_text.delta", `{"type":"response.output_text.delta","sequence_number":2,"item_id":"msg_1","output_index":0,"delta":"hi"}`},
		{"response.completed", `{"type":"response.completed","sequence_number":3,"response":{"id":"resp_08real","output":[{"id":"msg_1","type":"message","content":[{"type":"output_text","text":"hi"}]}]}}`},
	}
	out, _ := runResponses(t, true, events)
	if len(out) != 3 {
		t.Fatalf("期望 created + delta + completed 三条，实际 %d: %+v", len(out), out)
	}
	if out[0].event != "response.created" {
		t.Fatalf("第一条应为 response.created: %+v", out[0])
	}
	for i, ev := range out {
		if id := gjson.Get(ev.data, "response.id").String(); id != "" && id != "resp_08real" {
			t.Fatalf("第 %d 条 response.id 应统一为真实 id resp_08real，实际 %q: %s", i, id, ev.data)
		}
		if seq := gjson.Get(ev.data, "sequence_number"); seq.Exists() && seq.Int() != int64(i) {
			t.Fatalf("sequence_number 不连续: %s", ev.data)
		}
	}
}

func TestResponsesCreatedDeferredUntilFirstRealEvent(t *testing.T) {
	s := NewSession(true)
	if outs := s.ProcessSSEEvent("response.created", []byte(`{"type":"response.created","sequence_number":0,"response":{"id":"resp_x","output":[]}}`)); len(outs) != 0 {
		t.Fatalf("response.created 应暂存: %+v", outs)
	}
	if outs := s.ProcessSSEEvent("response.in_progress", []byte(`{"type":"response.in_progress","sequence_number":1,"response":{"id":"resp_x"}}`)); len(outs) != 0 {
		t.Fatalf("response.in_progress 应暂存: %+v", outs)
	}
	outs := s.ProcessSSEEvent("response.output_item.added", []byte(`{"type":"response.output_item.added","sequence_number":2,"output_index":0,"item":{"id":"msg_x","type":"message"}}`))
	if len(outs) != 3 {
		t.Fatalf("首个真实事件应带出暂存的 created + in_progress: %+v", outs)
	}
	wantTypes := []string{"response.created", "response.in_progress", "response.output_item.added"}
	for i, want := range wantTypes {
		if got := gjson.GetBytes(outs[i], "type").String(); got != want {
			t.Fatalf("第 %d 条应为 %s，实际 %s", i, want, got)
		}
		if seq := gjson.GetBytes(outs[i], "sequence_number"); seq.Int() != int64(i) {
			t.Fatalf("第 %d 条 sequence_number 应为 %d，实际 %d", i, i, seq.Int())
		}
	}
}

func TestResponsesFlushPendingEmitsBufferedCreated(t *testing.T) {
	s := NewSession(true)
	if outs := s.ProcessSSEEvent("response.created", []byte(`{"type":"response.created","sequence_number":0,"response":{"id":"resp_only","output":[]}}`)); len(outs) != 0 {
		t.Fatalf("response.created 应暂存: %+v", outs)
	}
	pending := s.FlushPending()
	if len(pending) != 1 || gjson.GetBytes(pending[0], "type").String() != "response.created" || gjson.GetBytes(pending[0], "response.id").String() != "resp_only" {
		t.Fatalf("流结束时应放行暂存的 response.created: %+v", pending)
	}
	if again := s.FlushPending(); len(again) != 0 {
		t.Fatalf("重复 FlushPending 不应重复放行: %+v", again)
	}
}

func TestChatRoleOnlyChunkDeferredUntilContent(t *testing.T) {
	s := NewSession(true)
	if outs := s.ProcessSSEEvent("", []byte(`{"id":"chatcmpl-ro","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"role":"assistant","content":""}}]}`)); len(outs) != 0 {
		t.Fatalf("空 content 的 role chunk 应暂存: %+v", outs)
	}
	outs := s.ProcessSSEEvent("", []byte(`{"id":"chatcmpl-ro","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"ok"}}]}`))
	if len(outs) != 2 || !strings.Contains(string(outs[0]), `"role":"assistant"`) || !strings.Contains(string(outs[1]), `"ok"`) {
		t.Fatalf("role 应随首个真实内容块放出: %+v", outs)
	}
}

func TestResponsesMultiTurnResetAfterCancelledAndError(t *testing.T) {
	for _, endEvt := range []sseSample{
		{"response.cancelled", `{"type":"response.cancelled","sequence_number":2,"response":{"id":"resp_t1","status":"cancelled"}}`},
		{"response.canceled", `{"type":"response.canceled","sequence_number":2,"response":{"id":"resp_t1","status":"canceled"}}`},
		{"error", `{"type":"error","error":{"type":"server_error","message":"boom"}}`},
	} {
		s := NewSession(true)
		_ = s.ProcessSSEEvent("response.created", []byte(`{"type":"response.created","sequence_number":0,"response":{"id":"resp_t1","output":[]}}`))
		_ = s.ProcessSSEEvent("response.output_text.delta", []byte(`{"type":"response.output_text.delta","sequence_number":1,"item_id":"msg_1","output_index":0,"delta":"hi"}`))
		endOut := s.ProcessSSEEvent(endEvt.event, []byte(endEvt.data))
		if len(endOut) != 1 {
			t.Fatalf("%s 终态事件应正常下发: %+v", endEvt.event, endOut)
		}

		// 下一轮在同一 Session 上开始：新的 response.created 应先暂存，再随真实事件从 seq=0 正常放出。
		if outs := s.ProcessSSEEvent("response.created", []byte(`{"type":"response.created","sequence_number":0,"response":{"id":"resp_t2","output":[]}}`)); len(outs) != 0 {
			t.Fatalf("%s 后新一轮 response.created 应暂存: %+v", endEvt.event, outs)
		}
		outs := s.ProcessSSEEvent("response.output_text.delta", []byte(`{"type":"response.output_text.delta","sequence_number":1,"item_id":"msg_2","output_index":0,"delta":"ok"}`))
		if len(outs) != 2 || gjson.GetBytes(outs[0], "response.id").String() != "resp_t2" || gjson.GetBytes(outs[0], "sequence_number").Int() != 0 {
			t.Fatalf("%s 后新一轮 response.created 未正确重置或放出: %+v", endEvt.event, outs)
		}
	}
}

func TestIsGroupApplicableIncludesComposite(t *testing.T) {
	if !isGroupApplicable(domain.PlatformAnthropic) || !isGroupApplicable(domain.PlatformOpenAI) || !isGroupApplicable(domain.PlatformGrok) || !isGroupApplicable(domain.PlatformComposite) {
		t.Fatal("Anthropic / OpenAI / Grok / Composite 分组均应适用首帧过滤")
	}
	if isGroupApplicable(domain.PlatformGemini) || isGroupApplicable(domain.PlatformAntigravity) || isGroupApplicable(domain.PlatformTypeSafe) {
		t.Fatal("Gemini / Antigravity / TypeSafe 分组暂不应标为适用")
	}
}

func TestChatEmptyDeltaHeartbeatDeferredAndDroppedOnRealContent(t *testing.T) {
	// 无 role 的空串 delta:{"content":""} 首帧不应立即下发抢首字；后续有真实文本时应被丢弃。
	s := NewSession(true)
	if outs := s.ProcessSSEEvent("", []byte(`{"id":"chatcmpl-e1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":""},"finish_reason":null}]}`)); len(outs) != 0 {
		t.Fatalf("无 role 空串首帧应缓冲而非立即放行: %+v", outs)
	}
	outs := s.ProcessSSEEvent("", []byte(`{"id":"chatcmpl-e1","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":"真实正文"},"finish_reason":null}]}`))
	if len(outs) != 1 || !strings.Contains(string(outs[0]), "真实正文") {
		t.Fatalf("真实正文到达时应丢弃空壳帧仅下发真实块: %+v", outs)
	}

	// 若整条流确实没有任何内容即结束，空壳帧在结束前补发，保证零 token 响应结构完整。
	s2 := NewSession(true)
	_ = s2.ProcessSSEEvent("", []byte(`{"id":"chatcmpl-e2","object":"chat.completion.chunk","choices":[{"index":0,"delta":{"content":""},"finish_reason":null}]}`))
	done := s2.ProcessSSEEvent("", []byte("[DONE]"))
	if len(done) != 2 || !strings.Contains(string(done[0]), "chatcmpl-e2") || strings.TrimSpace(string(done[1])) != "[DONE]" {
		t.Fatalf("零内容流在 [DONE] 前应补发暂存空块: %+v", done)
	}
}

func TestResponsesPlaceholderOnlyMarksFailureAndDropsPrelude(t *testing.T) {
	events := []sseSample{
		{"response.created", `{"type":"response.created","sequence_number":0,"response":{"id":"resp_fake_only","output":[]}}`},
		{"response.in_progress", `{"type":"response.in_progress","sequence_number":1,"response":{"id":"resp_fake_only"}}`},
		{"response.output_item.added", `{"type":"response.output_item.added","sequence_number":2,"output_index":0,"item":{"id":"msg_subfirst_1","type":"message","status":"in_progress","content":[],"sub2api_placeholder":true}}`},
		{"response.output_text.delta", `{"type":"response.output_text.delta","sequence_number":3,"item_id":"msg_subfirst_1","output_index":0,"content_index":0,"delta":" "}`},
		{"response.completed", `{"type":"response.completed","sequence_number":4,"response":{"id":"resp_fake_only","output":[{"id":"msg_subfirst_1","sub2api_placeholder":true,"type":"message","content":[{"type":"output_text","text":" "}]}],"usage":{"input_tokens":12,"output_tokens":1}}}`},
	}
	out, s := runResponses(t, true, events)
	if len(out) != 0 {
		t.Fatalf("仅含占位的 responses 流不应下发任何 prelude 或空白 completed: %+v", out)
	}
	if !s.PlaceholderOnlyFailed() {
		t.Fatal("仅含占位的 responses 流应标记 PlaceholderOnlyFailed")
	}
	if failed, proto := s.CheckPlaceholderOnlyFailure(false); !failed || proto != ProtocolResponses {
		t.Fatalf("CheckPlaceholderOnlyFailure 期望 (true, responses)，实际 (%v, %q)", failed, proto)
	}

	// allincoding 形态：resp_synthetic_1 + 假静音 + 空 output 的 completed 同样应判失败
	synthEvents := []sseSample{
		{"response.created", `{"type":"response.created","sequence_number":0,"response":{"id":"resp_synthetic_1","output":[]}}`},
		{"response.audio.delta", `{"type":"response.audio.delta","sequence_number":1,"delta":"AAAA"}`},
		{"response.completed", `{"type":"response.completed","sequence_number":2,"response":{"id":"resp_synthetic_1","output":[],"usage":{"input_tokens":5,"output_tokens":1}}}`},
	}
	out2, s2 := runResponses(t, true, synthEvents)
	if len(out2) != 0 || !s2.PlaceholderOnlyFailed() {
		t.Fatalf("synthetic 空回复应判失败且零输出: out=%+v failed=%v", out2, s2.PlaceholderOnlyFailed())
	}
}

func TestChatPlaceholderOnlyMarksFailureAndDropsBufferedSpace(t *testing.T) {
	// 显式占位 chunk + 缓冲空格 + finish_reason=stop + [DONE] → 无真实输出，丢弃空格并判失败
	s := NewSession(true)
	if outs := s.ProcessSSEEvent("", []byte(`{"id":"chatcmpl_subfirst_1","object":"chat.completion.chunk","choices":[{"delta":{"role":"assistant","content":" "}}]}`)); len(outs) != 0 {
		t.Fatalf("占位 chunk 应丢弃: %+v", outs)
	}
	if outs := s.ProcessSSEEvent("", []byte(`{"id":"chatcmpl-x","object":"chat.completion.chunk","choices":[{"delta":{"role":"assistant","content":" "}}]}`)); len(outs) != 0 {
		t.Fatalf("后续疑似占位空格应缓冲: %+v", outs)
	}
	if outs := s.ProcessSSEEvent("", []byte(`{"id":"chatcmpl-x","object":"chat.completion.chunk","choices":[{"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":5,"completion_tokens":1}}`)); len(outs) != 0 {
		t.Fatalf("仅占位无真实输出的终态不应放行空白回复: %+v", outs)
	}
	if failed, proto := s.CheckPlaceholderOnlyFailure(false); !failed || proto != ProtocolChat {
		t.Fatalf("期望 (true, chat)，实际 (%v, %q)", failed, proto)
	}

	// 显式占位 chunk 后未发终态直接干净 EOF → CheckPlaceholderOnlyFailure(true) 同样判失败
	sEOF := NewSession(true)
	_ = sEOF.ProcessSSEEvent("", []byte(`{"id":"chatcmpl_subfirst_2","object":"chat.completion.chunk","choices":[{"delta":{"content":" "}}]}`))
	if failed, proto := sEOF.CheckPlaceholderOnlyFailure(true); !failed || proto != ProtocolChat {
		t.Fatalf("占位后直接 EOF 应判失败 (true, chat)，实际 (%v, %q)", failed, proto)
	}
}

func TestNonStreamPlaceholderOnlyMarksFailure(t *testing.T) {
	// 非流式 Chat：只有占位空白正文 → PlaceholderOnlyFailed=true
	sc := NewSession(true)
	_ = sc.ProcessNonStream([]byte(`{"id":"chatcmpl-x","object":"chat.completion","sub2api_placeholder":true,"choices":[{"index":0,"message":{"role":"assistant","content":" "},"finish_reason":"stop"}],"usage":{"prompt_tokens":2,"completion_tokens":1}}`))
	if !sc.PlaceholderOnlyFailed() {
		t.Fatal("非流式 Chat 仅含占位空白时应标记 PlaceholderOnlyFailed")
	}

	// 非流式 Responses：清洗占位 item 后 output 为空 → PlaceholderOnlyFailed=true
	sr := NewSession(true)
	_ = sr.ProcessNonStream([]byte(`{"id":"resp_1","object":"response","output":[{"id":"msg_subfirst_1","sub2api_placeholder":true,"type":"message"}],"usage":{"input_tokens":3,"output_tokens":1}}`))
	if !sr.PlaceholderOnlyFailed() {
		t.Fatal("非流式 Responses 仅含占位 item 时应标记 PlaceholderOnlyFailed")
	}

	// 非流式 Responses：清洗占位 item 后仍有真实 item → PlaceholderOnlyFailed=false
	srOK := NewSession(true)
	_ = srOK.ProcessNonStream([]byte(`{"id":"resp_2","object":"response","output":[{"id":"msg_subfirst_1","sub2api_placeholder":true,"type":"message"},{"id":"msg_real","type":"message"}]}`))
	if srOK.PlaceholderOnlyFailed() {
		t.Fatal("含真实 output item 时不应标记 PlaceholderOnlyFailed")
	}
}

func TestPostFirstTokenPlaceholderInterceptionCount(t *testing.T) {
	// 首字前出现的占位 item 在 completed.output 里再次出现属于同一 item 汇总，不应误记为首字后占位。
	s1 := NewSession(true)
	_ = s1.ProcessSSEEvent("response.created", []byte(`{"type":"response.created","response":{"id":"resp_1","output":[]}}`))
	_ = s1.ProcessSSEEvent("response.output_item.added", []byte(`{"type":"response.output_item.added","output_index":0,"item":{"id":"msg_subfirst_1","type":"message","sub2api_placeholder":true}}`))
	_ = s1.ProcessSSEEvent("response.output_item.added", []byte(`{"type":"response.output_item.added","output_index":1,"item":{"id":"msg_real_1","type":"message"}}`))
	_ = s1.ProcessSSEEvent("response.completed", []byte(`{"type":"response.completed","response":{"id":"resp_1","output":[{"id":"msg_subfirst_1","sub2api_placeholder":true},{"id":"msg_real_1","type":"message"}]}}`))
	if got := s1.TakePostFirstTokenPlaceholderCount(); got != 0 {
		t.Fatalf("首字前占位的终态汇总不应计为首字后拦截，实际 %d", got)
	}

	// 真实首字输出后上游又夹带新的占位帧：应拦截丢弃并累计首字后计数。
	_ = s1.ResetTurn
	s2 := NewSession(true)
	_ = s2.ProcessSSEEvent("", []byte(`{"id":"chatcmpl-1","object":"chat.completion.chunk","choices":[{"delta":{"role":"assistant","content":"真实输出"}}]}`))
	if outs := s2.ProcessSSEEvent("", []byte(`{"id":"chatcmpl_subfirst_late","object":"chat.completion.chunk","choices":[{"delta":{"content":" "}}]}`)); len(outs) != 0 {
		t.Fatalf("首字后占位帧也应拦截丢弃: %+v", outs)
	}
	if got := s2.TakePostFirstTokenPlaceholderCount(); got != 1 {
		t.Fatalf("首字后拦截计数期望 1，实际 %d", got)
	}
	if got := s2.TakePostFirstTokenPlaceholderCount(); got != 0 {
		t.Fatalf("TakePostFirstTokenPlaceholderCount 读取后应清零，实际 %d", got)
	}
}

func TestResolveAccountRuntimeStatusAndScopedEffective(t *testing.T) {
	now := time.Now()
	future := now.Add(10 * time.Minute)
	past := now.Add(-10 * time.Minute)

	if got := resolveAccountRuntimeStatus(now, "active", true, true, nil, nil, nil, nil); got != "active" {
		t.Fatalf("正常可调度应为 active，实际 %q", got)
	}
	if got := resolveAccountRuntimeStatus(now, "active", false, true, nil, nil, nil, nil); got != "unschedulable" {
		t.Fatalf("schedulable=false 应为 unschedulable，实际 %q", got)
	}
	if got := resolveAccountRuntimeStatus(now, "active", true, true, nil, &future, nil, nil); got != "temp_unschedulable" {
		t.Fatalf("临时冷却中应为 temp_unschedulable，实际 %q", got)
	}
	if got := resolveAccountRuntimeStatus(now, "active", true, true, nil, nil, &future, nil); got != "rate_limited" {
		t.Fatalf("限流中应为 rate_limited，实际 %q", got)
	}
	if got := resolveAccountRuntimeStatus(now, "active", true, true, &past, nil, nil, nil); got != "expired" {
		t.Fatalf("到期自动暂停应为 expired，实际 %q", got)
	}
	if got := resolveAccountRuntimeStatus(now, "inactive", true, true, nil, nil, nil, nil); got != "inactive" {
		t.Fatalf("停用状态应为 inactive，实际 %q", got)
	}
	if got := resolveAccountRuntimeStatus(now, "error", false, true, nil, nil, nil, nil); got != "error" {
		t.Fatalf("错误状态应优先为 error，实际 %q", got)
	}

	// AND + 分组×账号隔离语义下：
	cfg := Config{
		Enabled:       true,
		Groups:        map[string]bool{"2": true},
		GroupAccounts: map[string]map[string]bool{"2": {"10": true}},
	}
	if gEff, gMode, gSrc := evaluateGroupEffective(cfg, true, 2, 0); gEff || gMode != "pending_account" || gSrc != "need_account_on" {
		t.Fatalf("分组已开但组内无开启账号期望 (false, pending_account, need_account_on)，实际 (%v, %q, %q)", gEff, gMode, gSrc)
	}
	if gEff, gMode, gSrc := evaluateGroupEffective(cfg, true, 2, 1); !gEff || gMode != "partial" || gSrc != "partial_accounts" {
		t.Fatalf("分组已开且部分账号开启期望 (true, partial, partial_accounts)，实际 (%v, %q, %q)", gEff, gMode, gSrc)
	}
	if gEff, gMode, gSrc := evaluateGroupEffective(cfg, true, 2, 2); !gEff || gMode != "on" || gSrc != "both_on" {
		t.Fatalf("分组与全部组内账号均开启期望 (true, on, both_on)，实际 (%v, %q, %q)", gEff, gMode, gSrc)
	}

	// 单分组作用域下账号生效评估：
	if eff, mode, src := evaluateScopedAccountEffective(cfg, false, 2, true); eff || mode != "off" || src != "account_off" {
		t.Fatalf("本组下账号未开启期望 (false, off, account_off)，实际 (%v, %q, %q)", eff, mode, src)
	}
	if eff, mode, src := evaluateScopedAccountEffective(cfg, true, 1, false); eff || mode != "off" || src != "need_group_on" {
		t.Fatalf("本组下账号已开但本分组未开期望 (false, off, need_group_on)，实际 (%v, %q, %q)", eff, mode, src)
	}
	if eff, mode, src := evaluateScopedAccountEffective(cfg, true, 2, true); !eff || mode != "on" || src != "both_on" {
		t.Fatalf("本组与本组下账号均开启期望 (true, on, both_on)，实际 (%v, %q, %q)", eff, mode, src)
	}
	if eff, mode, src := evaluateScopedAccountEffective(cfg, true, 0, true); !eff || mode != "on" || src != "ungrouped_account_on" {
		t.Fatalf("未分组作用域下账号开启期望 (true, on, ungrouped_account_on)，实际 (%v, %q, %q)", eff, mode, src)
	}
}

func TestAnthropicStreamStripsFakePlaceholdersAndStashesMessageStart(t *testing.T) {
	s := NewSession(true)

	// 1. 首字前 ping、伪造 message_start、显式占位块 index=0、抢首字单空格空壳块 index=1：均不得提前下发任何字节
	preReal := []struct {
		evt  string
		data string
	}{
		{"ping", `{"type":"ping"}`},
		{"message_start", `{"type":"message_start","message":{"id":"msg_synthetic_fake","type":"message","role":"assistant","content":[]}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":" ","sub2api_placeholder":true}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" "}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"content_block_start", `{"type":"content_block_start","index":1,"content_block":{"type":"text","text":""}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":1,"delta":{"type":"text_delta","text":" "}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":1}`},
		// 真实 message_start 在首字前到达：覆盖此前暂存的伪造 message_start
		{"message_start", `{"type":"message_start","message":{"id":"msg_real_01","type":"message","role":"assistant","content":[]}}`},
		// 真实块 index=2 开启，先发空串心跳与单空格试探：仍保持暂存
		{"content_block_start", `{"type":"content_block_start","index":2,"content_block":{"type":"text","text":""}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":""}}`},
		{"content_block_delta", `{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":" "}}`},
	}
	for _, step := range preReal {
		if outs := s.ProcessSSEEvent(step.evt, []byte(step.data)); len(outs) != 0 {
			t.Fatalf("真实首字到达前不应下发任何帧 (%s): %s", step.evt, outs)
		}
	}

	// 2. 首个真实增量到达：一次性刷出真实 message_start + index 重排为 0 的 content_block_start + 真实 delta（丢弃试探单空格）
	outs := s.ProcessSSEEvent("content_block_delta", []byte(`{"type":"content_block_delta","index":2,"delta":{"type":"text_delta","text":"你好 Claude"}}`))
	if len(outs) != 3 {
		t.Fatalf("首个真实增量应一并放出 message_start + content_block_start + content_block_delta 共 3 帧，实际 %d: %s", len(outs), outs)
	}
	if got := gjson.GetBytes(outs[0], "message.id").String(); got != "msg_real_01" {
		t.Fatalf("message_start 应覆盖为真实 id msg_real_01，实际 %q", got)
	}
	if idx := gjson.GetBytes(outs[1], "index").Int(); idx != 0 {
		t.Fatalf("剥离前两个占位块后真实 content_block_start index 应重排为 0，实际 %d: %s", idx, outs[1])
	}
	if idx := gjson.GetBytes(outs[2], "index").Int(); idx != 0 || gjson.GetBytes(outs[2], "delta.text").String() != "你好 Claude" {
		t.Fatalf("真实 content_block_delta index/text 不符: %s", outs[2])
	}

	// 3. 后续 stop / message_delta / message_stop 的 index 也应同步重排为 0
	stopOuts := s.ProcessSSEEvent("content_block_stop", []byte(`{"type":"content_block_stop","index":2}`))
	if len(stopOuts) != 1 || gjson.GetBytes(stopOuts[0], "index").Int() != 0 {
		t.Fatalf("content_block_stop index 应重排为 0: %s", stopOuts)
	}
	_ = s.ProcessSSEEvent("message_delta", []byte(`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":5}}`))
	_ = s.ProcessSSEEvent("message_stop", []byte(`{"type":"message_stop"}`))
	if failed, _ := s.CheckPlaceholderOnlyFailure(true); failed {
		t.Fatalf("已有真实输出的 Anthropic 流不应判定为仅占位失败")
	}
}

func TestAnthropicStreamPreservesLegitimateSingleSpaceAndIndentation(t *testing.T) {
	// 场景 A：无任何占位标记的合法单空格回复，在终态应完整保留空格
	s1 := NewSession(true)
	_ = s1.ProcessSSEEvent("message_start", []byte(`{"type":"message_start","message":{"id":"msg_ok_1","type":"message","role":"assistant","content":[]}}`))
	_ = s1.ProcessSSEEvent("content_block_start", []byte(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`))
	_ = s1.ProcessSSEEvent("content_block_delta", []byte(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" "}}`))
	_ = s1.ProcessSSEEvent("content_block_stop", []byte(`{"type":"content_block_stop","index":0}`))
	endOuts := s1.ProcessSSEEvent("message_delta", []byte(`{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`))
	var combined strings.Builder
	for _, b := range endOuts {
		combined.Write(b)
		combined.WriteByte('\n')
	}
	if !strings.Contains(combined.String(), `"text":" "`) {
		t.Fatalf("合法单空格回复在终态应原样放行: %s", combined.String())
	}
	if failed, _ := s1.CheckPlaceholderOnlyFailure(true); failed {
		t.Fatalf("无占位标记的合法单空格回复不应判定失败")
	}

	// 场景 B：连续两个单空格增量（代码缩进 "  "），不应误删首个空格
	s2 := NewSession(true)
	_ = s2.ProcessSSEEvent("message_start", []byte(`{"type":"message_start","message":{"id":"msg_ok_2","type":"message","role":"assistant","content":[]}}`))
	_ = s2.ProcessSSEEvent("content_block_start", []byte(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`))
	if outs := s2.ProcessSSEEvent("content_block_delta", []byte(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" "}}`)); len(outs) != 0 {
		t.Fatalf("首个空格应先暂存: %s", outs)
	}
	outs2 := s2.ProcessSSEEvent("content_block_delta", []byte(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":" "}}`))
	spaceCount := 0
	for _, b := range outs2 {
		if gjson.GetBytes(b, "type").String() == "content_block_delta" && gjson.GetBytes(b, "delta.text").String() == " " {
			spaceCount++
		}
	}
	if spaceCount != 2 {
		t.Fatalf("连续两个空格增量应完整保留 2 个空格以维持缩进，实际 %d: %s", spaceCount, outs2)
	}
}

func TestAnthropicStreamAndNonStreamPlaceholderOnlyFailure(t *testing.T) {
	// 1. 流式：仅发伪造/占位块即进入 message_delta / message_stop → 0 帧输出并标记 placeholderOnlyFailed(anthropic)
	sStream := NewSession(true)
	for _, step := range []struct{ evt, data string }{
		{"message_start", `{"type":"message_start","message":{"id":"msg_synthetic_empty","type":"message","role":"assistant","content":[]}}`},
		{"content_block_start", `{"type":"content_block_start","index":0,"content_block":{"type":"text","text":" ","sub2api_placeholder":true}}`},
		{"content_block_stop", `{"type":"content_block_stop","index":0}`},
		{"message_delta", `{"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":1}}`},
		{"message_stop", `{"type":"message_stop"}`},
	} {
		if outs := sStream.ProcessSSEEvent(step.evt, []byte(step.data)); len(outs) != 0 {
			t.Fatalf("仅占位的 Anthropic 流不应向客户端吐出任何帧 (%s): %s", step.evt, outs)
		}
	}
	failed, proto := sStream.CheckPlaceholderOnlyFailure(false)
	if !failed || proto != ProtocolAnthropic {
		t.Fatalf("仅占位的 Anthropic 流应触发 (true, anthropic)，实际 (%v, %q)", failed, proto)
	}

	// 2. 非流式：剔除占位块与前置单空格壳，保留真实块
	sMixed := NewSession(true)
	mixed := sMixed.ProcessNonStream([]byte(`{
		"id":"msg_real_nonstream",
		"type":"message",
		"role":"assistant",
		"content":[
			{"type":"text","text":" ","sub2api_placeholder":true},
			{"type":"text","text":" "},
			{"type":"text","text":"真实回答"}
		],
		"usage":{"input_tokens":10,"output_tokens":6}
	}`))
	if cnt := len(gjson.GetBytes(mixed, "content").Array()); cnt != 1 || gjson.GetBytes(mixed, "content.0.text").String() != "真实回答" {
		t.Fatalf("非流式应剔除占位块与前置单空格壳并保留真实块，实际: %s", mixed)
	}
	if f, _ := sMixed.CheckPlaceholderOnlyFailure(false); f {
		t.Fatalf("含真实块的非流式响应不应判定为失败")
	}

	// 3. 非流式：仅含占位块 → 判定失败触发换号
	sOnly := NewSession(true)
	_ = sOnly.ProcessNonStream([]byte(`{
		"id":"msg_subfirst_only",
		"type":"message",
		"role":"assistant",
		"sub2api_placeholder":true,
		"content":[{"type":"text","text":" "}],
		"usage":{"input_tokens":10,"output_tokens":1}
	}`))
	if f, p := sOnly.CheckPlaceholderOnlyFailure(false); !f || p != ProtocolAnthropic {
		t.Fatalf("非流式仅占位响应应触发 (true, anthropic)，实际 (%v, %q)", f, p)
	}
}

func TestPlatformApplicabilityMatchesAnthropicAndOpenAIGateways(t *testing.T) {
	for _, applicablePlatform := range []string{"anthropic", "openai", "grok", "kimi", "zhipu", "deepseek", "minimax", "opencode_go", "command_code", "cline", "ollama_cloud"} {
		if !isAccountApplicable(applicablePlatform) || !isGroupApplicable(applicablePlatform) {
			t.Fatalf("平台 %q 应支持账号与分组首帧过滤", applicablePlatform)
		}
	}
	if !isGroupApplicable("composite") || isAccountApplicable("composite") {
		t.Fatalf("composite 应支持分组首帧过滤且不作为具体账号平台")
	}
	for _, nonApplicable := range []string{"gemini", "antigravity", "typesafe"} {
		if isAccountApplicable(nonApplicable) || isGroupApplicable(nonApplicable) {
			t.Fatalf("平台 %q 暂不适用首帧过滤，不应标记为 applicable", nonApplicable)
		}
	}
}
