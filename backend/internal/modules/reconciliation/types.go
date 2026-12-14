package reconciliation

import (
	"encoding/json"
	"errors"
	"fmt"
	"math/big"
	"regexp"
	"strings"
	"time"
)

var shanghai = time.FixedZone("Asia/Shanghai", 8*60*60)

type Settings struct {
	Enabled       bool   `json:"enabled"`
	DailyTime     string `json:"dailyTime"`
	HistoryDays   int    `json:"historyDays"`
	SyncMinutes   int    `json:"syncMinutes"`
	LookbackHours int    `json:"lookbackHours"`
	RetentionDays int    `json:"retentionDays"`
	Concurrency   int    `json:"concurrency"`
	BatchSize     int    `json:"batchSize"`
	QueryTimeout  int    `json:"queryTimeout"`
	RoundSeconds  int    `json:"roundSeconds"`
	MaxPages      int    `json:"maxPages"`
	Tolerance     string `json:"tolerance"`
	AccountScope  string `json:"accountScope"`
}

func DefaultSettings() Settings {
	return Settings{DailyTime: "00:30", HistoryDays: 7, SyncMinutes: 10, LookbackHours: 48, RetentionDays: 90, Concurrency: 2, BatchSize: 100, QueryTimeout: 30, RoundSeconds: 60, MaxPages: 120, Tolerance: "0.000001", AccountScope: "schedulable_api_keys"}
}
func (s Settings) Validate() error {
	if s.AccountScope != "schedulable_api_keys" || !regexp.MustCompile(`^(?:[01]\d|2[0-3]):[0-5]\d$`).MatchString(s.DailyTime) {
		return errors.New("invalid scope or daily report time")
	}
	if s.HistoryDays < 1 || s.HistoryDays > 365 || s.RetentionDays < s.HistoryDays || s.RetentionDays > 3650 || s.LookbackHours < 1 || s.LookbackHours > s.RetentionDays*24 || s.SyncMinutes < 1 || s.SyncMinutes > 10080 || s.Concurrency < 1 || s.Concurrency > 8 || s.BatchSize < 1 || s.BatchSize > 1000 || s.QueryTimeout < 1 || s.QueryTimeout > 120 || s.RoundSeconds < 5 || s.RoundSeconds > 300 || s.MaxPages < 1 || s.MaxPages > 2000 {
		return errors.New("invalid sync settings or retention")
	}
	n, ok := new(big.Rat).SetString(s.Tolerance)
	if !ok || n.Sign() < 0 || n.Cmp(big.NewRat(1, 1)) > 0 {
		return errors.New("tolerance must be between 0 and 1")
	}
	return nil
}

type Account struct {
	ID              string `json:"id"`
	Name            string `json:"name"`
	Endpoint        string `json:"endpoint"`
	Eligible        bool   `json:"eligible"`
	SummaryExcluded bool   `json:"summaryExcluded"`
	ExcludedBy      string `json:"excludedBy,omitempty"`
	Groups          string `json:"groups"`
	Multiplier      string `json:"multiplier"`
	SiteID          string `json:"siteId"`
	KeyID           string `json:"keyId"`
	KeyName         string `json:"keyName"`
	BindingState    string `json:"bindingState"`
	Note            string `json:"note"`
	Key             string `json:"-"`
}
type Source struct{ ID, Side, AccountID, SiteID, KeyID, KeyName, Platform string }
type Progress struct {
	Source     Source
	Day        time.Time
	Page, Size int
	Start, End int64
	Complete   bool
	Until      *time.Time
	LastFull   *time.Time
	Signature  string
}
type Record struct {
	ID                                                                                                                string
	At                                                                                                                time.Time
	RequestID, UpstreamRequestID, AccountID, SiteID, KeyID, CustomerID, CustomerName, GroupID, GroupName, Model, Tier string
	Input, Output, Cache                                                                                              int64
	Amount, Cost, Multiplier                                                                                          *string
	BillingType, EventType                                                                                            int
}
type Page struct {
	Items      []map[string]any
	Size       int
	Total      int64
	TotalKnown bool
}
type Key struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Group  string `json:"group"`
	Secret string `json:"-"`
}
type Binding struct {
	AccountID string `json:"accountId"`
	SiteID    string `json:"siteId"`
	KeyID     string `json:"keyId"`
	Confirmed bool   `json:"confirmed"`
}

func text(v any) string {
	switch n := v.(type) {
	case string:
		return strings.TrimSpace(n)
	case json.Number:
		return n.String()
	case float64:
		return fmt.Sprint(n)
	}
	return ""
}
func object(v any) map[string]any { m, _ := v.(map[string]any); return m }
func number(v any) int64 {
	n, _ := new(big.Rat).SetString(text(v))
	if n == nil {
		return 0
	}
	return new(big.Int).Quo(n.Num(), n.Denom()).Int64()
}
func decimal(v any) *string {
	n, ok := new(big.Rat).SetString(text(v))
	if !ok {
		return nil
	}
	s := n.FloatString(12)
	return &s
}
func multiply(a, b any) *string {
	x, ok := new(big.Rat).SetString(text(a))
	y, ok2 := new(big.Rat).SetString(text(b))
	if !ok || !ok2 {
		return nil
	}
	s := new(big.Rat).Mul(x, y).FloatString(12)
	return &s
}
func divide(a, b any) *string {
	x, ok := new(big.Rat).SetString(text(a))
	y, ok2 := new(big.Rat).SetString(text(b))
	if !ok || !ok2 || y.Sign() == 0 {
		return nil
	}
	v := new(big.Rat).Quo(x, y).FloatString(12)
	return &v
}
func requestID(v any) string { return strings.TrimPrefix(text(v), "client:") }
func dayStart(t time.Time) time.Time {
	t = t.In(shanghai)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, shanghai)
}
func dayText(t time.Time) string { return t.In(shanghai).Format("2006-01-02") }
func accountCost(row map[string]any) *string {
	if n := decimal(row["account_stats_cost"]); n != nil {
		return n
	}
	m := row["account_rate_multiplier"]
	if m == nil {
		m = json.Number("1")
	}
	return multiply(row["total_cost"], m)
}
