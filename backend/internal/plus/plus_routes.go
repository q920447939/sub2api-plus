// plus_routes.go — [plus] registers plus module routes onto the main router.
// Called with one line from backend/internal/server/router.go — the only upstream touch.
package plus

import (
	"context"
	"database/sql"
	"log"

	"github.com/Wei-Shaw/sub2api/internal/plus/channelstatus"
	"github.com/Wei-Shaw/sub2api/internal/plus/checkin"
	"github.com/Wei-Shaw/sub2api/internal/plus/dispatch"
	"github.com/Wei-Shaw/sub2api/internal/plus/emailverify"
	"github.com/Wei-Shaw/sub2api/internal/plus/feedback"
	"github.com/Wei-Shaw/sub2api/internal/plus/firstframe"
	"github.com/Wei-Shaw/sub2api/internal/plus/iq"
	"github.com/Wei-Shaw/sub2api/internal/plus/opshub"
	"github.com/Wei-Shaw/sub2api/internal/plus/outreach"
	"github.com/Wei-Shaw/sub2api/internal/plus/points"
	"github.com/Wei-Shaw/sub2api/internal/plus/slotmachine"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

// RegisterRoutes attaches all plus-module endpoints under /api/v1/plus.
// The jwtAuth middleware ensures the user is authenticated before any plus endpoint runs.
func RegisterRoutes(
	v1 *gin.RouterGroup,
	jwtAuth gin.HandlerFunc,
	adminAuth gin.HandlerFunc,
	apiKey *service.APIKeyService,
	sub *service.SubscriptionService,
	settings *service.SettingService,
	userSvc *service.UserService,
	emailSvc *service.EmailService,
	ops *service.OpsService,
) {
	h := NewHandler(apiKey, sub, settings)

	plus := v1.Group("/plus")
	plus.Use(jwtAuth)
	{
		// POST /api/v1/plus/menu/launch  Body: { "menu_id": "<id>" }
		plus.POST("/menu/launch", h.HandleKeyLaunch)
	}

	// 积分乐园：积分、签到、幸运九宫格共用同一个 DB 连接；points 失败则全部跳过
	pointsSvc := registerPoints(v1, plus, adminAuth, sub, apiKey)
	if pointsSvc != nil {
		checkinSvc := registerCheckin(v1, plus, adminAuth, sub, pointsSvc)
		registerSlot(v1, plus, adminAuth, sub, apiKey, pointsSvc, checkinSvc)
	}

	csSvc := registerChannelStatus(v1, plus, adminAuth, sub)
	registerIQ(v1, plus, adminAuth, sub, apiKey)
	dispSvc := registerDispatch(v1, adminAuth, sub, ops)
	registerFeedback(v1, plus, adminAuth, sub, pointsSvc != nil)
	registerEmailVerify(v1, plus, adminAuth, sub, settings, userSvc, emailSvc, pointsSvc != nil)
	registerOpsHub(v1, sub, ops, csSvc, dispSvc)
	registerFirstFrame(v1, adminAuth, sub)
}

// registerEmailVerify wires 邮箱验证补齐模块。积分模块不可用时仍可使用，只是不发奖励。
func registerEmailVerify(v1, userGroup *gin.RouterGroup, adminAuth gin.HandlerFunc, sub *service.SubscriptionService, settings *service.SettingService, userSvc *service.UserService, emailSvc *service.EmailService, withPoints bool) {
	db, err := service.PlusSQLDB(sub)
	if err != nil {
		log.Printf("[plus.emailverify] disabled: %v", err)
		return
	}
	admin := v1.Group("/plus/admin")
	admin.Use(adminAuth)
	pub := v1.Group("/plus")
	// 两个模块各管各的设置，互不 import；只在这里通过对方声明的接口接线：
	//   触达中心 → 邮箱验证：签发验证 token、标记无效邮箱、读验证奖励（outreach.Verification）
	//   邮箱验证 → 触达中心：发验证邀请邮件（emailverify.InviteMailer）
	ev := emailverify.Register(db, withPoints, pub, userGroup, admin, userSvc, emailSvc, settings)
	oc := outreach.Register(db, withPoints, pub, userGroup, admin, emailSvc, settings, ev)
	ev.SetInviteMailer(oc)
}

// registerFeedback wires 用户反馈中心。积分模块不可用时仍可使用，只是结案不能发积分。
func registerFeedback(v1, userGroup *gin.RouterGroup, adminAuth gin.HandlerFunc, sub *service.SubscriptionService, withPoints bool) {
	db, err := service.PlusSQLDB(sub)
	if err != nil {
		log.Printf("[plus.feedback] disabled: %v", err)
		return
	}
	admin := v1.Group("/plus/admin")
	admin.Use(adminAuth)
	feedback.Register(db, withPoints, userGroup, admin)
}

// registerDispatch wires 上游调度台（检测 + 判定 + 待处理 + 调度调整 + 操作记录），只有管理端接口。
func registerDispatch(v1 *gin.RouterGroup, adminAuth gin.HandlerFunc, sub *service.SubscriptionService, ops *service.OpsService) *dispatch.Service {
	db, err := service.PlusSQLDB(sub)
	if err != nil {
		log.Printf("[plus.dispatch] disabled: %v", err)
		return nil
	}
	admin := v1.Group("/plus/admin")
	admin.Use(adminAuth)
	return dispatch.Register(db, v1, admin, ops)
}

// registerIQ wires 模型智商检测（鹈鹕画图画廊 + 定时检测）。
func registerIQ(v1, userGroup *gin.RouterGroup, adminAuth gin.HandlerFunc, sub *service.SubscriptionService, apiKey *service.APIKeyService) {
	db, err := service.PlusSQLDB(sub)
	if err != nil {
		log.Printf("[plus.iq] disabled: %v", err)
		return
	}
	admin := v1.Group("/plus/admin")
	admin.Use(adminAuth)
	iq.Register(db, apiKey, v1, userGroup, admin)
}

// registerChannelStatus wires 渠道状态（读上游 V2 预聚合表，独立配置）。
func registerChannelStatus(v1, userGroup *gin.RouterGroup, adminAuth gin.HandlerFunc, sub *service.SubscriptionService) *channelstatus.Service {
	db, err := service.PlusSQLDB(sub)
	if err != nil {
		log.Printf("[plus.channelstatus] disabled: %v", err)
		return nil
	}
	admin := v1.Group("/plus/admin")
	admin.Use(adminAuth)
	return channelstatus.Register(db, userGroup, admin)
}

// registerOpsHub wires 只读 Ops Hub 快照端点（直挂 v1，独立 OPSHUB_READ_TOKEN 鉴权）。
func registerOpsHub(v1 *gin.RouterGroup, sub *service.SubscriptionService, ops *service.OpsService, csSvc *channelstatus.Service, dispSvc *dispatch.Service) {
	var db *sql.DB
	if sub != nil {
		if d, err := service.PlusSQLDB(sub); err == nil {
			db = d
		} else {
			log.Printf("[plus.opshub] sql db unavailable: %v", err)
		}
	}
	opshub.Register(v1, db, ops, csSvc, dispSvc)
}

// registerPoints wires the points module. Returns nil on failure (disables dependents).
func registerPoints(v1, userGroup *gin.RouterGroup, adminAuth gin.HandlerFunc, sub *service.SubscriptionService, _ *service.APIKeyService) *points.Service {
	db, err := service.PlusSQLDB(sub)
	if err != nil {
		log.Printf("[plus.points] disabled: %v", err)
		return nil
	}
	svc := points.NewService(points.NewRepository(db))
	h := points.NewHandler(svc)
	h.RegisterUserRoutes(userGroup)

	admin := v1.Group("/plus/admin")
	admin.Use(adminAuth)
	h.RegisterAdminRoutes(admin)

	points.NewWorker(svc).Start(context.Background())

	// 兑换卡密送积分：上游兑换事务提交后同步回调，失败只记日志，由 points worker 定时补偿
	service.SetPlusRedeemHook(func(ctx context.Context, ev service.PlusRedeemEvent) {
		if err := svc.HandleRedeem(ctx, points.RedeemEvent{
			UserID: ev.UserID, CodeID: ev.CodeID, Code: ev.Code, Type: ev.Type, Value: ev.Value, Source: ev.Source,
		}); err != nil {
			log.Printf("[plus.points] redeem bonus for code %d: %v", ev.CodeID, err)
		}
	})
	return svc
}

// registerCheckin wires the daily check-in module.
func registerCheckin(v1, userGroup *gin.RouterGroup, adminAuth gin.HandlerFunc, sub *service.SubscriptionService, pointsSvc *points.Service) *checkin.Service {
	db, err := service.PlusSQLDB(sub)
	if err != nil {
		log.Printf("[plus.checkin] disabled: %v", err)
		return nil
	}
	svc := checkin.NewService(checkin.NewRepository(db), pointsSvc)
	pointsSvc.RegisterEarnWay(svc.EarnWay)
	h := checkin.NewHandler(svc)
	h.RegisterUserRoutes(userGroup)

	admin := v1.Group("/plus/admin")
	admin.Use(adminAuth)
	h.RegisterAdminRoutes(admin)
	return svc
}

// registerSlot wires the 幸运九宫格 module. checkinSvc 提供连签加成，为 nil 时不启用加成。
func registerSlot(v1, userGroup *gin.RouterGroup, adminAuth gin.HandlerFunc, sub *service.SubscriptionService, apiKey *service.APIKeyService, pointsSvc *points.Service, checkinSvc *checkin.Service) {
	db, err := service.PlusSQLDB(sub)
	if err != nil {
		log.Printf("[plus.slotmachine] disabled: %v", err)
		return
	}
	var boost slotmachine.StreakBoostSource
	if checkinSvc != nil {
		boost = checkinSvc
	}
	svc := slotmachine.NewService(slotmachine.NewRepository(db), pointsSvc, service.PlusBalanceInvalidator{Sub: sub, APIKey: apiKey}, boost)
	h := slotmachine.NewHandler(svc)
	h.RegisterUserRoutes(userGroup)

	admin := v1.Group("/plus/admin")
	admin.Use(adminAuth)
	h.RegisterAdminRoutes(admin)

	slotmachine.NewWorker(svc).Start(context.Background())
}

// registerFirstFrame wires 首帧过滤（全局/分组/账号三级开关 + 上游占位事件剥离）。
func registerFirstFrame(v1 *gin.RouterGroup, adminAuth gin.HandlerFunc, sub *service.SubscriptionService) {
	db, err := service.PlusSQLDB(sub)
	if err != nil {
		log.Printf("[plus.firstframe] disabled: %v", err)
		return
	}
	admin := v1.Group("/plus/admin")
	admin.Use(adminAuth)
	firstframe.Register(db, admin)
}
