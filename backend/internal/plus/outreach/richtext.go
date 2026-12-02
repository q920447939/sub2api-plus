// Package outreach — 富文本：正文这类空位的内容。
//
// 存成结构化 JSON（段落 / 图片 → 文字片段），不存 HTML，也不存 Markdown：
//   - 渲染时每一段都由我们生成标签并转义，运营内容不可能注入 HTML
//   - 变量是独立的片段（{var: "username"}），编辑器里显示成不可拆的标签，不会被改坏
//   - 链接和图片地址只接受 https，保存时校验
package outreach

import (
	"fmt"
	"html"
	"net/url"
	"regexp"
	"strings"
)

// 富文本块类型
const (
	BlockParagraph = "p"
	BlockImage     = "img"
)

// Inline 段落里的一段：文字或变量，可以加粗、可以带链接。Text 里的换行渲染成 <br>。
type Inline struct {
	Text string `json:"text,omitempty"`
	Var  string `json:"var,omitempty"`
	Bold bool   `json:"bold,omitempty"`
	Href string `json:"href,omitempty"`
}

// Block 段落或图片
type Block struct {
	Type    string   `json:"type"`
	Inlines []Inline `json:"inlines,omitempty"` // 段落
	Src     string   `json:"src,omitempty"`     // 图片地址
	Alt     string   `json:"alt,omitempty"`     // 图片替代文字（必填：邮箱默认不显示外链图片时收件人看到的就是它）
	Href    string   `json:"href,omitempty"`    // 点图片跳转（可空）
}

// RichText 一个富文本空位的内容
type RichText []Block

const (
	maxRichBlocks = 200
	maxRichRunes  = 10_000
	maxURLLen     = 1000
	maxAltRunes   = 100
)

var varNameRe = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_]*$`)

func httpsURL(s string) bool {
	if len(s) > maxURLLen {
		return false
	}
	u, err := url.Parse(s)
	return err == nil && u.Scheme == "https" && u.Host != ""
}

// normalize 去掉空段落、校验变量名和地址；label 用于错误提示（例如「正文」）
func (rt RichText) normalize(label string) (RichText, error) {
	out := RichText{}
	for _, b := range rt {
		switch b.Type {
		case BlockParagraph:
			ins := make([]Inline, 0, len(b.Inlines))
			visible := false
			for _, in := range b.Inlines {
				in.Href = strings.TrimSpace(in.Href)
				if in.Var != "" {
					if !varNameRe.MatchString(in.Var) {
						return nil, badInput(label + "里有无效的变量")
					}
					in.Text, visible = "", true
				} else {
					in.Text = strings.ReplaceAll(in.Text, "\r", "")
					if in.Text == "" {
						continue
					}
					if strings.TrimSpace(in.Text) != "" {
						visible = true
					}
				}
				if in.Href != "" && !httpsURL(in.Href) {
					return nil, badInput(fmt.Sprintf("%s里的链接只能是 https:// 开头的地址：%s", label, in.Href))
				}
				ins = append(ins, in)
			}
			if visible {
				out = append(out, Block{Type: BlockParagraph, Inlines: ins})
			}
		case BlockImage:
			src, alt, href := strings.TrimSpace(b.Src), strings.TrimSpace(b.Alt), strings.TrimSpace(b.Href)
			switch {
			case !httpsURL(src):
				return nil, badInput(label + "里的图片地址必须是 https:// 开头")
			case alt == "":
				return nil, badInput(label + "里的图片要填写替代文字：QQ 邮箱、Outlook 默认不显示图片，收件人先看到的就是它")
			case len([]rune(alt)) > maxAltRunes:
				return nil, badInput(fmt.Sprintf("%s里的图片替代文字不超过 %d 字", label, maxAltRunes))
			case href != "" && !httpsURL(href):
				return nil, badInput(label + "里图片的跳转链接必须是 https:// 开头")
			}
			out = append(out, Block{Type: BlockImage, Src: src, Alt: alt, Href: href})
		default:
			return nil, badInput(label + "的格式不正确")
		}
	}
	if len(out) > maxRichBlocks || out.runeLen() > maxRichRunes {
		return nil, badInput(fmt.Sprintf("%s太长了，请精简到 %d 字以内", label, maxRichRunes))
	}
	return out, nil
}

// runeLen 可见文字长度：变量按 4 个字估算
func (rt RichText) runeLen() int {
	n := 0
	for _, b := range rt {
		for _, in := range b.Inlines {
			if in.Var != "" {
				n += 4
			} else {
				n += len([]rune(in.Text))
			}
		}
	}
	return n
}

// varTexts 把用到的变量写成 {{name}}，交给未知变量校验
func (rt RichText) varTexts() string {
	var sb strings.Builder
	for _, b := range rt {
		for _, in := range b.Inlines {
			if in.Var != "" {
				sb.WriteString("{{" + in.Var + "}} ")
			} else {
				sb.WriteString(in.Text + " ")
			}
		}
	}
	return sb.String()
}

// ─── 渲染 ────────────────────────────────────────────────────────────────────

// richHTML 段落用 pStyle；链接颜色 linkColor。所有文字和变量值都转义。
func (rc *renderCtx) richHTML(rt RichText, pStyle string) string {
	var sb strings.Builder
	for _, b := range rt {
		switch b.Type {
		case BlockParagraph:
			sb.WriteString(`<p style="` + pStyle + `">`)
			for _, in := range b.Inlines {
				var s string
				if in.Var != "" {
					s = rc.varHTML(in.Var)
				} else {
					s = html.EscapeString(in.Text)
				}
				s = strings.ReplaceAll(s, "\n", "<br>")
				if in.Bold {
					s = `<strong style="font-weight:700;">` + s + `</strong>`
				}
				if in.Href != "" {
					s = fmt.Sprintf(`<a href="%s" style="color:%s;text-decoration:underline;">%s</a>`, html.EscapeString(in.Href), rc.linkColor, s)
				}
				sb.WriteString(s)
			}
			sb.WriteString(`</p>`)
		case BlockImage:
			img := fmt.Sprintf(`<img src="%s" alt="%s" style="display:block;max-width:100%%;height:auto;border:0;outline:none;text-decoration:none;font-size:14px;color:%s;">`,
				html.EscapeString(b.Src), html.EscapeString(b.Alt), colMuted)
			if b.Href != "" {
				img = fmt.Sprintf(`<a href="%s" style="text-decoration:none;">%s</a>`, html.EscapeString(b.Href), img)
			}
			sb.WriteString(`<table role="presentation" width="100%" cellpadding="0" cellspacing="0" border="0" style="margin:4px 0 18px;"><tr><td>` + img + `</td></tr></table>`)
		}
	}
	return sb.String()
}
