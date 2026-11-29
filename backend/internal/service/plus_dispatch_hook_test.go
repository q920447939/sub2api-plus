//go:build unit

package service

import (
	"context"
	"testing"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/Wei-Shaw/sub2api/internal/pkg/ctxkey"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/alloc"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch/hook"
	"github.com/stretchr/testify/require"
)

// plusHookAdapter 和 plus/dispatch 模块里的转接一样：用真实的钩子引擎
type plusHookAdapter struct{ *hook.Engine }

func (a plusHookAdapter) FilterAccounts(ctx context.Context, q PlusDispatchQuery, ids []int64, supports []bool) ([]bool, []int, bool) {
	return a.Engine.FilterAccounts(ctx, hook.Request{GroupID: q.GroupID, Model: q.Model}, ids, supports)
}

func usePlusRules(t *testing.T, rules ...alloc.BaseRule) *hook.Engine {
	t.Helper()
	e := hook.New()
	e.SetEnabled(true)
	e.Replace(rules)
	SetPlusDispatchFilter(plusHookAdapter{e})
	t.Cleanup(func() { plusDispatch.Store(nil) })
	return e
}

func withModel(model string) context.Context {
	return context.WithValue(context.Background(), ctxkey.Model, model)
}

// 真实流量测试发现的问题：OpenAI legacy 负载感知选号的粘性层自己读绑定、只认整个分组暂停，
// gpt-6-sol 在 xg-gpt-1 上暂停后，撞上老会话的请求照样落到 xg-gpt-1。
func TestPlusDispatchOpenAIStickyPausedOnModelMovesSession(t *testing.T) {
	groupID := int64(9105)
	usePlusRules(t,
		alloc.BaseRule{GroupID: groupID, AccountID: 1, Model: "gpt-6-sol", Weight: 0},
		alloc.BaseRule{GroupID: groupID, AccountID: 1, Model: "gpt-6.1-sol", Weight: 4},
	)
	repo := groupAwareStubOpenAIAccountRepo{stubOpenAIAccountRepo{accounts: []Account{
		{ID: 1, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, Concurrency: 1, AccountGroups: []AccountGroup{{GroupID: groupID}}},
		{ID: 2, Platform: PlatformOpenAI, Status: StatusActive, Schedulable: true, Concurrency: 1, AccountGroups: []AccountGroup{{GroupID: groupID}}},
	}}}
	for _, tc := range []struct {
		model string
		want  int64
	}{
		{"gpt-6-sol", 2},   // 绑定的账号在这个模型上暂停：换号，并改绑到接住它的账号
		{"gpt-6.1-sol", 1}, // 只是调了权重：老会话照常粘住
		{"", 1},            // 不知道模型：只认整个分组暂停
	} {
		cache := &stubGatewayCache{sessionBindings: map[string]int64{"openai:sess": 1}}
		svc := &OpenAIGatewayService{accountRepo: repo, cache: cache, concurrencyService: NewConcurrencyService(stubConcurrencyCache{})}
		sel, err := svc.SelectAccountWithLoadAwareness(withModel(tc.model), &groupID, "sess", tc.model, nil)
		require.NoError(t, err, tc.model)
		require.NotNil(t, sel)
		require.Equal(t, tc.want, sel.Account.ID, tc.model)
		require.Equal(t, tc.want, cache.sessionBindings["openai:sess"], "%s: session must stay on / move to the serving account", tc.model)
		if sel.ReleaseFunc != nil {
			sel.ReleaseFunc()
		}
	}
}

// 真实流量测试发现的问题：OpenAI 的「账号在不在分组」不只用在粘性上，选中后查库复核每个候选都会调。之前在那里认暂停，
// 名单层「只剩暂停的、照常保留」留下的候选在复核时全部被拒，两个账号都暂停（没勾一起停掉）时请求全部 503。
func TestPlusDispatchOpenAISoftPausedLastAccountsStillServe(t *testing.T) {
	groupID := int64(9108)
	usePlusRules(t,
		alloc.BaseRule{GroupID: groupID, AccountID: 1, Weight: 0},
		alloc.BaseRule{GroupID: groupID, AccountID: 2, Weight: 0},
	)
	a1 := &Account{ID: 1, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, AccountGroups: []AccountGroup{{GroupID: groupID}}}
	a2 := &Account{ID: 2, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 1, GroupIDs: []int64{groupID}, AccountGroups: []AccountGroup{{GroupID: groupID}}}
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{*a1, *a2}},
		cache:              &schedulerTestGatewayCache{},
		schedulerSnapshot:  &SchedulerSnapshotService{cache: &openAISnapshotCacheStub{snapshotAccounts: []*Account{a1, a2}, accountsByID: map[int64]*Account{1: a1, 2: a2}}},
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}
	sel, err := svc.SelectAccountWithLoadAwareness(withModel("gpt-6-sol"), &groupID, "", "gpt-6-sol", nil)
	require.NoError(t, err)
	require.NotNil(t, sel)
	require.NotNil(t, sel.Account)
	if sel.ReleaseFunc != nil {
		sel.ReleaseFunc()
	}
}

// 名单层只排顺序、不只留一个：老会话（粘性层在名单里找绑定的账号）和换号重试（上游有排除名单）都不需要特别认出来。
// 真实流量测出来的老问题：之前抽中一个就只留它，老会话在账号之间来回跳，重试抽中刚失败的账号、名单被清空，客户端拿到 502。
func TestPlusDispatchKeepsEveryoneAndOnlyRanks(t *testing.T) {
	g := int64(9106)
	usePlusRules(t, alloc.BaseRule{GroupID: g, AccountID: 7, Weight: 1}, alloc.BaseRule{GroupID: g, AccountID: 8, Weight: 1})
	accounts := []Account{{ID: 7, Platform: PlatformAnthropic, Priority: 50}, {ID: 8, Platform: PlatformAnthropic, Priority: 50}}
	out := plusApplyDispatch(withModel("claude-haiku-5-5"), &g, accounts)
	require.Len(t, out, 2)
	require.ElementsMatch(t, []int{1, 2}, []int{out[0].Priority, out[1].Priority}, "priority is rewritten to the drawn order")
	require.Equal(t, 50, accounts[0].Priority, "the shared snapshot must not be modified")
}

// Gemini 显式缓存的请求先取一次名单算排除名单，再选号；改名单会让两次对不上，请求只能去存缓存的账号，不改名单
func TestPlusDispatchSkipsGeminiCachedContentRequests(t *testing.T) {
	g := int64(9107)
	usePlusRules(t, alloc.BaseRule{GroupID: g, AccountID: 8, Weight: 0})
	accounts := []Account{{ID: 7, Platform: PlatformGemini}, {ID: 8, Platform: PlatformGemini}, {ID: 9, Platform: PlatformGemini}}
	require.Len(t, plusApplyDispatch(WithGeminiCachedContentBound(withModel("gemini-x")), &g, accounts), 3)
	out := plusApplyDispatch(withModel("gemini-x"), &g, accounts)
	require.Len(t, out, 3, "zero-weight account stays in the list")
	require.Equal(t, int64(8), out[1].ID)
	require.Equal(t, 3, out[1].Priority, "zero-weight account ranks after every serving account")
}

func TestPlusDispatchPreviousResponsePausedOnModel(t *testing.T) {
	ctx := context.Background()
	groupID := int64(9109)
	account := Account{
		ID: 1001, Platform: PlatformOpenAI, Type: AccountTypeAPIKey, Status: StatusActive, Schedulable: true, Concurrency: 2,
		Extra: map[string]any{"openai_apikey_responses_websockets_v2_enabled": true},
	}
	cfg := &config.Config{}
	cfg.Gateway.OpenAIWS.Enabled = true
	cfg.Gateway.OpenAIWS.APIKeyEnabled = true
	cfg.Gateway.OpenAIWS.ResponsesWebsocketsV2 = true
	cfg.Gateway.OpenAIWS.StickyResponseIDTTLSeconds = 3600
	svc := &OpenAIGatewayService{
		accountRepo:        schedulerTestOpenAIAccountRepo{accounts: []Account{account}},
		cache:              &schedulerTestGatewayCache{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(schedulerTestConcurrencyCache{}),
	}
	require.NoError(t, svc.getOpenAIWSStateStore().BindResponseAccount(ctx, groupID, "resp_1", account.ID, time.Hour))
	resolve := func(model string) int64 {
		id, _, _, _ := svc.resolveAccountByPreviousResponseIDForCapability(withModel(model), &groupID, "resp_1", model, nil, "", false)
		return id
	}
	require.Equal(t, account.ID, resolve("gpt-5.1"), "no rules: continuation goes back to its account")
	usePlusRules(t, alloc.BaseRule{GroupID: groupID, AccountID: account.ID, Model: "gpt-5.1", Weight: 0})
	require.Zero(t, resolve("gpt-5.1"), "paused on this model: continuation leaves the account, like a whole-group pause")
	require.Equal(t, account.ID, resolve("gpt-5.2"), "other models are not affected")
}

// ---------- Claude 负载感知选号：分配表通过改写 Priority 驱动上游 Layer 2 ----------

func claudeDispatchService(t *testing.T, groupID int64, conc *mockConcurrencyCache, accounts ...Account) *GatewayService {
	t.Helper()
	repo := &mockAccountRepoForPlatform{accounts: accounts, accountsByID: map[int64]*Account{}}
	for i := range repo.accounts {
		repo.accountsByID[repo.accounts[i].ID] = &repo.accounts[i]
	}
	cfg := testConfig()
	cfg.Gateway.Scheduling.LoadBatchEnabled = true
	return &GatewayService{
		accountRepo:        repo,
		groupRepo:          &mockGroupRepoForGateway{groups: map[int64]*Group{groupID: {ID: groupID, Platform: PlatformAnthropic, Status: StatusActive, Hydrated: true}}},
		cache:              &mockGatewayCacheForPlatform{},
		cfg:                cfg,
		concurrencyService: NewConcurrencyService(conc),
	}
}

func claudeAccount(id int64, priority int) Account {
	return Account{ID: id, Platform: PlatformAnthropic, Priority: priority, Status: StatusActive, Schedulable: true, Concurrency: 5}
}

// 分配表决定流量，上游优先级不再起作用：账号 2 优先级更低（数字更大），权重 3:1 时照样接大头
func TestPlusDispatchClaudeSharesOverrideUpstreamPriority(t *testing.T) {
	g := int64(9201)
	usePlusRules(t, alloc.BaseRule{GroupID: g, AccountID: 1, Weight: 1}, alloc.BaseRule{GroupID: g, AccountID: 2, Weight: 3})
	svc := claudeDispatchService(t, g, &mockConcurrencyCache{}, claudeAccount(1, 1), claudeAccount(2, 9))
	picks := map[int64]int{}
	for i := 0; i < 2000; i++ {
		sel, err := svc.SelectAccountWithLoadAwareness(withModel("claude-sonnet"), &g, "", "claude-sonnet", nil, "", 0)
		require.NoError(t, err)
		picks[sel.Account.ID]++
		if sel.ReleaseFunc != nil {
			sel.ReleaseFunc()
		}
	}
	require.InDelta(t, 1500, picks[2], 120, "account 2 should get ~75%%: %v", picks)
}

// 抽中的账号满了（抢不到槽位）：立即按顺序换下一个，不排队等它
func TestPlusDispatchClaudeFullAccountOverflowsToNext(t *testing.T) {
	g := int64(9202)
	usePlusRules(t, alloc.BaseRule{GroupID: g, AccountID: 1, Weight: 1000}, alloc.BaseRule{GroupID: g, AccountID: 2, Weight: 1})
	conc := &mockConcurrencyCache{acquireResults: map[int64]bool{1: false}}
	svc := claudeDispatchService(t, g, conc, claudeAccount(1, 1), claudeAccount(2, 1))
	for i := 0; i < 50; i++ {
		sel, err := svc.SelectAccountWithLoadAwareness(withModel("claude-sonnet"), &g, "", "claude-sonnet", nil, "", 0)
		require.NoError(t, err)
		require.Equal(t, int64(2), sel.Account.ID)
		require.True(t, sel.Acquired, "overflow takes a slot on the next account instead of waiting for the full one")
	}
}
