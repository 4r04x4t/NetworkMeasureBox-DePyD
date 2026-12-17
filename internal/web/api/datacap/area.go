//go:build !router

// Package datacap serves GET /api/data-cap (owner only): speed-test data usage per UTC day
// and per [data_cap] period, per link, configured limits/decisions, remaining allowance, and
// next UTC reset timestamp.
package datacap

import (
	"errors"
	"net/http"
	"time"

	"nmb/internal/clock"
	"nmb/internal/config/schema"
	"nmb/internal/config/speedconf"
	"nmb/internal/speedstore"
	"nmb/internal/web/server"
)

// RouteGet is the route id of GET /api/data-cap.
const (
	RouteGet = "datacap.get"
	pathGet  = "/api/data-cap"
	bytesMB  = 1_000_000
)

// Deps are the data cap view's dependencies.
type Deps struct {
	Usage  func() (speedstore.Usage, speedstore.UsageTrust)
	Config func() (speedconf.DataCap, float64)
	Clock  clock.Clock
}

// Registrar registers routes on the web server.
type Registrar interface{ Register(server.Route) error }

// Area serves the data cap usage view.
type Area struct{ d Deps }

// New checks dependencies and returns a new Area.
func New(d Deps) (*Area, error) {
	if d.Usage == nil || d.Config == nil || d.Clock == nil {
		return nil, errors.New("datacap area: usage, config and clock are needed")
	}
	return &Area{d: d}, nil
}

// Register adds GET /api/data-cap (owner only).
func (a *Area) Register(r Registrar) error {
	return r.Register(server.Route{
		ID:      RouteGet,
		Method:  http.MethodGet,
		Pattern: pathGet,
		Role:    server.RoleOwner,
		Rate:    server.RateRead,
		Handler: a.serveGet,
	})
}

// LimitsView describes configured data cap limits and link decisions.
type LimitsView struct {
	DailyLimitMB  float64 `json:"daily_limit_mb"`
	WiredMB       *int64  `json:"wired_mb,omitempty"`
	WifiMB        *int64  `json:"wifi_mb,omitempty"`
	USBMB         *int64  `json:"usb_mb,omitempty"`
	LAGMB         *int64  `json:"lag_mb,omitempty"`
	DecisionWired string  `json:"decision_wired,omitempty"`
	DecisionWifi  string  `json:"decision_wifi,omitempty"`
	DecisionUSB   string  `json:"decision_usb,omitempty"`
	DecisionLAG   string  `json:"decision_lag,omitempty"`
}

// LinkView shows one interface's counters for the current day and period.
type LinkView struct {
	Link        string `json:"link"`
	DayBytes    int64  `json:"day_bytes"`
	PeriodBytes int64  `json:"period_bytes"`
}

// View is the JSON response of GET /api/data-cap.
type View struct {
	Period            string     `json:"period"`
	ResetDay          int        `json:"reset_day"`
	DayStartTS        int64      `json:"day_start_ts"`
	DayNextResetTS    int64      `json:"day_next_reset_ts"`
	DayBytes          int64      `json:"day_bytes"`
	DayLimitBytes     int64      `json:"day_limit_bytes"`
	DayRemainingBytes *int64     `json:"day_remaining_bytes,omitempty"`
	DayUsedPct        *float64   `json:"day_used_pct,omitempty"`
	DayKnown          bool       `json:"day_known"`
	PeriodStartTS     int64      `json:"period_start_ts"`
	PeriodNextResetTS int64      `json:"period_next_reset_ts"`
	PeriodBytes       int64      `json:"period_bytes"`
	PeriodKnown       bool       `json:"period_known"`
	UnsyncedBytes     int64      `json:"unsynced_bytes"`
	TrustReason       string     `json:"trust_reason,omitempty"`
	Limits            LimitsView `json:"limits"`
	Links             []LinkView `json:"links"`
	UpdatedTS         int64      `json:"updated_ts"`
	NowTS             int64      `json:"now_ts"`
}

func optPtr(o schema.OptInt) *int64 {
	if !o.Set {
		return nil
	}
	v := o.Value
	return &v
}

func nextDayUTC(now time.Time) time.Time {
	u := now.UTC()
	return time.Date(u.Year(), u.Month(), u.Day(), 0, 0, 0, 0, time.UTC).AddDate(0, 0, 1)
}

func nextMonthResetUTC(now time.Time, resetDay int) time.Time {
	r := min(max(resetDay, 1), 28)
	u := now.UTC()
	y, m, d := u.Date()
	if d >= r {
		m++
	}
	return time.Date(y, m, r, 0, 0, 0, 0, time.UTC)
}

func (a *Area) serveGet(*server.Request) server.Answer {
	now := a.d.Clock.Wall().UTC()
	u, tr := a.d.Usage()
	dc, dailyMB := a.d.Config()
	period := string(dc.Period)
	if period != "month" {
		period = "day"
	}
	resetDay := int(min(max(dc.ResetDay, 1), 28))
	nextDay := nextDayUTC(now)
	nextPeriod := nextDay
	if period == "month" {
		nextPeriod = nextMonthResetUTC(now, resetDay)
	}
	v := buildView(now, u, tr, dc, dailyMB, period, resetDay, nextDay, nextPeriod)
	return server.Answer{Body: v}
}

func buildView(now time.Time, u speedstore.Usage, tr speedstore.UsageTrust, dc speedconf.DataCap,
	dailyMB float64, period string, resetDay int, nextDay, nextPeriod time.Time) View {
	v := View{
		Period: period, ResetDay: resetDay,
		DayStartTS: u.DayStartTS, DayNextResetTS: nextDay.UnixMilli(),
		DayBytes: u.DayBytes, DayKnown: tr.DayKnown,
		PeriodStartTS: u.PeriodStartTS, PeriodNextResetTS: nextPeriod.UnixMilli(),
		PeriodBytes: u.PeriodBytes, PeriodKnown: tr.PeriodKnown,
		UnsyncedBytes: u.UnsyncedBytes, TrustReason: tr.Reason,
		Limits: LimitsView{
			DailyLimitMB: dailyMB, WiredMB: optPtr(dc.WiredMB), WifiMB: optPtr(dc.WifiMB),
			USBMB: optPtr(dc.USBMB), LAGMB: optPtr(dc.LAGMB),
			DecisionWired: dc.DecisionWired, DecisionWifi: dc.DecisionWifi,
			DecisionUSB: dc.DecisionUSB, DecisionLAG: dc.DecisionLAG,
		},
		Links:     make([]LinkView, 0, len(u.Links)),
		UpdatedTS: u.UpdatedTS, NowTS: now.UnixMilli(),
	}
	for _, l := range u.Links {
		v.Links = append(v.Links, LinkView{Link: l.Link, DayBytes: l.DayBytes, PeriodBytes: l.PeriodBytes})
	}
	if dailyMB > 0 {
		lim := int64(dailyMB * bytesMB)
		rem := max(lim-u.DayBytes, 0)
		pct := min(max(float64(u.DayBytes)*100/float64(lim), 0), 100)
		v.DayLimitBytes, v.DayRemainingBytes, v.DayUsedPct = lim, &rem, &pct
	}
	return v
}
