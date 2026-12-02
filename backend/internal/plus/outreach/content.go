// Package outreach — 内容资产：模板（Template）。
//
// 一封邮件 = 版式（layout.go，代码内置）⊕ 空位内容（MailContent）⊕ 合规区（版式统一输出）。
// 模板 = 某个目的的主题 + 版式 + 空位内容，可复用；新建活动时复制到活动，之后互不影响。
package outreach

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"
)

// Template 模板
type Template struct {
	ID        int64       `json:"id"`
	Name      string      `json:"name"`
	Purpose   string      `json:"purpose"`
	Subject   string      `json:"subject"`
	Content   MailContent `json:"content"`
	Builtin   bool        `json:"builtin"`
	CreatedAt time.Time   `json:"created_at"`
	UpdatedAt time.Time   `json:"updated_at"`
}

// TemplateInput 新建 / 修改模板
type TemplateInput struct {
	Name    string      `json:"name"`
	Purpose string      `json:"purpose"`
	Subject string      `json:"subject"`
	Content MailContent `json:"content"`
}

func (in *TemplateInput) normalize() error {
	in.Name = strings.TrimSpace(in.Name)
	in.Subject = strings.TrimSpace(in.Subject)
	switch {
	case in.Name == "" || len([]rune(in.Name)) > 60:
		return badInput("模板名称不能为空，且不超过 60 字")
	case in.Subject == "" || len([]rune(in.Subject)) > 200:
		return badInput("邮件主题不能为空，且不超过 200 字")
	}
	return nil
}

var ErrInUse = errors.New("outreach: in use")

func parseContent(raw []byte) MailContent {
	var c MailContent
	_ = json.Unmarshal(raw, &c)
	return c
}

// ─── 模板仓储 ────────────────────────────────────────────────────────────────

const templateCols = `id, name, purpose, subject, content, builtin, created_at, updated_at`

func scanTemplate(r rowScanner) (*Template, error) {
	var (
		t   Template
		raw []byte
	)
	if err := r.Scan(&t.ID, &t.Name, &t.Purpose, &t.Subject, &raw, &t.Builtin, &t.CreatedAt, &t.UpdatedAt); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	t.Content = parseContent(raw)
	return &t, nil
}

func (r *Repository) ListTemplates(ctx context.Context, purpose string) ([]Template, error) {
	rows, err := r.db.QueryContext(ctx, `SELECT `+templateCols+` FROM plus_mail_templates
		WHERE $1 = '' OR purpose = $1 ORDER BY purpose, builtin DESC, id`, purpose)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Template{}
	for rows.Next() {
		t, err := scanTemplate(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *t)
	}
	return out, rows.Err()
}

func (r *Repository) GetTemplate(ctx context.Context, id int64) (*Template, error) {
	return scanTemplate(r.db.QueryRowContext(ctx, `SELECT `+templateCols+` FROM plus_mail_templates WHERE id=$1`, id))
}

// BuiltinTemplate 某目的的内置模板：直发（例如单发验证邀请）使用它
func (r *Repository) BuiltinTemplate(ctx context.Context, purpose string) (*Template, error) {
	return scanTemplate(r.db.QueryRowContext(ctx, `SELECT `+templateCols+` FROM plus_mail_templates WHERE purpose=$1 AND builtin`, purpose))
}

func (r *Repository) CreateTemplate(ctx context.Context, in TemplateInput) (*Template, error) {
	return scanTemplate(r.db.QueryRowContext(ctx, `
		INSERT INTO plus_mail_templates (name, purpose, subject, content)
		VALUES ($1,$2,$3,$4) RETURNING `+templateCols, in.Name, in.Purpose, in.Subject, marshalJSON(in.Content)))
}

// UpdateTemplate 目的不可改（变量集合由目的决定，改目的等于换一个模板）
func (r *Repository) UpdateTemplate(ctx context.Context, id int64, in TemplateInput) (*Template, error) {
	return scanTemplate(r.db.QueryRowContext(ctx, `
		UPDATE plus_mail_templates SET name=$2, subject=$3, content=$4, updated_at=NOW()
		WHERE id=$1 RETURNING `+templateCols, id, in.Name, in.Subject, marshalJSON(in.Content)))
}

func (r *Repository) DeleteTemplate(ctx context.Context, id int64) error {
	t, err := r.GetTemplate(ctx, id)
	if err != nil {
		return err
	}
	if t.Builtin {
		return badInput("内置模板不能删除（单发验证邀请等直发邮件使用它），可以直接编辑")
	}
	_, err = r.db.ExecContext(ctx, `DELETE FROM plus_mail_templates WHERE id=$1`, id)
	return err
}
