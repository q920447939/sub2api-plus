// [plus] 邮件内容编辑器的序列化：contenteditable 的 DOM ⇄ 存储格式。
//   单行空位：纯文字 + {{变量}}
//   富文本空位：RichText（段落 / 图片 → 文字片段），见 api.ts
// 变量在编辑器里是不可拆的标签（span.mail-var），运营看不到花括号。
import type { RichBlock, RichInline, RichText, VariableDoc } from './api'

const esc = (s: string) =>
  s.replace(/&/g, '&amp;').replace(/</g, '&lt;').replace(/>/g, '&gt;').replace(/"/g, '&quot;')

const TOKEN = /{{\s*([a-zA-Z][a-zA-Z0-9_]*)\s*}}/g

/** 变量的简短名字：取说明里括号 / 冒号之前的部分，例如「用户名（没有则取邮箱前缀）」→「用户名」 */
export function varLabel(docs: VariableDoc[], name: string): string {
  const d = docs.find((x) => x.name === name)?.desc
  return d ? d.split(/[（(：:]/)[0].trim() || name : name
}

export function chipHTML(docs: VariableDoc[], name: string): string {
  return `<span class="mail-var" contenteditable="false" data-var="${esc(name)}">${esc(varLabel(docs, name))}</span>`
}

export function makeChip(docs: VariableDoc[], name: string): HTMLElement {
  const s = document.createElement('span')
  s.className = 'mail-var'
  s.contentEditable = 'false'
  s.dataset.var = name
  s.textContent = varLabel(docs, name)
  return s
}

// ─── 单行 ───────────────────────────────────────────────────────────────────

export function tokensToHTML(value: string, docs: VariableDoc[]): string {
  let out = ''
  let last = 0
  for (const m of (value || '').matchAll(TOKEN)) {
    out += esc(value.slice(last, m.index))
    out += chipHTML(docs, m[1])
    last = (m.index ?? 0) + m[0].length
  }
  return out + esc((value || '').slice(last))
}

export function htmlToTokens(root: HTMLElement): string {
  let out = ''
  const walk = (n: Node) => {
    n.childNodes.forEach((c) => {
      if (c.nodeType === Node.TEXT_NODE) out += c.nodeValue ?? ''
      else if (c instanceof HTMLElement) {
        if (c.classList.contains('mail-var')) out += `{{${c.dataset.var}}}`
        else if (c.tagName === 'BR') out += ' '
        else walk(c)
      }
    })
  }
  walk(root)
  return out.replace(/\u200b/g, '').replace(/\u00a0/g, ' ').replace(/\s*\n\s*/g, ' ')
}

/** 可见字数：变量按 4 个字算 */
export function visibleLength(s: string): number {
  return (s || '').replace(TOKEN, '一二三四').replace(/\s/g, '').length
}

// ─── 富文本 ─────────────────────────────────────────────────────────────────

export function figureHTML(src: string, alt: string, href: string): string {
  return (
    `<figure class="mail-img" contenteditable="false" data-src="${esc(src)}" data-alt="${esc(alt)}" data-href="${esc(href)}">` +
    `<img src="${esc(src)}" alt="${esc(alt)}">` +
    `<figcaption><span class="mail-img-alt">替代文字：${esc(alt)}${href ? ` · 点击跳转 ${esc(href)}` : ''}</span>` +
    `<button type="button" data-act="edit">修改</button><button type="button" data-act="del">删除</button></figcaption></figure>`
  )
}

function inlineHTML(i: RichInline, docs: VariableDoc[]): string {
  let s = i.var ? chipHTML(docs, i.var) : esc(i.text ?? '').replace(/\n/g, '<br>')
  if (i.bold) s = `<b>${s}</b>`
  if (i.href) s = `<a href="${esc(i.href)}">${s}</a>`
  return s
}

export function richToHTML(rt: RichText | undefined, docs: VariableDoc[]): string {
  const blocks = rt ?? []
  if (!blocks.length) return '<p><br></p>'
  return blocks
    .map((b) =>
      b.type === 'img'
        ? figureHTML(b.src ?? '', b.alt ?? '', b.href ?? '')
        : `<p>${(b.inlines ?? []).map((i) => inlineHTML(i, docs)).join('') || '<br>'}</p>`
    )
    .join('')
}

const BLOCK_TAGS = new Set(['P', 'DIV', 'H1', 'H2', 'H3', 'H4', 'BLOCKQUOTE', 'LI', 'UL', 'OL'])

export function htmlToRich(root: HTMLElement): RichText {
  const out: RichBlock[] = []
  let cur: RichInline[] | null = null

  const push = (i: RichInline) => {
    if (!cur) cur = []
    const prev = cur[cur.length - 1]
    // 相同样式的连续文字合并成一段
    if (prev && !prev.var && !i.var && !!prev.bold === !!i.bold && (prev.href ?? '') === (i.href ?? '')) {
      prev.text = (prev.text ?? '') + (i.text ?? '')
    } else cur.push(i)
  }
  const flush = () => {
    if (cur) {
      const last = cur[cur.length - 1]
      if (last && !last.var && last.text) last.text = last.text.replace(/\n+$/, '')
      const ins = cur.filter((i) => i.var || i.text)
      if (ins.length) out.push({ type: 'p', inlines: ins })
    }
    cur = null
  }
  const inline = (n: Node, bold: boolean, href: string) => {
    if (n.nodeType === Node.TEXT_NODE) {
      const t = (n.nodeValue ?? '').replace(/\u200b/g, '').replace(/\u00a0/g, ' ')
      if (t) push({ text: t, ...(bold ? { bold: true } : {}), ...(href ? { href } : {}) })
      return
    }
    if (!(n instanceof HTMLElement)) return
    if (n.classList.contains('mail-var')) {
      push({ var: n.dataset.var, ...(bold ? { bold: true } : {}), ...(href ? { href } : {}) })
      return
    }
    if (n.tagName === 'BR') {
      push({ text: '\n', ...(bold ? { bold: true } : {}), ...(href ? { href } : {}) })
      return
    }
    const b = bold || n.tagName === 'B' || n.tagName === 'STRONG' || Number(n.style.fontWeight) >= 600 || n.style.fontWeight === 'bold'
    const h = n.tagName === 'A' ? n.getAttribute('href') ?? '' : href
    if (BLOCK_TAGS.has(n.tagName)) {
      flush()
      n.childNodes.forEach((c) => inline(c, b, h))
      flush()
      return
    }
    n.childNodes.forEach((c) => inline(c, b, h))
  }

  root.childNodes.forEach((n) => {
    if (n instanceof HTMLElement && n.classList.contains('mail-img')) {
      flush()
      out.push({ type: 'img', src: n.dataset.src ?? '', alt: n.dataset.alt ?? '', ...(n.dataset.href ? { href: n.dataset.href } : {}) })
      return
    }
    inline(n, false, '')
  })
  flush()
  return out
}

export function richLength(rt: RichText | undefined): number {
  return (rt ?? []).reduce(
    (n, b) => n + (b.inlines ?? []).reduce((m, i) => m + (i.var ? 4 : (i.text ?? '').replace(/\s/g, '').length), 0),
    0
  )
}

// ─── 光标 ───────────────────────────────────────────────────────────────────

/** 记住编辑器里最后的光标位置：点工具栏按钮会让编辑器失焦 */
export function useSelectionKeeper() {
  let saved: Range | null = null
  const save = (area: HTMLElement) => {
    const sel = window.getSelection()
    if (sel && sel.rangeCount && area.contains(sel.getRangeAt(0).commonAncestorContainer)) saved = sel.getRangeAt(0).cloneRange()
  }
  const restore = (area: HTMLElement): Range => {
    // 先取出保存的选区再 focus：focus 会把光标放到开头，并触发编辑器的 focus 处理把 saved 覆盖掉
    let r = saved && area.contains(saved.commonAncestorContainer) ? saved : null
    area.focus()
    const sel = window.getSelection()!
    if (!r) {
      r = document.createRange()
      r.selectNodeContents(area)
      r.collapse(false)
    }
    sel.removeAllRanges()
    sel.addRange(r)
    return r
  }
  return { save, restore }
}

/** 在光标处插入变量标签，光标移到标签后面 */
export function insertChip(area: HTMLElement, range: Range, chip: HTMLElement) {
  range.deleteContents()
  const after = document.createTextNode('\u200b')
  range.insertNode(after)
  range.insertNode(chip)
  const r = document.createRange()
  r.setStartAfter(after)
  r.collapse(true)
  const sel = window.getSelection()!
  sel.removeAllRanges()
  sel.addRange(r)
  area.dispatchEvent(new Event('input', { bubbles: true }))
}

export const isHttps = (s: string) => {
  try {
    const u = new URL(s.trim())
    return u.protocol === 'https:' && !!u.host
  } catch {
    return false
  }
}
