// Package outreach — 渲染管线：变量替换 → 版式渲染（含合规区）。
//
// 编辑器预览、批次逐人预览、测试邮件、实际发送全部走 renderMail，保证看到的就是发出的。
// 合规区由版式统一输出（complianceRow），营销邮件一定带退订链接。
// 运营内容（单行文字、富文本、变量值）在渲染时全部转义，不会注入 HTML。
package outreach

import (
	"regexp"
	"strings"
)

var placeholderRe = regexp.MustCompile(`{{\s*([a-zA-Z][a-zA-Z0-9_]*)\s*}}`)

// substitute 替换变量；未知变量原样保留（保存时已校验，这里只是兜底）
func substitute(s string, vars map[string]string) string {
	return placeholderRe.ReplaceAllStringFunc(s, func(m string) string {
		if val, ok := vars[placeholderRe.FindStringSubmatch(m)[1]]; ok {
			return val
		}
		return m
	})
}

// layouts 内置版式（纯函数，没有状态）
var layouts = DefaultLayouts()

// MailInput 渲染一封邮件的全部输入
type MailInput struct {
	Policy   Policy
	Subject  string
	Content  MailContent
	Vars     map[string]string
	SiteName string
	Benefit  *BenefitView // 没有附带权益时为 nil
	Mark     bool         // 预览：标出系统自动填写的部分
}

// renderMail 渲染管线入口
func renderMail(in MailInput) (subject, htmlBody string) {
	subject = strings.TrimSpace(substitute(in.Subject, in.Vars))
	def, ok := layouts.Get(in.Content.Layout)
	if !ok {
		def, _ = layouts.Get("notice")
	}
	rc := &renderCtx{
		vars: in.Vars, siteName: in.SiteName, ctaURL: in.Vars["cta_url"], unsubURL: in.Vars["unsubscribe_url"],
		marketing: in.Policy.Marketing(), subject: subject, benefit: in.Benefit, mark: in.Mark, linkColor: colTeal,
	}
	c := in.Content
	return subject, def.render(&c, rc)
}
