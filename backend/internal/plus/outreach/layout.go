// Package outreach — 版式（Layout）：一封邮件长什么样。
//
// 每个版式 = 空位清单 + 渲染函数。运营选版式、按空位清单填表单，不接触 HTML；
// 前端表单完全按空位清单（Meta 返回）渲染，新增版式只需在这里注册，不改前端。
// 渲染一律「表格布局 + 内联样式 + 单栏」，Outlook / QQ / 手机都能正常显示；
// 合规区（为什么收到 + 退订）由 complianceRow 统一输出，每个版式都必须调用。
package outreach

import (
	"fmt"
	"html"
	"strings"
	"unicode"
)

// 空位类型
const (
	SlotText    = "text"    // 单行文字，可插变量
	SlotRich    = "rich"    // 富文本：段落、粗体、变量、链接、图片
	SlotList    = "list"    // 若干条，每条由几个单行字段组成
	SlotBenefit = "benefit" // 系统自动填写：活动附带的权益
)

// SlotField 列表空位里每一条的字段
type SlotField struct {
	Key   string `json:"key"`
	Label string `json:"label"`
	Max   int    `json:"max"`             // 建议字数（超过只提示）
	Width string `json:"width,omitempty"` // wide 独占一行 | narrow 窄
}

// Slot 版式的一个空位
type Slot struct {
	Key         string      `json:"key"`
	Label       string      `json:"label"`
	Type        string      `json:"type"`
	Max         int         `json:"max,omitempty"`      // 建议字数（超过只提示，不拦截）
	Optional    bool        `json:"optional,omitempty"` // 选填：留空就不显示；权益空位为「可以选择不显示」
	CTA         bool        `json:"cta,omitempty"`      // 主按钮文字：链接由系统决定；目的要求按钮或附带权益时必填
	Placeholder string      `json:"placeholder,omitempty"`
	Note        string      `json:"note,omitempty"`
	Fields      []SlotField `json:"fields,omitempty"` // list
	MinItems    int         `json:"min_items,omitempty"`
	MaxItems    int         `json:"max_items,omitempty"`
}

// MailContent 一封邮件的内容：版式 + 各空位的值（只保存当前版式用到的空位）
type MailContent struct {
	Layout string                         `json:"layout"`
	Text   map[string]string              `json:"text"`
	Rich   map[string]RichText            `json:"rich"`
	Lists  map[string][]map[string]string `json:"lists"`
	Show   map[string]bool                `json:"show"` // 选填的权益空位是否显示
}

func (c MailContent) text(k string) string { return c.Text[k] }

// hasCTA 是否有主按钮（按钮文字为空就不出按钮）
func (c MailContent) hasCTA() bool { return strings.TrimSpace(c.Text["cta"]) != "" }

// varTexts 所有用到变量的地方，交给未知变量校验
func (c MailContent) varTexts() []string {
	out := []string{}
	for _, v := range c.Text {
		out = append(out, v)
	}
	for _, rt := range c.Rich {
		out = append(out, rt.varTexts())
	}
	for _, items := range c.Lists {
		for _, it := range items {
			for _, v := range it {
				out = append(out, v)
			}
		}
	}
	return out
}

// LayoutDef 一个版式
type LayoutDef struct {
	Key             string
	Name            string
	Desc            string
	RequiresBenefit bool // 只有附带权益的活动能用
	Slots           []Slot
	render          func(c *MailContent, rc *renderCtx) string
}

func (d *LayoutDef) slot(key string) (Slot, bool) {
	for _, s := range d.Slots {
		if s.Key == key {
			return s, true
		}
	}
	return Slot{}, false
}

// LayoutMeta 前端所需：空位清单 + 示例缩略图
type LayoutMeta struct {
	Key             string `json:"key"`
	Name            string `json:"name"`
	Desc            string `json:"desc"`
	RequiresBenefit bool   `json:"requires_benefit"`
	Slots           []Slot `json:"slots"`
	SampleHTML      string `json:"sample_html"`
}

// LayoutRegistry 版式注册表，保持注册顺序
type LayoutRegistry struct {
	order []string
	m     map[string]*LayoutDef
}

func NewLayoutRegistry(defs ...*LayoutDef) *LayoutRegistry {
	r := &LayoutRegistry{m: map[string]*LayoutDef{}}
	for _, d := range defs {
		if _, dup := r.m[d.Key]; dup {
			panic("outreach: duplicate layout " + d.Key)
		}
		r.m[d.Key] = d
		r.order = append(r.order, d.Key)
	}
	return r
}

// DefaultLayouts 内置的 4 个版式
func DefaultLayouts() *LayoutRegistry {
	return NewLayoutRegistry(noticeLayout(), rewardLayout(), digestLayout(), letterLayout())
}

func (r *LayoutRegistry) Get(key string) (*LayoutDef, bool) {
	d, ok := r.m[key]
	return d, ok
}

func (r *LayoutRegistry) All() []*LayoutDef {
	out := make([]*LayoutDef, 0, len(r.order))
	for _, k := range r.order {
		out = append(out, r.m[k])
	}
	return out
}

const (
	maxTextRunes      = 200
	maxListFieldRunes = 300
)

// contentRules 校验内容时依赖的外部条件
type contentRules struct {
	NeedCTA       bool // 目的要求按钮，或附带了权益
	HasBenefits   bool
	CheckBenefits bool // 模板不带权益，不检查「权益为主」的要求
}

// Normalize 只保留当前版式的空位，去掉首尾空白，校验必填、长度、地址
func (r *LayoutRegistry) Normalize(c *MailContent, rules contentRules) error {
	d, ok := r.m[c.Layout]
	if !ok {
		return badInput("请选择版式")
	}
	if rules.CheckBenefits && d.RequiresBenefit && !rules.HasBenefits {
		return badInput(fmt.Sprintf("「%s」版式需要附带权益，请在「按钮与权益」里添加，或换一个版式", d.Name))
	}
	out := MailContent{Layout: d.Key, Text: map[string]string{}, Rich: map[string]RichText{}, Lists: map[string][]map[string]string{}, Show: map[string]bool{}}
	for _, s := range d.Slots {
		switch s.Type {
		case SlotText:
			v := strings.TrimSpace(strings.ReplaceAll(c.Text[s.Key], "\n", " "))
			required := !s.Optional
			if s.CTA {
				required = rules.NeedCTA
			}
			switch {
			case v == "" && required:
				if s.CTA {
					return badInput(fmt.Sprintf("「%s」必填：这封邮件需要一个按钮", s.Label))
				}
				return badInput(fmt.Sprintf("「%s」还没填", s.Label))
			case len([]rune(v)) > maxTextRunes:
				return badInput(fmt.Sprintf("「%s」不超过 %d 字", s.Label, maxTextRunes))
			}
			if v != "" {
				out.Text[s.Key] = v
			}
		case SlotRich:
			rt, err := c.Rich[s.Key].normalize(s.Label)
			if err != nil {
				return err
			}
			if len(rt) == 0 && !s.Optional {
				return badInput(fmt.Sprintf("「%s」还没填", s.Label))
			}
			if len(rt) > 0 {
				out.Rich[s.Key] = rt
			}
		case SlotList:
			items := []map[string]string{}
			for _, it := range c.Lists[s.Key] {
				clean := map[string]string{}
				for _, f := range s.Fields {
					v := strings.TrimSpace(strings.ReplaceAll(it[f.Key], "\n", " "))
					if len([]rune(v)) > maxListFieldRunes {
						return badInput(fmt.Sprintf("「%s」的%s不超过 %d 字", s.Label, f.Label, maxListFieldRunes))
					}
					if v != "" {
						clean[f.Key] = v
					}
				}
				if len(clean) > 0 {
					items = append(items, clean)
				}
			}
			if len(items) < s.MinItems {
				return badInput(fmt.Sprintf("「%s」至少要有 %d 条", s.Label, s.MinItems))
			}
			if s.MaxItems > 0 && len(items) > s.MaxItems {
				return badInput(fmt.Sprintf("「%s」最多 %d 条", s.Label, s.MaxItems))
			}
			if len(items) > 0 {
				out.Lists[s.Key] = items
			}
		case SlotBenefit:
			if s.Optional {
				out.Show[s.Key] = c.Show[s.Key]
			}
		}
	}
	for _, t := range out.varTexts() {
		if strings.Contains(t, "{{cta_url}}") || strings.Contains(t, "{{unsubscribe_url}}") || strings.Contains(t, "{{ cta_url }}") {
			return badInput("按钮链接和退订链接由系统自动填写，内容里不需要写 {{cta_url}} / {{unsubscribe_url}}")
		}
	}
	*c = out
	return nil
}

// ─── 渲染上下文 ──────────────────────────────────────────────────────────────

// BenefitView 权益在邮件里的展示
type BenefitView struct {
	Value string   // 单项权益的大数字，例如 500
	Unit  string   // 例如 积分
	Lines []string // 多项权益时逐条描述
	Days  int      // 领取有效期
}

func (b *BenefitView) summary() string {
	if b.Value != "" {
		return b.Value + " " + b.Unit
	}
	return strings.Join(b.Lines, "、")
}

type renderCtx struct {
	vars      map[string]string
	siteName  string
	ctaURL    string
	unsubURL  string
	marketing bool
	subject   string
	benefit   *BenefitView // 没有附带权益时为 nil
	mark      bool         // 预览：用虚线框标出系统自动填写的部分
	linkColor string
}

// varHTML 变量值（转义）；未知变量原样显示，保存时已经拦截过
func (rc *renderCtx) varHTML(k string) string {
	if v, ok := rc.vars[k]; ok {
		return html.EscapeString(v)
	}
	return html.EscapeString("{{" + k + "}}")
}

// line 单行文字：替换变量后整体转义
func (rc *renderCtx) line(s string) string {
	return html.EscapeString(substitute(s, rc.vars))
}

func (rc *renderCtx) markStyle() string {
	if rc.mark {
		return "outline:2px dashed #f59e0b;outline-offset:3px;"
	}
	return ""
}

// ─── 共用片段 ────────────────────────────────────────────────────────────────

const (
	colInk      = "#0f172a"
	colBody     = "#334155"
	colMuted    = "#64748b"
	colFaint    = "#94a3b8"
	colLine     = "#e2e8f0"
	colCanvas   = "#f1f5f9"
	colTeal     = "#0f766e"
	colTeal6    = "#0d9488"
	colTealBg   = "#f0fdfa"
	colTealLine = "#99f6e4"
	colDeep     = "#042f2e"
	colMint     = "#5eead4"
	colMint2    = "#99f6e4"
	mailFont    = `-apple-system,BlinkMacSystemFont,'Segoe UI',Roboto,'PingFang SC','Hiragino Sans GB','Microsoft YaHei',sans-serif`
	tbl         = `<table role="presentation" cellpadding="0" cellspacing="0" border="0"`
	tblFull     = `<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0"`
)

func siteInitial(name string) string {
	for _, r := range strings.TrimSpace(name) {
		return string(unicode.ToUpper(r))
	}
	return "S"
}

// brandMark 站点名首字母色块 + 站点名
func (rc *renderCtx) brandMark() string {
	return fmt.Sprintf(`%s><tr><td width="26" height="26" align="center" valign="middle" style="width:26px;height:26px;background-color:%s;border-radius:6px;color:#ffffff;font-size:14px;font-weight:700;line-height:26px;">%s</td><td style="padding-left:10px;font-size:15px;font-weight:600;color:%s;">%s</td></tr></table>`,
		tbl, colTeal, html.EscapeString(siteInitial(rc.siteName)), colInk, html.EscapeString(rc.siteName))
}

// button 防弹按钮；outline=true 为描边样式。按钮文字为空时不输出。
func (rc *renderCtx) button(text string, outline bool) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	td := fmt.Sprintf("background-color:%s;border-radius:8px;", colTeal)
	a := "padding:13px 28px;color:#ffffff;"
	if outline {
		td = fmt.Sprintf("border:1.5px solid %s;border-radius:8px;", colTeal)
		a = fmt.Sprintf("padding:11px 24px;color:%s;", colTeal)
	}
	return fmt.Sprintf(`%s><tr><td style="%s%s"><a href="%s" style="display:inline-block;%sfont-size:15px;font-weight:600;line-height:20px;text-decoration:none;">%s</a></td></tr></table>`,
		tbl, td, rc.markStyle(), html.EscapeString(rc.ctaURL), a, rc.line(text))
}

// fallbackLink 按钮下方的备用链接（部分邮箱会拦截按钮样式）
func (rc *renderCtx) fallbackLink(text string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	return fmt.Sprintf(`<p style="margin:14px 0 0;font-size:12px;line-height:1.6;color:%s;">按钮打不开？把这个链接复制到浏览器：<a href="%s" style="color:%s;word-break:break-all;">%s</a></p>`,
		colFaint, html.EscapeString(rc.ctaURL), colMuted, html.EscapeString(rc.ctaURL))
}

// complianceRow 合规区：营销邮件带退订链接，服务邮件说明用途。所有版式都必须输出。
func (rc *renderCtx) complianceRow() string {
	var inner string
	if rc.marketing {
		inner = fmt.Sprintf(`您收到这封邮件，是因为您在 %s 注册了账号。<br>不想再收到此类邮件？<a href="%s" style="color:%s;text-decoration:underline;">点此退订</a>`,
			html.EscapeString(rc.siteName), html.EscapeString(rc.unsubURL), colMuted)
	} else {
		inner = fmt.Sprintf(`这是一封与您在 %s 的账号相关的服务邮件。`, html.EscapeString(rc.siteName))
	}
	return fmt.Sprintf(`<tr><td style="padding:24px 16px 0;text-align:center;font-size:12px;line-height:1.7;color:%s;%s">%s</td></tr>`, colFaint, rc.markStyle(), inner)
}

// page 外层：背景 + 600 宽居中容器 + 合规区
func (rc *renderCtx) page(bg, inner string) string {
	return fmt.Sprintf(`<!DOCTYPE html>
<html lang="zh-CN"><head><meta charset="UTF-8"><meta name="viewport" content="width=device-width,initial-scale=1"><title>%s</title></head>
<body style="margin:0;padding:0;background-color:%s;font-family:%s;-webkit-text-size-adjust:100%%;">
%s style="background-color:%s;"><tr><td align="center" style="padding:32px 12px 40px;">
<table role="presentation" width="600" cellpadding="0" cellspacing="0" border="0" style="width:100%%;max-width:600px;">
%s
%s
</table></td></tr></table></body></html>`,
		html.EscapeString(rc.subject), bg, mailFont, tblFull, bg, inner, rc.complianceRow())
}

func (rc *renderCtx) optional(text, format string) string {
	if strings.TrimSpace(text) == "" {
		return ""
	}
	return fmt.Sprintf(format, rc.line(text))
}

func listItems(c *MailContent, key string) []map[string]string { return c.Lists[key] }

const bodyPara = "margin:0 0 16px;font-size:15px;line-height:1.75;color:" + colBody + ";"

func benefitNote(b *BenefitView) string {
	return fmt.Sprintf("点按钮领取 · %d 天内有效", b.Days)
}

// ─── 品牌通知 ────────────────────────────────────────────────────────────────

var ctaSlot = Slot{Key: "cta", Label: "按钮文字", Type: SlotText, Max: 10, CTA: true, Placeholder: "例如：领取积分",
	Note: "按钮链接由系统决定：验证邮件去验证页，附带权益时先去领取页，其余去落地页"}

func noticeLayout() *LayoutDef {
	return &LayoutDef{
		Key: "notice", Name: "品牌通知", Desc: "通用版式：标题、正文、要点、权益卡、按钮。召回、活动、验证邮件都适用。",
		Slots: []Slot{
			{Key: "eyebrow", Label: "小标题", Type: SlotText, Max: 14, Optional: true, Placeholder: "标题上方的一行小字，例如：老用户回归礼"},
			{Key: "title", Label: "标题", Type: SlotText, Max: 26, Placeholder: "例如：好久不见"},
			{Key: "body", Label: "正文", Type: SlotRich, Max: 300, Placeholder: "想对用户说的话。按回车开始新的段落。"},
			{Key: "points", Label: "要点", Type: SlotList, Optional: true, MaxItems: 4, Fields: []SlotField{
				{Key: "title", Label: "标题", Max: 14, Width: "wide"}, {Key: "desc", Label: "一句话说明", Max: 36, Width: "wide"}}},
			{Key: "benefit", Label: "权益卡", Type: SlotBenefit, Note: "附带权益时自动显示"},
			ctaSlot,
			{Key: "signoff", Label: "落款", Type: SlotText, Max: 20, Optional: true, Placeholder: "例如：{{site_name}} 团队"},
		},
		render: func(c *MailContent, rc *renderCtx) string {
			var sb strings.Builder
			if items := listItems(c, "points"); len(items) > 0 {
				sb.WriteString(tblFull + ` style="margin:6px 0 6px;">`)
				for _, it := range items {
					desc := ""
					if it["desc"] != "" {
						desc = fmt.Sprintf(`<p style="margin:2px 0 0;font-size:14px;line-height:1.65;color:%s;">%s</p>`, colMuted, rc.line(it["desc"]))
					}
					fmt.Fprintf(&sb, `<tr><td width="32" valign="top" style="width:32px;padding:2px 0 16px;">%s><tr><td width="20" height="20" align="center" style="width:20px;height:20px;background-color:%s;border:1px solid %s;border-radius:10px;font-size:11px;line-height:20px;color:%s;font-weight:700;">&#10003;</td></tr></table></td><td valign="top" style="padding:0 0 16px;"><p style="margin:0;font-size:15px;line-height:1.6;font-weight:600;color:%s;">%s</p>%s</td></tr>`,
						tbl, colTealBg, colTealLine, colTeal, colInk, rc.line(it["title"]), desc)
				}
				sb.WriteString(`</table>`)
			}
			points := sb.String()
			benefit := ""
			if b := rc.benefit; b != nil {
				big := fmt.Sprintf(`%s <span style="font-size:15px;font-weight:600;color:%s;">%s</span>`, html.EscapeString(b.Value), colBody, html.EscapeString(b.Unit))
				size := "26px"
				if b.Value == "" {
					big, size = html.EscapeString(b.summary()), "20px"
				}
				benefit = fmt.Sprintf(`%s style="margin:10px 0 28px;"><tr><td style="background-color:%s;border:1px solid %s;border-radius:10px;padding:18px 22px;%s"><p style="margin:0;font-size:12px;letter-spacing:1px;color:%s;font-weight:600;">随信附赠</p><p style="margin:4px 0 2px;font-size:%s;line-height:1.3;font-weight:700;color:%s;">%s</p><p style="margin:0;font-size:13px;line-height:1.6;color:%s;">%s</p></td></tr></table>`,
					tblFull, colTealBg, colTealLine, rc.markStyle(), colTeal, size, colInk, big, colMuted, benefitNote(b))
			}
			gap := ""
			if benefit == "" && c.hasCTA() {
				gap = `<div style="height:8px;line-height:8px;font-size:8px;">&nbsp;</div>`
			}
			return rc.page(colCanvas, fmt.Sprintf(`<tr><td style="padding:0 4px 20px;">%s</td></tr>
<tr><td style="background-color:#ffffff;border:1px solid %s;border-radius:12px;padding:40px 36px 36px;">
%s<h1 style="margin:0 0 18px;font-size:24px;line-height:1.4;font-weight:700;color:%s;">%s</h1>
%s%s%s%s%s%s%s
</td></tr>`,
				rc.brandMark(), colLine,
				rc.optional(c.text("eyebrow"), `<p style="margin:0 0 10px;font-size:13px;font-weight:600;letter-spacing:.5px;color:`+colTeal+`;">%s</p>`),
				colInk, rc.line(c.text("title")),
				rc.richHTML(c.Rich["body"], bodyPara), points, benefit, gap,
				rc.button(c.text("cta"), false), rc.fallbackLink(c.text("cta")),
				rc.optional(c.text("signoff"), `<p style="margin:28px 0 0;padding-top:20px;border-top:1px solid `+colLine+`;font-size:14px;line-height:1.6;color:`+colMuted+`;">%s</p>`)))
		},
	}
}

// ─── 权益为主 ────────────────────────────────────────────────────────────────

func rewardLayout() *LayoutDef {
	return &LayoutDef{
		Key: "reward", Name: "权益为主", Desc: "权益数字放在最上面，正文简短。只有附带权益的活动能用。", RequiresBenefit: true,
		Slots: []Slot{
			{Key: "eyebrow", Label: "权益名称", Type: SlotText, Max: 12, Optional: true, Placeholder: "例如：老用户回归礼（留空显示「专属权益」）"},
			{Key: "benefit", Label: "权益数字", Type: SlotBenefit, Note: "来自「按钮与权益」，放大显示在最上面"},
			{Key: "title", Label: "标题", Type: SlotText, Max: 22, Placeholder: "一句话说清楚为什么送"},
			{Key: "body", Label: "正文", Type: SlotRich, Max: 160, Placeholder: "两三句就够。"},
			ctaSlot,
			{Key: "note", Label: "小字说明", Type: SlotText, Max: 40, Optional: true, Placeholder: "例如：积分 30 天内有效，全站模型通用"},
		},
		render: func(c *MailContent, rc *renderCtx) string {
			band, radius, border := "", "12px", "border:1px solid "+colLine+";"
			if b := rc.benefit; b != nil {
				name := c.text("eyebrow")
				if name == "" {
					name = "专属权益"
				}
				big := fmt.Sprintf(`%s<span style="font-size:18px;font-weight:600;letter-spacing:0;color:%s;"> %s</span>`, html.EscapeString(b.Value), colMint2, html.EscapeString(b.Unit))
				size := "56px"
				if b.Value == "" {
					big, size = html.EscapeString(b.summary()), "28px"
				}
				band = fmt.Sprintf(`<tr><td style="background-color:%s;border-radius:12px 12px 0 0;padding:36px 36px 32px;%s">
<p style="margin:0;font-size:13px;font-weight:600;letter-spacing:1px;color:%s;">%s</p>
<p style="margin:12px 0 0;font-size:%s;line-height:1.1;font-weight:700;letter-spacing:-1px;color:#ffffff;">%s</p>
<p style="margin:14px 0 0;font-size:13px;line-height:1.6;color:%s;">发给 %s · %s</p>
</td></tr>`, colDeep, rc.markStyle(), colMint, rc.line(name), size, big, colMint2, rc.varHTML("username"), benefitNote(b))
				radius, border = "0 0 12px 12px", "border:1px solid "+colLine+";border-top:0;"
			}
			return rc.page(colCanvas, fmt.Sprintf(`<tr><td style="padding:0 4px 20px;">%s</td></tr>
%s
<tr><td style="background-color:#ffffff;%sborder-radius:%s;padding:32px 36px 36px;">
<h1 style="margin:0 0 14px;font-size:20px;line-height:1.45;font-weight:700;color:%s;">%s</h1>
%s<div style="height:8px;line-height:8px;font-size:8px;">&nbsp;</div>
%s%s%s
</td></tr>`,
				rc.brandMark(), band, border, radius, colInk, rc.line(c.text("title")),
				rc.richHTML(c.Rich["body"], bodyPara),
				rc.button(c.text("cta"), false), rc.fallbackLink(c.text("cta")),
				rc.optional(c.text("note"), `<p style="margin:24px 0 0;font-size:12.5px;line-height:1.6;color:`+colMuted+`;">%s</p>`)))
		},
	}
}

// ─── 产品简报 ────────────────────────────────────────────────────────────────

func digestLayout() *LayoutDef {
	return &LayoutDef{
		Key: "digest", Name: "产品简报", Desc: "一条条列出更新，适合资讯类邮件，也可以顺带送权益。",
		Slots: []Slot{
			{Key: "issue", Label: "期号", Type: SlotText, Max: 14, Optional: true, Placeholder: "例如：2026 年 12 月"},
			{Key: "title", Label: "标题", Type: SlotText, Max: 26, Placeholder: "这期最想让人记住的一句话"},
			{Key: "body", Label: "导语", Type: SlotRich, Max: 160, Placeholder: "两三句开场白"},
			{Key: "points", Label: "更新条目", Type: SlotList, MinItems: 1, MaxItems: 5, Fields: []SlotField{
				{Key: "tag", Label: "标签", Max: 6, Width: "narrow"}, {Key: "title", Label: "标题", Max: 20}, {Key: "desc", Label: "说明", Max: 60, Width: "wide"}}},
			{Key: "benefit", Label: "附带权益", Type: SlotBenefit, Optional: true, Note: "打开后在按钮上方用一行字说明附带的权益"},
			ctaSlot,
			{Key: "signoff", Label: "落款", Type: SlotText, Max: 20, Optional: true},
		},
		render: func(c *MailContent, rc *renderCtx) string {
			var rows strings.Builder
			for _, it := range listItems(c, "points") {
				tag, top := "", "0"
				if it["tag"] != "" {
					tag = fmt.Sprintf(`%s><tr><td style="background-color:%s;border:1px solid %s;border-radius:4px;padding:1px 8px;font-size:12px;line-height:18px;font-weight:600;color:%s;">%s</td></tr></table>`,
						tbl, colTealBg, colTealLine, colTeal, rc.line(it["tag"]))
					top = "10px"
				}
				desc := ""
				if it["desc"] != "" {
					desc = fmt.Sprintf(`<p style="margin:0;font-size:14.5px;line-height:1.7;color:%s;">%s</p>`, colMuted, rc.line(it["desc"]))
				}
				fmt.Fprintf(&rows, `<tr><td style="padding:22px 0;border-top:1px solid %s;">%s<p style="margin:%s 0 4px;font-size:16px;line-height:1.5;font-weight:600;color:%s;">%s</p>%s</td></tr>`,
					colLine, tag, top, colInk, rc.line(it["title"]), desc)
			}
			benefit := ""
			if b := rc.benefit; b != nil && c.Show["benefit"] {
				benefit = fmt.Sprintf(`%s style="margin:4px 0 28px;"><tr><td style="border-left:3px solid %s;padding:4px 0 4px 14px;font-size:14.5px;line-height:1.7;color:%s;%s">附：送你 <strong style="color:%s;">%s</strong>，%s。</td></tr></table>`,
					tblFull, colTeal6, colBody, rc.markStyle(), colInk, html.EscapeString(b.summary()), benefitNote(b))
			}
			issue := "产品简报"
			if v := c.text("issue"); v != "" {
				issue = "产品简报 · " + rc.line(v)
			}
			return rc.page(colCanvas, fmt.Sprintf(`<tr><td style="background-color:#ffffff;border-top:4px solid %s;padding:26px 36px 0;">
%s><tr><td valign="middle" style="padding-bottom:18px;border-bottom:1px solid %s;">%s</td><td align="right" valign="middle" style="padding-bottom:18px;border-bottom:1px solid %s;font-size:13px;color:%s;">%s</td></tr></table>
</td></tr>
<tr><td style="background-color:#ffffff;padding:30px 36px 8px;">
<h1 style="margin:0 0 14px;font-size:26px;line-height:1.35;font-weight:700;color:%s;">%s</h1>
%s
</td></tr>
<tr><td style="background-color:#ffffff;padding:4px 36px 0;">%s>%s</table></td></tr>
<tr><td style="background-color:#ffffff;padding:8px 36px 36px;border-bottom:1px solid %s;">
%s%s%s
</td></tr>`,
				colTeal, tblFull, colLine, rc.brandMark(), colLine, colMuted, issue,
				colInk, rc.line(c.text("title")), rc.richHTML(c.Rich["body"], bodyPara),
				tblFull, rows.String(), colLine,
				benefit, rc.button(c.text("cta"), true),
				rc.optional(c.text("signoff"), `<p style="margin:28px 0 0;font-size:14px;line-height:1.6;color:`+colMuted+`;">%s</p>`)))
		},
	}
}

// ─── 简洁信件 ────────────────────────────────────────────────────────────────

func letterLayout() *LayoutDef {
	return &LayoutDef{
		Key: "letter", Name: "简洁信件", Desc: "像一封私人来信：没有卡片和大按钮，只有文字和一个链接。更不像广告，送达率通常更好。",
		Slots: []Slot{
			{Key: "body", Label: "信件正文", Type: SlotRich, Max: 400, Placeholder: "像写信一样写，开头可以先称呼对方。按回车开始新的段落。"},
			{Key: "benefit", Label: "附一行权益说明", Type: SlotBenefit, Optional: true},
			{Key: "cta", Label: "链接文字", Type: SlotText, Max: 14, CTA: true, Placeholder: "例如：登录领取积分", Note: "链接由系统决定，显示成一行文字链接"},
			{Key: "signoff", Label: "落款", Type: SlotText, Max: 20, Optional: true, Placeholder: "例如：{{site_name}} 团队"},
		},
		render: func(c *MailContent, rc *renderCtx) string {
			const p = "margin:0 0 18px;font-size:15.5px;line-height:1.85;color:#1e293b;"
			benefit := ""
			if b := rc.benefit; b != nil && c.Show["benefit"] {
				benefit = fmt.Sprintf(`<p style="%s%s">附：<strong>%s</strong>，%s。</p>`, p, rc.markStyle(), html.EscapeString(b.summary()), benefitNote(b))
			}
			link := ""
			if c.hasCTA() {
				link = fmt.Sprintf(`<p style="margin:6px 0 28px;font-size:15.5px;line-height:1.6;%s"><a href="%s" style="color:%s;font-weight:600;text-decoration:underline;">%s →</a></p>`,
					rc.markStyle(), html.EscapeString(rc.ctaURL), colTeal, rc.line(c.text("cta")))
			}
			return rc.page("#ffffff", fmt.Sprintf(`<tr><td style="padding:0 20px;">
<p style="margin:0 0 28px;font-size:13px;color:%s;">%s</p>
%s%s%s%s
<div style="height:28px;line-height:28px;font-size:28px;border-bottom:1px solid %s;">&nbsp;</div>
</td></tr>`,
				colMuted, html.EscapeString(rc.siteName),
				rc.richHTML(c.Rich["body"], p), benefit, link,
				rc.optional(c.text("signoff"), `<p style="margin:0;font-size:15px;line-height:1.7;color:#1e293b;">%s</p>`),
				colLine))
		},
	}
}

// ─── 示例内容（版式缩略图）──────────────────────────────────────────────────

func para(parts ...Inline) Block { return Block{Type: BlockParagraph, Inlines: parts} }
func txt(s string) Inline        { return Inline{Text: s} }
func vr(k string) Inline         { return Inline{Var: k} }

func sampleContent(layout string) MailContent {
	c := MailContent{Layout: layout, Text: map[string]string{
		"eyebrow": "老用户回归礼", "title": "{{username}}，好久不见", "cta": "领取积分", "signoff": "{{site_name}} 团队",
		"issue": "2026 年 12 月", "note": "积分领取后 30 天内有效，全站模型通用。",
	}, Rich: map[string]RichText{"body": {
		para(txt("距离你上次使用 "), vr("site_name"), txt(" 已经 "), vr("last_active_days"), txt(" 天了。这段时间我们做了不少改进，想请你回来看看。")),
		para(txt("我们给你准备了一份积分，登录后就能拿来试新模型。")),
	}}, Lists: map[string][]map[string]string{"points": {
		{"tag": "模型", "title": "新模型已上线", "desc": "主流新模型全部接入，同一个 Key 直接调用。"},
		{"tag": "稳定性", "title": "高峰期更稳定", "desc": "线路异常时自动切换，晚高峰的报错明显减少。"},
		{"tag": "账单", "title": "每笔花费都查得到", "desc": "用量页重新整理，按天、按模型都能看。"},
	}}, Show: map[string]bool{"benefit": true}}
	if layout == "letter" {
		c.Rich["body"] = RichText{
			para(vr("username"), txt("，你好：")),
			para(txt("好久没在 "), vr("site_name"), txt(" 见到你了。这段时间我们接入了一批新模型，也把晚高峰的稳定性做了一轮升级，想请你回来试试。")),
		}
		c.Text["cta"] = "登录领取积分"
	}
	return c
}
