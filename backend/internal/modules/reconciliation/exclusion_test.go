package reconciliation

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
	"testing"
	"time"

	"transithub/backend/internal/modules/upstream"
	"transithub/backend/internal/shared/authctx"
)

func TestPostgresExclusionScopeAndSharedKeys(t *testing.T) {
	r := integrationRepo(t)
	ctx := context.Background()
	accounts := []Account{
		{ID: "7", Name: "A", Eligible: true, Multiplier: "1"},
		{ID: "8", Name: "B", Eligible: true, Multiplier: "1"},
		{ID: "9", Name: "C", Eligible: true, Multiplier: "1"},
		{ID: "10", Name: "D", Eligible: true, Multiplier: "1"},
	}
	for _, w := range []string{"w1", "w2"} {
		if err := r.SaveInventory(ctx, w, accounts); err != nil {
			t.Fatal(err)
		}
	}
	for _, a := range accounts[:3] {
		site := "site"
		if a.ID == "9" {
			site = "other"
		}
		if err := r.Bind(ctx, "w1", Binding{AccountID: a.ID, SiteID: site}, Key{ID: "100", Name: "K"}); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	RegisterRoutes(mux, NewService(r, nil, nil, fixtureWorkspaces{}))
	put := func(user, body string, want int) []Account {
		t.Helper()
		req := httptest.NewRequest("PUT", "/api/reconciliation/exclusion", strings.NewReader(body))
		if user != "" {
			req = req.WithContext(authctx.WithUserID(ctx, user))
		}
		resp := httptest.NewRecorder()
		mux.ServeHTTP(resp, req)
		if resp.Code != want {
			t.Fatalf("status %d, want %d: %s", resp.Code, want, resp.Body)
		}
		var out []Account
		if want == 200 && json.Unmarshal(resp.Body.Bytes(), &out) != nil {
			t.Fatal("missing inventory")
		}
		return out
	}
	body := `{"workspaceId":"w1","accountId":"7","excluded":true}`
	put("", body, 401)
	put("u2", body, 400)
	put("u1", `{"workspaceId":"w1","accountId":"7"}`, 400)
	put("u1", `{"workspaceId":"w1","accountId":"missing","excluded":true}`, 409)
	if _, err := r.setExclusion(ctx, "u2", "w1", "7", true); err != errUnknownAccount {
		t.Fatal("foreign workspace", err)
	}
	got := put("u1", body, 200)
	if len(got) != 4 || !got[0].SummaryExcluded || got[1].ExcludedBy != "7" || got[1].SummaryExcluded || got[2].excluded() || got[3].excluded() {
		t.Fatal(got)
	}
	if err := r.EnsureSchema(ctx); err != nil {
		t.Fatal(err)
	}
	if err := r.SaveInventory(ctx, "w1", accounts); err != nil {
		t.Fatal(err)
	}
	got, err := r.Accounts(ctx, "w1")
	if err != nil || !got[0].SummaryExcluded || !got[0].Eligible || got[0].BindingState != "bound" || got[1].ExcludedBy != "7" {
		t.Fatal(got, err)
	}
	other, err := r.Accounts(ctx, "w2")
	if err != nil || other[0].excluded() {
		t.Fatal(other, err)
	}
	groups, err := summaryGroups(got, "")
	if err != nil || len(groups) != 2 {
		t.Fatal(groups, err)
	}
	day := dayText(time.Now())
	for _, id := range []string{"7", "8"} {
		if _, err := r.SubmitSummary(ctx, "u1", "w1", SummaryRequest{Start: day, End: day, AccountID: id}); err != errExcluded {
			t.Fatal("explicit selection bypassed exclusion", err)
		}
	}
	if err := r.Bind(ctx, "w1", Binding{AccountID: "8", SiteID: "site"}, Key{ID: "101", Name: "K2"}); err != nil {
		t.Fatal(err)
	}
	got, _ = r.Accounts(ctx, "w1")
	if got[1].excluded() || !got[0].excluded() {
		t.Fatal("derived exclusion survived rebind", got)
	}
	got = put("u1", `{"workspaceId":"w1","accountId":"7","excluded":false}`, 200)
	if got[0].excluded() {
		t.Fatal("restore failed")
	}
	if _, err = r.SubmitSummary(ctx, "u1", "w1", SummaryRequest{Start: day, End: day}); err != nil {
		t.Fatal(err)
	}
	put("u1", body, 409)
}

func TestPostgresExcludedChannelNotBilledOrCopiedOnRefresh(t *testing.T) {
	r := integrationRepo(t)
	ctx := context.Background()
	var calls []string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		calls = append(calls, req.URL.Path)
		if req.Method != "GET" {
			t.Error("unexpected source mutation")
		}
		switch req.URL.Path {
		case "/api/v1/admin/accounts":
			w.Write([]byte(`{"data":{"items":[{"id":7,"name":"A","type":"apikey","schedulable":true},{"id":8,"name":"B","type":"apikey","schedulable":true}],"total":2,"page_size":100}}`))
		case "/api/v1/admin/usage/stats":
			if req.URL.Query().Get("account_id") != "7" {
				t.Error("excluded client stats requested")
			}
			w.Write([]byte(`{"data":{"total_actual_cost":8,"total_requests":5}}`))
		case "/api/v1/keys":
			w.Write([]byte(`{"data":{"items":[{"id":9,"name":"K"}],"total":1,"page_size":100}}`))
		case "/api/v1/usage/stats":
			if req.URL.Query().Get("api_key_id") != "9" {
				t.Error("excluded upstream requested")
			}
			w.Write([]byte(`{"data":{"total_actual_cost":3}}`))
		default:
			t.Error(req.URL)
			w.WriteHeader(404)
		}
	}))
	defer server.Close()
	session := upstream.Session{Platform: upstream.PlatformSub2API, BaseURL: server.URL}
	site := &upstream.Site{ID: "site", Name: "Provider", UserID: "u1", AdminAccountID: "w1", Platform: upstream.PlatformSub2API, Session: &session}
	svc := NewService(r, fixtureSessions{session}, fixtureSites{site}, fixtureWorkspaces{})
	if err := svc.Inventory(ctx, "u1", "w1"); err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"7", "8"} {
		key := "9"
		if id == "8" {
			key = "10"
		}
		if err := r.Bind(ctx, "w1", Binding{AccountID: id, SiteID: "site"}, Key{ID: key, Name: "K"}); err != nil {
			t.Fatal(err)
		}
	}
	day := dayText(time.Now())
	all := SummaryRequest{Start: day, End: day}
	base, err := r.SubmitSummary(ctx, "u1", "w1", all)
	if err != nil {
		t.Fatal(err)
	}
	old := []SummaryRow{
		{ID: "8", Accounts: []SummaryAccount{{ID: "8"}}, SiteID: "site", KeyID: "10", Status: "partial", Error: "HTTP 401", Client: &Aggregate{Amount: strptr("99")}},
		{ID: "7", Accounts: []SummaryAccount{{ID: "7"}}, SiteID: "site", KeyID: "9", Status: "success", Client: &Aggregate{Amount: strptr("4")}, Upstream: &Aggregate{Amount: strptr("2")}},
	}
	if _, err = r.DB.Exec(ctx, `UPDATE reconciliation_summary_queries SET status='running' WHERE id=$1`, base); err != nil {
		t.Fatal(err)
	}
	if err = r.saveSummary(ctx, "w1", base, old, "partial", "partial", 2); err != nil {
		t.Fatal(err)
	}
	before, _ := r.Summary(ctx, "u1", "w1", base)
	if _, err = r.setExclusion(ctx, "u1", "w1", "8", true); err != nil {
		t.Fatal(err)
	}
	refresh := SummaryRequest{Start: day, End: day, BaseQueryID: base, AccountID: "8"}
	if _, err = r.SubmitSummary(ctx, "u1", "w1", refresh); err != errExcluded {
		t.Fatal(err)
	}
	refresh.AccountID = "7"
	for _, request := range []SummaryRequest{refresh, all} {
		count := len(calls)
		id, err := r.SubmitSummary(ctx, "u1", "w1", request)
		if err != nil {
			t.Fatal(err)
		}
		svc.tickSummaries(ctx)
		q, err := r.Summary(ctx, "u1", "w1", id)
		if err != nil || q.Status != "success" || q.Total != 1 || q.Completed != 1 || len(q.Result.Rows) != 1 || q.Result.Rows[0].ID != "7" || q.Result.Totals.Profit == nil || *q.Result.Totals.Profit != "5.000000000000" || len(calls) != count+4 {
			t.Fatal(q, calls, err)
		}
	}
	after, _ := r.Summary(ctx, "u1", "w1", base)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("previous snapshot rewritten")
	}
	if _, err = r.setExclusion(ctx, "u1", "w1", "7", true); err != nil {
		t.Fatal(err)
	}
	count := len(calls)
	id, err := r.SubmitSummary(ctx, "u1", "w1", all)
	if err != nil {
		t.Fatal(err)
	}
	svc.tickSummaries(ctx)
	q, err := r.Summary(ctx, "u1", "w1", id)
	if err != nil || len(q.Result.Rows) != 0 || q.Result.Totals.Profit != nil || len(calls) != count+1 || calls[count] != "/api/v1/admin/accounts" {
		t.Fatal("all excluded should read inventory only", q, calls, err)
	}
}
