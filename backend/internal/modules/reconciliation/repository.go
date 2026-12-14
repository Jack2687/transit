package reconciliation

import (
	"context"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
)

//go:embed schema.sql
var schemaSQL string

func (r *Repository) EnsureSchema(ctx context.Context) error {
	_, err := r.DB.Exec(ctx, schemaSQL)
	return err
}

type Repository struct{ DB *pgxpool.Pool }

func (r *Repository) Settings(ctx context.Context, user, workspace string) (Settings, error) {
	var raw []byte
	err := r.DB.QueryRow(ctx, `SELECT settings FROM reconciliation_settings WHERE user_id=$1 AND workspace_id=$2`, user, workspace).Scan(&raw)
	s := DefaultSettings()
	if errors.Is(err, pgx.ErrNoRows) {
		return s, nil
	}
	if err != nil {
		return s, err
	}
	err = json.Unmarshal(raw, &s)
	return s, err
}
func (r *Repository) SaveSettings(ctx context.Context, user, workspace string, s Settings) error {
	if err := s.Validate(); err != nil {
		return err
	}
	b, _ := json.Marshal(s)
	_, err := r.DB.Exec(ctx, `INSERT INTO reconciliation_settings(workspace_id,user_id,settings) SELECT $1,$2,$3 FROM admin_accounts WHERE id=$1 AND user_id=$2 ON CONFLICT(workspace_id) DO UPDATE SET settings=EXCLUDED.settings,updated_at=now()`, workspace, user, b)
	return err
}
func (r *Repository) RequestRun(ctx context.Context, user, workspace string) error {
	tag, err := r.DB.Exec(ctx, `UPDATE reconciliation_settings SET requested=true,next_run_at=now() WHERE user_id=$1 AND workspace_id=$2`, user, workspace)
	if err == nil && tag.RowsAffected() == 0 {
		return errors.New("save settings first")
	}
	return err
}
func (r *Repository) SaveInventory(ctx context.Context, workspace string, accounts []Account) error {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `UPDATE reconciliation_accounts SET eligible=false WHERE workspace_id=$1`, workspace); err != nil {
		return err
	}
	for _, a := range accounts {
		if a.ID == "" {
			return errors.New("account without identifier")
		}
		_, err = tx.Exec(ctx, `INSERT INTO reconciliation_accounts(workspace_id,account_id,name,endpoint,eligible,group_names,multiplier) VALUES($1,$2,$3,$4,$5,$6,$7::numeric)
 ON CONFLICT(workspace_id,account_id) DO UPDATE SET name=EXCLUDED.name,eligible=EXCLUDED.eligible,group_names=EXCLUDED.group_names,multiplier=EXCLUDED.multiplier,
 binding_state=CASE WHEN reconciliation_accounts.endpoint<>EXCLUDED.endpoint THEN 'unbound' ELSE reconciliation_accounts.binding_state END,
 binding_note=CASE WHEN reconciliation_accounts.endpoint<>EXCLUDED.endpoint THEN '账号调用地址已变化，请重新绑定' ELSE reconciliation_accounts.binding_note END,
 endpoint=EXCLUDED.endpoint,updated_at=now()`, workspace, a.ID, a.Name, a.Endpoint, a.Eligible, a.Groups, a.Multiplier)
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
func (r *Repository) Accounts(ctx context.Context, workspace string) ([]Account, error) {
	return readAccounts(ctx, r.DB, workspace)
}

func readAccounts(ctx context.Context, db interface {
	Query(context.Context, string, ...any) (pgx.Rows, error)
}, workspace string) ([]Account, error) {
	rows, err := db.Query(ctx, `SELECT account_id,name,endpoint,eligible,group_names,multiplier::text,site_id,key_id,key_name,binding_state,binding_note,summary_excluded FROM reconciliation_accounts WHERE workspace_id=$1 ORDER BY eligible DESC,name,account_id`, workspace)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := []Account{}
	for rows.Next() {
		var a Account
		if err := rows.Scan(&a.ID, &a.Name, &a.Endpoint, &a.Eligible, &a.Groups, &a.Multiplier, &a.SiteID, &a.KeyID, &a.KeyName, &a.BindingState, &a.Note, &a.SummaryExcluded); err != nil {
			return nil, err
		}
		result = append(result, a)
	}
	markSharedExclusions(result)
	return result, rows.Err()
}
func (r *Repository) Bind(ctx context.Context, workspace string, b Binding, key Key) error {
	tag, err := r.DB.Exec(ctx, `UPDATE reconciliation_accounts SET site_id=$3,key_id=$4,key_name=$5,binding_state='bound',binding_note='',updated_at=now() WHERE workspace_id=$1 AND account_id=$2 AND eligible=true`, workspace, b.AccountID, b.SiteID, key.ID, key.Name)
	if err == nil && tag.RowsAffected() != 1 {
		return errors.New("account no longer eligible")
	}
	return err
}
func sourceID(side, account, site, key string) string {
	if side == "upstream" {
		return "upstream:" + site + ":" + key
	}
	// Client record identity survives binding changes; saved records retain their original upstream attribution.
	return "client:" + account
}
func (r *Repository) PrepareSources(ctx context.Context, workspace string, sources []Source, s Settings, now time.Time) error {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	if _, err = tx.Exec(ctx, `UPDATE reconciliation_sources SET active=false WHERE workspace_id=$1`, workspace); err != nil {
		return err
	}
	start := dayStart(now).AddDate(0, 0, -s.HistoryDays+1)
	for _, source := range sources {
		_, err = tx.Exec(ctx, `INSERT INTO reconciliation_sources(workspace_id,source_id,side,account_id,site_id,key_id,key_name,platform) VALUES($1,$2,$3,$4,$5,$6,$7,$8)
 ON CONFLICT(workspace_id,source_id) DO UPDATE SET key_name=EXCLUDED.key_name,site_id=EXCLUDED.site_id,key_id=EXCLUDED.key_id,active=true`, workspace, source.ID, source.Side, source.AccountID, source.SiteID, source.KeyID, source.KeyName, source.Platform)
		if err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO reconciliation_progress(workspace_id,source_id,day,page_size) SELECT $1,$2,d::date,$5 FROM generate_series($3::date,$4::date,'1 day')d ON CONFLICT DO NOTHING`, workspace, source.ID, dayText(start), dayText(now), s.BatchSize)
		if err != nil {
			return err
		}
	}
	return tx.Commit(ctx)
}
func (r *Repository) Tasks(ctx context.Context, workspace string, limit int, now time.Time) ([]Progress, error) {
	rows, err := r.DB.Query(ctx, `SELECT s.source_id,s.side,s.account_id,s.site_id,s.key_id,s.key_name,s.platform,p.day,p.next_page,p.page_size,p.window_start,p.window_end,p.complete,p.completed_until,p.last_full_scan_at,p.page_signature
 FROM reconciliation_progress p JOIN reconciliation_sources s USING(workspace_id,source_id)
 WHERE p.workspace_id=$1 AND s.active AND p.next_attempt_at<=$3 ORDER BY p.day DESC,p.last_attempt_at NULLS FIRST,s.source_id LIMIT $2`, workspace, limit, now)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []Progress{}
	for rows.Next() {
		var p Progress
		if err := rows.Scan(&p.Source.ID, &p.Source.Side, &p.Source.AccountID, &p.Source.SiteID, &p.Source.KeyID, &p.Source.KeyName, &p.Source.Platform, &p.Day, &p.Page, &p.Size, &p.Start, &p.End, &p.Complete, &p.Until, &p.LastFull, &p.Signature); err != nil {
			return nil, err
		}
		p.Day = dayStart(time.Date(p.Day.Year(), p.Day.Month(), p.Day.Day(), 0, 0, 0, 0, shanghai))
		out = append(out, p)
	}
	return out, rows.Err()
}
func (r *Repository) FailTask(ctx context.Context, workspace string, p Progress, err error) {
	_, _ = r.DB.Exec(ctx, `UPDATE reconciliation_progress SET error=$4,last_attempt_at=now(),next_attempt_at=now()+interval '2 minutes' WHERE workspace_id=$1 AND source_id=$2 AND day=$3`, workspace, p.Source.ID, dayText(p.Day), err.Error())
}
func pageSignature(rows []map[string]any) string {
	b, _ := json.Marshal(rows)
	h := sha256.Sum256(b)
	return hex.EncodeToString(h[:])
}
func (r *Repository) SavePage(ctx context.Context, workspace string, p Progress, records []Record, page Page, done bool, settings Settings, now time.Time, full bool) error {
	tx, err := r.DB.Begin(ctx)
	if err != nil {
		return err
	}
	defer tx.Rollback(ctx)
	batch := &pgx.Batch{}
	for _, v := range records {
		batch.Queue(`INSERT INTO reconciliation_records(workspace_id,source_id,record_id,occurred_at,day,request_id,upstream_request_id,account_id,site_id,key_id,customer_id,customer_name,group_id,group_name,model,tier,input_tokens,output_tokens,cache_tokens,amount,cost,multiplier,billing_type,event_type)
 VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17,$18,$19,$20::numeric,$21::numeric,$22::numeric,$23,$24)
 ON CONFLICT(workspace_id,source_id,record_id) DO UPDATE SET amount=EXCLUDED.amount,cost=EXCLUDED.cost,multiplier=EXCLUDED.multiplier,input_tokens=EXCLUDED.input_tokens,output_tokens=EXCLUDED.output_tokens,cache_tokens=EXCLUDED.cache_tokens,tier=EXCLUDED.tier,upstream_request_id=EXCLUDED.upstream_request_id,site_id=CASE WHEN reconciliation_records.site_id='' THEN EXCLUDED.site_id ELSE reconciliation_records.site_id END,key_id=CASE WHEN reconciliation_records.key_id='' THEN EXCLUDED.key_id ELSE reconciliation_records.key_id END`, workspace, p.Source.ID, v.ID, v.At, dayText(v.At), v.RequestID, v.UpstreamRequestID, v.AccountID, v.SiteID, v.KeyID, v.CustomerID, v.CustomerName, v.GroupID, v.GroupName, v.Model, v.Tier, v.Input, v.Output, v.Cache, v.Amount, v.Cost, v.Multiplier, v.BillingType, v.EventType)
	}
	results := tx.SendBatch(ctx, batch)
	for range records {
		if _, err := results.Exec(); err != nil {
			_ = results.Close()
			return err
		}
	}
	if err = results.Close(); err != nil {
		return err
	}
	nextPage := p.Page + 1
	next := now
	var until *time.Time = p.Until
	lastFull := p.LastFull
	if done {
		next = now.Add(time.Duration(settings.SyncMinutes) * time.Minute)
		u := now
		until = &u
		if p.Source.Platform == "newapi" {
			u = time.Unix(p.End, 0)
			until = &u
			nextPage = 1
			horizon := p.Day.AddDate(0, 0, 1).Unix() - 1
			if latest := now.Add(-3 * time.Minute).Unix(); latest < horizon {
				horizon = latest
			}
			if p.End < horizon {
				p.Start = p.End + 1
				p.End = p.Start + 3599
				if p.End > horizon {
					p.End = horizon
				}
				done = false
				next = now
			}
		} else {
			nextPage = p.Page
			if len(page.Items) == 0 && nextPage > 1 {
				nextPage--
			}
		}
		if full && done {
			v := now
			lastFull = &v
		}
		if done && p.Day.Before(dayStart(now).Add(-time.Duration(settings.LookbackHours)*time.Hour)) {
			next = now.Add(24 * time.Hour)
		}
	}
	_, err = tx.Exec(ctx, `UPDATE reconciliation_progress SET next_page=$4,page_size=$5,window_start=$6,window_end=$7,complete=$8,completed_until=$9,rows_read=rows_read+$10,page_signature=$11,last_attempt_at=$12,next_attempt_at=$13,error='',last_full_scan_at=$14 WHERE workspace_id=$1 AND source_id=$2 AND day=$3`, workspace, p.Source.ID, dayText(p.Day), nextPage, page.Size, p.Start, p.End, done, until, len(page.Items), pageSignature(page.Items), now, next, lastFull)
	if err != nil {
		return err
	}
	return tx.Commit(ctx)
}
func (r *Repository) MarkKeyName(ctx context.Context, workspace, site, key, name string) error {
	_, err := r.DB.Exec(ctx, `UPDATE reconciliation_accounts SET key_name=$4 WHERE workspace_id=$1 AND site_id=$2 AND key_id=$3`, workspace, site, key, name)
	return err
}
func (r *Repository) State(ctx context.Context, user, workspace string) (map[string]any, error) {
	settings, err := r.Settings(ctx, user, workspace)
	if err != nil {
		return nil, err
	}
	accounts, err := r.Accounts(ctx, workspace)
	if err != nil {
		return nil, err
	}
	var info, progress, runs, reports []byte
	if err = r.DB.QueryRow(ctx, `SELECT coalesce((SELECT json_build_object('lastRun',last_run_at,'nextRun',next_run_at,'lastError',last_error,'requested',requested) FROM reconciliation_settings WHERE workspace_id=$1),'{}'::json)`, workspace).Scan(&info); err != nil {
		return nil, err
	}
	if err = r.DB.QueryRow(ctx, `SELECT coalesce(json_agg(t),'[]') FROM (SELECT s.source_id AS "sourceId",s.side,s.account_id AS "accountId",s.site_id AS "siteId",s.key_name AS "keyName",p.day,p.next_page AS "nextPage",p.complete,p.completed_until AS "completedUntil",p.rows_read AS "rowsRead",p.error,p.last_attempt_at AS "lastAttempt" FROM reconciliation_progress p JOIN reconciliation_sources s USING(workspace_id,source_id) WHERE p.workspace_id=$1 AND s.active ORDER BY p.day DESC,s.side,s.source_id LIMIT 500)t`, workspace).Scan(&progress); err != nil {
		return nil, err
	}
	if err = r.DB.QueryRow(ctx, `SELECT coalesce(json_agg(t),'[]') FROM (SELECT id,started_at AS "startedAt",finished_at AS "finishedAt",pages,rows_read AS "rowsRead",status,error FROM reconciliation_runs WHERE workspace_id=$1 ORDER BY id DESC LIMIT 30)t`, workspace).Scan(&runs); err != nil {
		return nil, err
	}
	if err = r.DB.QueryRow(ctx, `SELECT coalesce(json_agg(t),'[]') FROM (SELECT day,updated_at AS "updatedAt",report FROM reconciliation_daily_reports WHERE workspace_id=$1 ORDER BY day DESC LIMIT 14)t`, workspace).Scan(&reports); err != nil {
		return nil, err
	}
	return map[string]any{"settings": settings, "accounts": accounts, "runtime": json.RawMessage(info), "progress": json.RawMessage(progress), "runs": json.RawMessage(runs), "dailyReports": json.RawMessage(reports)}, nil
}
func safePage(v string) int {
	n, e := strconv.Atoi(v)
	if e != nil || n < 1 {
		return 1
	}
	return n
}
func validateDates(start, end string) (time.Time, time.Time, error) {
	a, e := time.ParseInLocation("2006-01-02", start, shanghai)
	b, e2 := time.ParseInLocation("2006-01-02", end, shanghai)
	if e != nil || e2 != nil || b.Before(a) || b.Sub(a) > 366*24*time.Hour || b.After(dayStart(time.Now())) {
		return a, b, fmt.Errorf("invalid date range")
	}
	return a, b, nil
}
