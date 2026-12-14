package reconciliation

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/jackc/pgx/v5"
)

func summaryGroupKey(a Account) string {
	if a.BindingState == "bound" && a.SiteID != "" && a.KeyID != "" {
		return sourceID("upstream", "", a.SiteID, a.KeyID)
	}
	return "account:" + a.ID
}

// Upstream costs cannot be split across accounts sharing a key. Derive the
// other members at read time so a rebind never moves an explicit preference.
func markSharedExclusions(accounts []Account) {
	owners := make(map[string]string)
	for _, a := range accounts {
		if a.SummaryExcluded {
			owners[summaryGroupKey(a)] = a.ID
		}
	}
	for i, a := range accounts {
		accounts[i].ExcludedBy = ""
		if !a.SummaryExcluded {
			accounts[i].ExcludedBy = owners[summaryGroupKey(a)]
		}
	}
}

func (a Account) excluded() bool { return a.SummaryExcluded || a.ExcludedBy != "" }

func lockSummaryScope(ctx context.Context, tx pgx.Tx, workspace string) error {
	_, err := tx.Exec(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1,0))`, "summary-submit:"+workspace)
	return err
}

func (r *Repository) setExclusion(ctx context.Context, user, workspace, id string, excluded bool) ([]Account, error) {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return nil, err
	}
	defer tx.Rollback(ctx)
	if err = lockSummaryScope(ctx, tx, workspace); err != nil {
		return nil, err
	}
	var busy bool
	if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM reconciliation_summary_queries WHERE workspace_id=$1 AND status IN ('queued','running'))`, workspace).Scan(&busy); err != nil {
		return nil, err
	}
	if busy {
		return nil, errSummaryBusy
	}
	tag, err := tx.Exec(ctx, `UPDATE reconciliation_accounts a SET summary_excluded=$4,updated_at=now()
		FROM admin_accounts w WHERE a.workspace_id=$1 AND a.account_id=$2 AND w.id=a.workspace_id AND w.user_id=$3`, workspace, id, user, excluded)
	if err != nil {
		return nil, err
	}
	if tag.RowsAffected() != 1 {
		return nil, errUnknownAccount
	}
	accounts, err := readAccounts(ctx, tx, workspace)
	if err != nil {
		return nil, err
	}
	return accounts, tx.Commit(ctx)
}

var (
	errSummaryBusy    = errors.New("当前工作区有查询正在执行，请等查询结束后再修改对账范围")
	errUnknownAccount = errors.New("账号不存在，请更新账号列表")
	errExcluded       = errors.New("该渠道已排除对账，请在绑定与查询设置中恢复后再查询")
)

func (h *Handler) exclusion(w http.ResponseWriter, r *http.Request) {
	user, workspace, ok := h.scope(w, r)
	if !ok {
		return
	}
	var v struct {
		WorkspaceID string `json:"workspaceId"`
		AccountID   string `json:"accountId"`
		Excluded    *bool  `json:"excluded"`
	}
	if decode(w, r, &v) != nil || v.WorkspaceID != workspace || strings.TrimSpace(v.AccountID) == "" || len(v.AccountID) > 120 || v.Excluded == nil {
		fail(w, errors.New("请检查当前工作区和渠道对账设置"))
		return
	}
	accounts, err := h.Service.Repo.setExclusion(r.Context(), user, workspace, v.AccountID, *v.Excluded)
	switch err {
	case nil:
		respond(w, http.StatusOK, accounts)
	case errSummaryBusy, errUnknownAccount:
		respond(w, http.StatusConflict, map[string]string{"message": err.Error()})
	default:
		respond(w, http.StatusInternalServerError, map[string]string{"message": "保存渠道对账设置失败"})
	}
}

// A row copied from an older query may contain several accounts. Preserve the
// original snapshot and omit the whole row if any member is now excluded.
func includedSnapshotRows(rows []SummaryRow, excluded map[string]bool) []SummaryRow {
	result := make([]SummaryRow, 0, len(rows))
nextRow:
	for _, row := range rows {
		for _, a := range row.Accounts {
			if excluded[a.ID] {
				continue nextRow
			}
		}
		result = append(result, row)
	}
	return result
}
