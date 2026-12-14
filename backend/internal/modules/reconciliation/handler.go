package reconciliation

import (
	"context"
	"encoding/csv"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"
	"transithub/backend/internal/modules/upstream"
	"transithub/backend/internal/shared/authctx"
)

type Handler struct{ Service *Service }

func RegisterRoutes(mux *http.ServeMux, s *Service) {
	h := &Handler{Service: s}
	mux.HandleFunc("POST /api/reconciliation/queries", h.querySummary)
	mux.HandleFunc("GET /api/reconciliation/queries", h.summaryHistory)
	mux.HandleFunc("GET /api/reconciliation/queries/{id}", h.summaryResult)
	mux.HandleFunc("GET /api/reconciliation/state", h.state)
	mux.HandleFunc("GET /api/reconciliation/report", h.report)
	mux.HandleFunc("GET /api/reconciliation/export", h.export)
	mux.HandleFunc("GET /api/reconciliation/keys", h.keys)
	mux.HandleFunc("PUT /api/reconciliation/settings", h.settings)
	mux.HandleFunc("PUT /api/reconciliation/binding", h.binding)
	mux.HandleFunc("PUT /api/reconciliation/exclusion", h.exclusion)
	mux.HandleFunc("POST /api/reconciliation/discover", h.discover)
	mux.HandleFunc("POST /api/reconciliation/run", h.run)
}
func respond(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func (h *Handler) scope(w http.ResponseWriter, r *http.Request) (string, string, bool) {
	user, ok := authctx.UserID(r.Context())
	if !ok {
		respond(w, 401, map[string]string{"message": "auth.errors.unauthorized"})
		return "", "", false
	}
	workspace, err := h.Service.Workspaces.RequireCurrentID(r.Context(), user)
	if err != nil {
		respond(w, 400, map[string]string{"message": "请选择当前工作区"})
		return "", "", false
	}
	return user, workspace, true
}
func fail(w http.ResponseWriter, err error) {
	respond(w, 400, map[string]string{"message": err.Error()})
}
func decode(w http.ResponseWriter, r *http.Request, dst any) error {
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, 64*1024))
	decoder.DisallowUnknownFields()
	return decoder.Decode(dst)
}
func (h *Handler) state(w http.ResponseWriter, r *http.Request) {
	user, workspace, ok := h.scope(w, r)
	if !ok {
		return
	}
	value, err := h.Service.Repo.State(r.Context(), user, workspace)
	if err != nil {
		respond(w, 500, map[string]string{"message": "读取对账状态失败"})
		return
	}
	list := []map[string]any{}
	for _, site := range h.Service.Sites.ListForAccount(r.Context(), user, workspace) {
		list = append(list, billingSiteView(site))
	}
	value["sites"] = list
	respond(w, 200, value)
}

// Reuse cached upstream-management metrics. Reading reconciliation state must
// never trigger source requests or modify saved billing snapshots.
func billingSiteView(site upstream.Response) map[string]any {
	var balance *string
	var updated *string
	if site.Metrics.Balance.Value != nil {
		balance = decimal(json.Number(strconv.FormatFloat(*site.Metrics.Balance.Value, 'f', -1, 64)))
	}
	if site.LastSyncedAt != nil && *site.LastSyncedAt > 0 {
		value := time.UnixMilli(*site.LastSyncedAt).UTC().Format(time.RFC3339Nano)
		updated = &value
	}
	return map[string]any{"id": site.ID, "name": site.Name, "url": site.BaseURL, "platform": site.Platform, "status": site.Status, "balance": balance, "balanceUpdatedAt": updated, "balanceStale": site.Status == upstream.StatusError}
}
func reportQuery(r *http.Request) ReportQuery {
	q := r.URL.Query()
	return ReportQuery{Start: q.Get("start"), End: q.Get("end"), Tab: q.Get("tab"), Search: q.Get("search"), AccountID: q.Get("accountId"), Model: q.Get("model"), Status: q.Get("status"), Tier: q.Get("tier"), OnlyLoss: q.Get("onlyLoss") == "true", Page: safePage(q.Get("page")), Size: 30}
}
func (h *Handler) report(w http.ResponseWriter, r *http.Request) {
	_, workspace, ok := h.scope(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	q := reportQuery(r)
	if _, _, err := validateDates(q.Start, q.End); err != nil {
		fail(w, err)
		return
	}
	v, err := h.Service.Repo.Report(ctx, workspace, q)
	if err != nil {
		respond(w, 500, map[string]string{"message": "读取对账报表失败，请稍后重试"})
		return
	}
	respond(w, 200, v)
}
func (h *Handler) settings(w http.ResponseWriter, r *http.Request) {
	user, workspace, ok := h.scope(w, r)
	if !ok {
		return
	}
	var value Settings
	if err := decode(w, r, &value); err != nil {
		fail(w, fmt.Errorf("配置格式无效"))
		return
	}
	value.Enabled = false // Manual aggregates only; legacy clients cannot restart log sync.
	if err := h.Service.Repo.SaveSettings(r.Context(), user, workspace, value); err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, value)
}
func (h *Handler) run(w http.ResponseWriter, r *http.Request) {
	if _, _, ok := h.scope(w, r); !ok {
		return
	}
	respond(w, http.StatusGone, map[string]string{"message": "明细同步已停用，请使用查询并保存获取渠道汇总"})
}
func (h *Handler) discover(w http.ResponseWriter, r *http.Request) {
	user, workspace, ok := h.scope(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	if err := h.Service.Inventory(ctx, user, workspace); err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}
func (h *Handler) keys(w http.ResponseWriter, r *http.Request) {
	user, workspace, ok := h.scope(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	keys, err := h.Service.Keys(ctx, user, workspace, r.URL.Query().Get("siteId"))
	if err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, keys)
}
func (h *Handler) binding(w http.ResponseWriter, r *http.Request) {
	user, workspace, ok := h.scope(w, r)
	if !ok {
		return
	}
	var b Binding
	if err := decode(w, r, &b); err != nil {
		fail(w, fmt.Errorf("绑定格式无效"))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	if err := h.Service.Bind(ctx, user, workspace, b); err != nil {
		fail(w, err)
		return
	}
	respond(w, 200, map[string]bool{"ok": true})
}
func (h *Handler) export(w http.ResponseWriter, r *http.Request) {
	_, workspace, ok := h.scope(w, r)
	if !ok {
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 45*time.Second)
	defer cancel()
	q := reportQuery(r)
	records, err := h.Service.Repo.CSV(ctx, workspace, q)
	if err != nil {
		fail(w, err)
		return
	}
	w.Header().Set("Content-Type", "text/csv; charset=utf-8")
	w.Header().Set("Content-Disposition", `attachment; filename="reconciliation-`+q.Start+`-`+q.End+`.csv"`)
	w.Header().Set("Cache-Control", "no-store")
	_, _ = w.Write([]byte{0xef, 0xbb, 0xbf})
	writer := csv.NewWriter(w)
	fields := []string{"time", "requestId", "accountId", "name", "customer", "groupName", "model", "tier", "revenue", "cost", "upstreamCost", "difference", "status", "billingType"}
	_ = writer.Write(fields)
	for _, row := range records {
		values := make([]string, len(fields))
		for i, key := range fields {
			if row[key] == nil {
				continue
			}
			switch v := row[key].(type) {
			case string:
				values[i] = safeCSV(v)
			case float64:
				values[i] = strconv.FormatFloat(v, 'f', -1, 64)
			default:
				values[i] = safeCSV(fmt.Sprint(v))
			}
		}
		_ = writer.Write(values)
	}
	writer.Flush()
}
