package reconciliation

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
	"transithub/backend/internal/modules/upstream"
)

type SummaryRequest struct {
	BaseQueryID int64  `json:"baseQueryId,omitempty"`
	Start       string `json:"start"`
	End         string `json:"end"`
	AccountID   string `json:"accountId"`
}

func (q SummaryRequest) validate() error {
	a, b, err := validateDates(q.Start, q.End)
	if err != nil || b.Sub(a) >= 31*24*time.Hour || len(q.AccountID) > 120 || q.BaseQueryID < 0 || (q.BaseQueryID > 0 && q.AccountID == "") {
		return errors.New("请选择不超过31天的有效日期范围")
	}
	return nil
}

type SummaryAccount struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Groups     string `json:"groups"`
	Multiplier string `json:"multiplier"`
}
type Aggregate struct {
	Segments    int       `json:"segments,omitempty"`
	Amount      *string   `json:"amount"`
	Requests    *int64    `json:"requests"`
	AccountCost *string   `json:"accountCost"`
	FetchedAt   time.Time `json:"fetchedAt"`
	Basis       string    `json:"basis"`
}
type SummaryRow struct {
	ID       string           `json:"id"`
	Accounts []SummaryAccount `json:"accounts"`
	SiteID   string           `json:"siteId"`
	SiteName string           `json:"siteName"`
	Platform string           `json:"platform"`
	KeyID    string           `json:"keyId"`
	KeyName  string           `json:"keyName"`
	Client   *Aggregate       `json:"client"`
	Upstream *Aggregate       `json:"upstream"`
	Profit   *string          `json:"profit"`
	Margin   *string          `json:"margin"`
	Status   string           `json:"status"`
	Error    string           `json:"error"`
	Note     string           `json:"note"`
}
type SummaryTotals struct {
	Revenue  *string `json:"revenue"`
	Cost     *string `json:"cost"`
	Profit   *string `json:"profit"`
	Margin   *string `json:"margin"`
	Complete int     `json:"complete"`
	Rows     int     `json:"rows"`
	Estimate bool    `json:"estimate"`
}
type SummaryResult struct {
	BaseQueryID      int64         `json:"baseQueryId,omitempty"`
	RefreshAccountID string        `json:"refreshAccountId,omitempty"`
	Rows             []SummaryRow  `json:"rows"`
	Totals           SummaryTotals `json:"totals"`
}
type SummaryQuery struct {
	ID          int64         `json:"id"`
	Start       string        `json:"start"`
	End         string        `json:"end"`
	AccountID   string        `json:"accountId"`
	Status      string        `json:"status"`
	RequestedAt time.Time     `json:"requestedAt"`
	StartedAt   *time.Time    `json:"startedAt"`
	FinishedAt  *time.Time    `json:"finishedAt"`
	Completed   int           `json:"completed"`
	Total       int           `json:"total"`
	Result      SummaryResult `json:"result"`
	Error       string        `json:"error"`
}

func exactSum(values ...*string) *string {
	n := new(big.Rat)
	for _, v := range values {
		if v == nil {
			return nil
		}
		x, ok := new(big.Rat).SetString(*v)
		if !ok {
			return nil
		}
		n.Add(n, x)
	}
	out := n.FloatString(12)
	return &out
}
func profitAndMargin(revenue, cost *string) (*string, *string) {
	if revenue == nil || cost == nil {
		return nil, nil
	}
	a, ok := new(big.Rat).SetString(*revenue)
	b, ok2 := new(big.Rat).SetString(*cost)
	if !ok || !ok2 {
		return nil, nil
	}
	n := new(big.Rat).Sub(a, b)
	profit := n.FloatString(12)
	if a.Sign() <= 0 {
		return &profit, nil
	}
	margin := new(big.Rat).Mul(new(big.Rat).Quo(n, a), big.NewRat(100, 1)).FloatString(6)
	return &profit, &margin
}
func aggregateTotals(rows []SummaryRow) SummaryTotals {
	out := SummaryTotals{Rows: len(rows)}
	revenues := []*string{}
	costs := []*string{}
	for _, r := range rows {
		if r.Client != nil {
			revenues = append(revenues, r.Client.Amount)
		} else {
			revenues = append(revenues, nil)
		}
		if r.Upstream != nil {
			costs = append(costs, r.Upstream.Amount)
			if r.Upstream.Basis == "consumption_excludes_refunds" {
				out.Estimate = true
			}
		} else {
			costs = append(costs, nil)
		}
		if r.Status == "success" {
			out.Complete++
		} else {
			costs[len(costs)-1] = nil
		}
	}
	if len(rows) > 0 {
		out.Revenue = exactSum(revenues...)
		out.Cost = exactSum(costs...)
		out.Profit, out.Margin = profitAndMargin(out.Revenue, out.Cost)
	}
	return out
}
func (c *Client) Aggregate(ctx context.Context, session upstream.Session, side, accountID, keyID, keyName, start, end string) (Aggregate, error) {
	result := Aggregate{FetchedAt: time.Now(), Basis: "actual_cost"}
	q := url.Values{"start_date": {start}, "end_date": {end}, "timezone": {"Asia/Shanghai"}, "billing_type": {"0"}}
	path := "/api/v1/usage/stats"
	if side == "client" {
		path = "/api/v1/admin/usage/stats"
		q.Set("account_id", accountID)
	} else {
		q.Set("api_key_id", keyID)
	}
	if session.Platform == upstream.PlatformNewAPI {
		return c.newAPIAggregate(ctx, session, keyName, start, end, 30*time.Second, nil)
	}
	data, err := c.get(ctx, session, path+"?"+q.Encode(), side == "client", "")
	if err != nil {
		return result, err
	}
	d := data
	if inner, ok := data["data"].(map[string]any); ok {
		d = inner
	}
	result.Amount = decimal(d["total_actual_cost"])
	if _, ok := d["total_requests"]; ok {
		n := number(d["total_requests"])
		result.Requests = &n
	}
	if side == "client" {
		result.AccountCost = decimal(d["total_account_cost"])
	}
	if result.Amount == nil {
		return result, errors.New("汇总接口未返回实扣金额，不以0代替")
	}
	result.FetchedAt = time.Now()
	return result, nil
}
func (r *Repository) SubmitSummary(ctx context.Context, user, workspace string, q SummaryRequest) (int64, error) {
	if err := q.validate(); err != nil {
		return 0, err
	}
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback(ctx)
	if err = lockSummaryScope(ctx, tx, workspace); err != nil {
		return 0, err
	}
	var initial = SummaryResult{Rows: []SummaryRow{}}
	scopeAccount := q.AccountID
	excluded := map[string]bool{}
	if q.AccountID != "" {
		accounts, e := readAccounts(ctx, tx, workspace)
		if e != nil {
			return 0, e
		}
		for _, a := range accounts {
			if a.excluded() {
				excluded[a.ID] = true
			}
		}
		if excluded[q.AccountID] {
			return 0, errExcluded
		}
	}
	if q.BaseQueryID > 0 {
		base, e := scanSummary(tx.QueryRow(ctx, `SELECT `+summaryColumns+` FROM reconciliation_summary_queries WHERE workspace_id=$1 AND user_id=$2 AND id=$3`, workspace, user, q.BaseQueryID))
		if e != nil {
			return 0, errors.New("原查询结果不存在或无权访问")
		}
		if base.Start != q.Start || base.End != q.End {
			return 0, errors.New("单独刷新必须沿用原结果的账单日期")
		}
		if base.Status == "queued" || base.Status == "running" {
			return 0, errors.New("原查询尚未结束，请完成后单独刷新")
		}
		if summaryRowIndex(base.Result.Rows, q.AccountID) < 0 {
			return 0, errors.New("该账号不属于原查询结果")
		}
		initial.Rows = includedSnapshotRows(base.Result.Rows, excluded)
		index := summaryRowIndex(initial.Rows, q.AccountID)
		if index < 0 {
			return 0, errExcluded
		}
		initial.Rows[index].Status = "queued"
		initial.Rows[index].Error = ""
		initial.Totals = aggregateTotals(initial.Rows)
		initial.BaseQueryID = q.BaseQueryID
		initial.RefreshAccountID = q.AccountID
		scopeAccount = base.AccountID
	}
	var id int64
	var start, end, account string
	var activeResult []byte
	err = tx.QueryRow(ctx, `SELECT id,start_day::text,end_day::text,account_id,result FROM reconciliation_summary_queries WHERE workspace_id=$1 AND user_id=$2 AND status IN ('queued','running')`, workspace, user).Scan(&id, &start, &end, &account, &activeResult)
	if err == nil {
		var running SummaryResult
		if json.Unmarshal(activeResult, &running) != nil {
			return 0, errors.New("无法读取当前查询状态")
		}
		if start != q.Start || end != q.End || account != scopeAccount || running.BaseQueryID != initial.BaseQueryID || running.RefreshAccountID != initial.RefreshAccountID {
			return 0, errors.New("当前工作区已有查询正在执行，请等待完成")
		}
		return id, tx.Commit(ctx)
	}
	if !errors.Is(err, pgx.ErrNoRows) {
		return 0, err
	}
	payload, _ := json.Marshal(initial)
	err = tx.QueryRow(ctx, `INSERT INTO reconciliation_summary_queries(workspace_id,user_id,start_day,end_day,account_id,result) SELECT $1,$2,$3,$4,$5,$6 FROM admin_accounts WHERE id=$1 AND user_id=$2 RETURNING id`, workspace, user, q.Start, q.End, scopeAccount, payload).Scan(&id)
	if err != nil {
		return 0, err
	}
	return id, tx.Commit(ctx)
}

const summaryColumns = `id,start_day::text,end_day::text,account_id,status,requested_at,started_at,finished_at,completed,total,result,error`

func scanSummary(row pgx.Row) (SummaryQuery, error) {
	var q SummaryQuery
	var raw []byte
	err := row.Scan(&q.ID, &q.Start, &q.End, &q.AccountID, &q.Status, &q.RequestedAt, &q.StartedAt, &q.FinishedAt, &q.Completed, &q.Total, &raw, &q.Error)
	if err == nil {
		err = json.Unmarshal(raw, &q.Result)
	}
	return q, err
}
func (r *Repository) Summary(ctx context.Context, user, workspace string, id int64) (SummaryQuery, error) {
	return scanSummary(r.DB.QueryRow(ctx, `SELECT `+summaryColumns+` FROM reconciliation_summary_queries WHERE workspace_id=$1 AND user_id=$2 AND id=$3`, workspace, user, id))
}
func (r *Repository) SummaryHistory(ctx context.Context, user, workspace string) ([]SummaryQuery, error) {
	rows, err := r.DB.Query(ctx, `SELECT `+summaryColumns+` FROM reconciliation_summary_queries WHERE workspace_id=$1 AND user_id=$2 ORDER BY id DESC LIMIT 50`, workspace, user)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SummaryQuery{}
	for rows.Next() {
		q, err := scanSummary(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, q)
	}
	return out, rows.Err()
}
func (s *Service) tickSummaries(ctx context.Context) {
	// A row is queued only by the authenticated POST /queries action.
	var id int64
	var user, workspace string
	err := s.Repo.DB.QueryRow(ctx, `UPDATE reconciliation_summary_queries SET status='running',started_at=now() WHERE id=(SELECT id FROM reconciliation_summary_queries WHERE status='queued' ORDER BY id FOR UPDATE SKIP LOCKED LIMIT 1) AND status='queued' RETURNING id,user_id,workspace_id`).Scan(&id, &user, &workspace)
	if err != nil {
		return
	}
	s.runSummary(ctx, user, workspace, id)
}
func (r *Repository) saveSummary(ctx context.Context, workspace string, id int64, rows []SummaryRow, status, msg string, completed int) error {
	data, err := json.Marshal(SummaryResult{Rows: rows, Totals: aggregateTotals(rows)})
	if err != nil {
		return err
	}
	_, err = r.DB.Exec(ctx, `UPDATE reconciliation_summary_queries SET result=(result-'rows'-'totals')||$4::jsonb,status=$5,error=$6,completed=$7,total=CASE WHEN coalesce(result->>'refreshAccountId','')<>'' THEN 1 ELSE $8 END,finished_at=CASE WHEN $5 IN ('running','queued') THEN NULL ELSE now() END WHERE workspace_id=$1 AND id=$2 AND status=$3`, workspace, id, "running", data, status, msg, completed, len(rows))
	return err
}
func summaryRowIndex(rows []SummaryRow, account string) int {
	for i, row := range rows {
		for _, a := range row.Accounts {
			if a.ID == account {
				return i
			}
		}
	}
	return -1
}
func sameRefreshGroup(row SummaryRow, group []Account) bool {
	if len(group) == 0 || len(group) != len(row.Accounts) || row.SiteID != group[0].SiteID || row.KeyID != group[0].KeyID {
		return false
	}
	ids := map[string]bool{}
	for _, a := range row.Accounts {
		ids[a.ID] = true
	}
	for _, a := range group {
		if !ids[a.ID] {
			return false
		}
	}
	return true
}
func summaryGroups(accounts []Account, selected string) ([][]Account, error) {
	groups := map[string][]Account{}
	selectedKey := ""
	found := selected == ""
	for _, a := range accounts {
		if !a.Eligible {
			continue
		}
		if a.excluded() {
			if a.ID == selected {
				return nil, errExcluded
			}
			continue
		}
		key := summaryGroupKey(a)
		groups[key] = append(groups[key], a)
		if a.ID == selected {
			selectedKey = key
			found = true
		}
	}
	if !found {
		return nil, errors.New("所选账号不存在或已关闭调度，请刷新账号列表")
	}
	keys := []string{}
	for key := range groups {
		if selected == "" || key == selectedKey {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	out := [][]Account{}
	for _, key := range keys {
		out = append(out, groups[key])
	}
	return out, nil
}
func (s *Service) runSummary(parent context.Context, user, workspace string, id int64) {
	ctx, cancel := context.WithTimeout(parent, 10*time.Minute)
	defer cancel()
	rows := []SummaryRow{}
	completed := 0
	refreshIndex := -1
	status := "failed"
	message := ""
	defer func() {
		if parent.Err() != nil {
			status = "interrupted"
			message = "服务重启，已保留部分汇总；需要时请重新查询"
		} else if ctx.Err() != nil {
			status = "partial"
			message = "查询已超时，已保存返回的汇总；需要时请重新查询"
		}
		if refreshIndex >= 0 && refreshIndex < len(rows) && (rows[refreshIndex].Status == "queued" || rows[refreshIndex].Status == "running") && status != "success" {
			rows[refreshIndex].Status = "partial"
			rows[refreshIndex].Error = message
			rows[refreshIndex].Profit = nil
			rows[refreshIndex].Margin = nil
		}
		final, stop := context.WithTimeout(context.Background(), 5*time.Second)
		defer stop()
		_ = s.Repo.saveSummary(final, workspace, id, rows, status, message, completed)
	}()
	q, err := s.Repo.Summary(ctx, user, workspace, id)
	if err != nil {
		message = "读取查询任务失败"
		return
	}
	targetAccount := q.AccountID
	if q.Result.RefreshAccountID != "" {
		rows = q.Result.Rows
		targetAccount = q.Result.RefreshAccountID
		refreshIndex = summaryRowIndex(rows, targetAccount)
		if refreshIndex < 0 {
			message = "待刷新账号不在原结果中"
			return
		}
	}
	cfg, err := s.Repo.Settings(ctx, user, workspace)
	if err != nil {
		message = "读取查询配置失败"
		return
	}
	if err = s.Inventory(ctx, user, workspace); err != nil {
		message = "客户端账号列表查询失败：" + err.Error()
		return
	}
	client, err := s.Sessions.RequireSession(ctx, user, workspace)
	if err != nil {
		message = "客户端登录已过期"
		return
	}
	accounts, err := s.Repo.Accounts(ctx, workspace)
	if err != nil {
		message = "读取账号绑定失败"
		return
	}
	groups, err := summaryGroups(accounts, targetAccount)
	if err != nil {
		message = err.Error()
		return
	}
	if refreshIndex >= 0 && (len(groups) != 1 || !sameRefreshGroup(rows[refreshIndex], groups[0])) {
		message = "账号与Key绑定关系已变化，请重新查询该日期全部渠道"
		return
	}
	for _, g := range groups {
		a := g[0]
		row := SummaryRow{ID: a.ID, Accounts: []SummaryAccount{}, SiteID: a.SiteID, KeyID: a.KeyID, KeyName: a.KeyName, Status: "queued"}
		for _, v := range g {
			row.Accounts = append(row.Accounts, SummaryAccount{v.ID, v.Name, v.Groups, v.Multiplier})
		}
		if len(g) > 1 {
			row.Note = "多个启用账号共用此Key，已合并收入，上游扣费只计算一次。"
		}
		if refreshIndex >= 0 {
			rows[refreshIndex] = row
		} else {
			rows = append(rows, row)
		}
	}
	if err = s.Repo.saveSummary(ctx, workspace, id, rows, "running", "", 0); err != nil {
		message = "保存查询进度失败"
		return
	}
	siteCache := map[string]*upstream.Site{}
	keysCache := map[string][]Key{}
	siteErrors := map[string]string{}
	for i, g := range groups {
		if ctx.Err() != nil {
			return
		}
		rowIndex := i
		if refreshIndex >= 0 {
			rowIndex = refreshIndex
		}
		row := &rows[rowIndex]
		a := g[0]
		row.Status = "running"
		amounts := []*string{}
		accountCosts := []*string{}
		requests := int64(0)
		haveCount := true
		for _, v := range g {
			call, stop := context.WithTimeout(ctx, time.Duration(cfg.QueryTimeout)*time.Second)
			agg, e := s.Client.Aggregate(call, client, "client", v.ID, "", "", q.Start, q.End)
			stop()
			if e != nil {
				row.Error = "客户端：" + e.Error()
				break
			}
			amounts = append(amounts, agg.Amount)
			accountCosts = append(accountCosts, agg.AccountCost)
			if agg.Requests == nil {
				haveCount = false
			} else {
				requests += *agg.Requests
			}
		}
		if len(amounts) == len(g) {
			row.Client = &Aggregate{Amount: exactSum(amounts...), AccountCost: exactSum(accountCosts...), FetchedAt: time.Now(), Basis: "actual_cost"}
			if haveCount {
				row.Client.Requests = &requests
			}
		}
		if a.BindingState != "bound" || a.SiteID == "" || a.KeyID == "" {
			row.Error = strings.TrimSpace(row.Error + " 上游Key尚未绑定")
		} else {
			if siteCache[a.SiteID] == nil && siteErrors[a.SiteID] == "" {
				site, e := s.site(ctx, user, workspace, a.SiteID)
				if e != nil {
					siteErrors[a.SiteID] = e.Error()
				} else {
					siteCache[a.SiteID] = site
					call, stop := context.WithTimeout(ctx, time.Duration(cfg.QueryTimeout)*time.Second)
					keys, e := s.Client.Keys(call, *site.Session)
					stop()
					if e != nil {
						siteErrors[a.SiteID] = e.Error()
					} else {
						keysCache[a.SiteID] = keys
					}
				}
			}
			site := siteCache[a.SiteID]
			if site != nil {
				row.SiteName = site.Name
				row.Platform = string(site.Platform)
			}
			if note := siteErrors[a.SiteID]; note != "" {
				row.Error = strings.TrimSpace(row.Error + " 上游：" + note)
			} else {
				keyName := ""
				matches := 0
				for _, key := range keysCache[a.SiteID] {
					if key.ID == a.KeyID {
						keyName = key.Name
						matches++
					}
				}
				duplicate := false
				for _, key := range keysCache[a.SiteID] {
					if site.Platform == upstream.PlatformNewAPI && key.Name == keyName && key.ID != a.KeyID {
						duplicate = true
					}
				}
				if matches != 1 || duplicate || (site.Platform == upstream.PlatformNewAPI && keyName == "") {
					row.Error = strings.TrimSpace(row.Error + " 上游Key不存在或名称不唯一，不能汇总")
				} else {
					row.KeyName = keyName
					var agg Aggregate
					var e error
					if site.Platform == upstream.PlatformNewAPI {
						baseNote := row.Note
						progress := func(done, total int) error {
							row.Note = baseNote + fmt.Sprintf(" 上游分段汇总：%d / %d 小时。", done, total)
							return s.Repo.saveSummary(ctx, workspace, id, rows, "running", "", completed)
						}
						if e = progress(0, newAPIHourCount(q.Start, q.End, time.Now())); e == nil {
							agg, e = s.Client.newAPIAggregate(ctx, *site.Session, keyName, q.Start, q.End, time.Duration(cfg.QueryTimeout)*time.Second, progress)
						}
					} else {
						call, stop := context.WithTimeout(ctx, time.Duration(cfg.QueryTimeout)*time.Second)
						agg, e = s.Client.Aggregate(call, *site.Session, "upstream", "", a.KeyID, keyName, q.Start, q.End)
						stop()
					}
					if e != nil {
						row.Error = strings.TrimSpace(row.Error + " 上游：" + e.Error())
					} else {
						row.Upstream = &agg
						if agg.Basis == "consumption_excludes_refunds" {
							row.Note += " New API接口为消费统计，不含单列退款；毛利按该口径计算。"
						}
					}
				}
			}
		}
		for _, other := range accounts {
			if !other.Eligible && other.BindingState == "bound" && other.SiteID == a.SiteID && other.KeyID == a.KeyID && a.KeyID != "" {
				row.Error = strings.TrimSpace(row.Error + " 此Key还绑定未启用账号，无法独立归属上游扣费")
				break
			}
		}
		row.Status = "success"
		if row.Error != "" || row.Client == nil || row.Upstream == nil {
			row.Status = "partial"
		} else {
			row.Profit, row.Margin = profitAndMargin(row.Client.Amount, row.Upstream.Amount)
		}
		completed = i + 1
		if err = s.Repo.saveSummary(ctx, workspace, id, rows, "running", "", completed); err != nil {
			message = "保存查询进度失败"
			return
		}
	}
	status = "success"
	for _, r := range rows {
		if r.Status != "success" {
			status = "partial"
			message = "部分来源未返回完整汇总，请查看对应渠道提示"
			break
		}
	}
	if len(rows) == 0 {
		message = "没有纳入对账的启用调度 API Key 账号，请检查渠道对账设置"
	}
}
func (h *Handler) querySummary(w http.ResponseWriter, r *http.Request) {
	user, workspace, ok := h.scope(w, r)
	if !ok {
		return
	}
	var q SummaryRequest
	if decode(w, r, &q) != nil {
		fail(w, errors.New("查询参数格式无效"))
		return
	}
	id, err := h.Service.Repo.SubmitSummary(r.Context(), user, workspace, q)
	if err != nil {
		fail(w, err)
		return
	}
	h.Service.Wake()
	respond(w, 202, map[string]any{"id": id})
}
func (h *Handler) summaryHistory(w http.ResponseWriter, r *http.Request) {
	user, workspace, ok := h.scope(w, r)
	if !ok {
		return
	}
	result, err := h.Service.Repo.SummaryHistory(r.Context(), user, workspace)
	if err != nil {
		respond(w, 500, map[string]string{"message": "读取已保存汇总失败"})
		return
	}
	respond(w, 200, result)
}
func (h *Handler) summaryResult(w http.ResponseWriter, r *http.Request) {
	user, workspace, ok := h.scope(w, r)
	if !ok {
		return
	}
	id, err := strconv.ParseInt(r.PathValue("id"), 10, 64)
	if err != nil || id < 1 {
		fail(w, fmt.Errorf("无效的查询编号"))
		return
	}
	result, err := h.Service.Repo.Summary(r.Context(), user, workspace, id)
	if errors.Is(err, pgx.ErrNoRows) {
		respond(w, 404, map[string]string{"message": "查询结果不存在"})
		return
	}
	if err != nil {
		respond(w, 500, map[string]string{"message": "读取汇总失败"})
		return
	}
	respond(w, 200, result)
}
