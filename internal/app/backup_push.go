package app

import (
	"crypto/subtle"
	"database/sql"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"sort"
	"strings"
	"time"

	"github.com/SherClockHolmes/webpush-go"
)

// ---------- Sao lưu & Khôi phục JSON ----------

type backupData struct {
	Version        int                `json:"version"`
	ExportAt       int64              `json:"export_at"`
	Settings       map[string]string  `json:"settings"`
	Water          []backupWater      `json:"water"`
	Weight         []backupWeight     `json:"weight"`
	Med            []backupMed        `json:"med"`
	Meals          []backupMeal       `json:"meals"`
	WorkJobs       []backupWorkJob    `json:"work_jobs,omitempty"`
	WorkLedger     []backupWorkLedger `json:"work_ledger,omitempty"`
	WorkTombstones []workTombstone    `json:"work_tombstones,omitempty"`
}

type backupWorkJobPayment struct {
	UID    string `json:"uid,omitempty"`
	Date   string `json:"date"`
	Amount int    `json:"amount"`
	Note   string `json:"note"`
	Ts     int64  `json:"ts"`
}

type backupWorkJob struct {
	UID       string                 `json:"uid,omitempty"`
	Date      string                 `json:"date"`
	Customer  string                 `json:"customer"`
	Channel   string                 `json:"channel"`
	Service   string                 `json:"service"`
	Price     int                    `json:"price"`
	Status    string                 `json:"status"`
	Note      string                 `json:"note"`
	Ts        int64                  `json:"ts"`
	UpdatedAt int64                  `json:"updated_at,omitempty"`
	Payments  []backupWorkJobPayment `json:"payments,omitempty"`
}

type backupWorkLedgerAddition struct {
	UID    string `json:"uid,omitempty"`
	Date   string `json:"date"`
	Amount int    `json:"amount"`
	Note   string `json:"note"`
	Ts     int64  `json:"ts"`
}

type backupWorkLedgerRepayment struct {
	UID    string `json:"uid,omitempty"`
	Date   string `json:"date"`
	Amount int    `json:"amount"`
	Note   string `json:"note"`
	Ts     int64  `json:"ts"`
}

type backupWorkLedger struct {
	UID        string                      `json:"uid,omitempty"`
	Date       string                      `json:"date"`
	Category   string                      `json:"category"`
	Amount     int                         `json:"amount"`
	Note       string                      `json:"note"`
	Ts         int64                       `json:"ts"`
	UpdatedAt  int64                       `json:"updated_at,omitempty"`
	Additions  []backupWorkLedgerAddition  `json:"additions,omitempty"`
	Repayments []backupWorkLedgerRepayment `json:"repayments,omitempty"`
}

type backupWater struct {
	Cid  *string `json:"cid,omitempty"`
	Ts   int64   `json:"ts"`
	Date string  `json:"date"`
	Ml   int     `json:"ml"`
}

type backupWeight struct {
	Date string  `json:"date"`
	Kg   float64 `json:"kg"`
	Ts   int64   `json:"ts"`
}

type backupMed struct {
	Date      string `json:"date"`
	Taken     int    `json:"taken"`
	DosesJSON string `json:"doses_json,omitempty"`
	Ts        int64  `json:"ts"`
}

type backupMeal struct {
	Date      string `json:"date"`
	Slot      string `json:"slot"`
	Status    string `json:"status"`
	UpdatedAt int64  `json:"updated_at"`
}

func (s *Server) handleBackup(w http.ResponseWriter, r *http.Request) {
	s.pruneOldHealthData(s.today())
	b := backupData{
		Version:  1,
		ExportAt: s.now().Unix(),
		Settings: s.settings(),
		Water:    []backupWater{},
		Weight:   []backupWeight{},
		Med:      []backupMed{},
		Meals:    []backupMeal{},
	}

	if rows, err := s.db.Query(`SELECT cid, ts, date, ml FROM water_log ORDER BY ts, id`); err == nil {
		for rows.Next() {
			var x backupWater
			var cid sql.NullString
			if rows.Scan(&cid, &x.Ts, &x.Date, &x.Ml) == nil {
				if cid.Valid {
					s := cid.String
					x.Cid = &s
				}
				b.Water = append(b.Water, x)
			}
		}
		rows.Close()
	}

	if rows, err := s.db.Query(`SELECT date, kg, ts FROM weight_log ORDER BY date DESC LIMIT 1`); err == nil {
		for rows.Next() {
			var x backupWeight
			if rows.Scan(&x.Date, &x.Kg, &x.Ts) == nil {
				b.Weight = append(b.Weight, x)
			}
		}
		rows.Close()
	}

	if rows, err := s.db.Query(`SELECT date, taken, COALESCE(doses_json, ''), ts FROM med_log ORDER BY date`); err == nil {
		for rows.Next() {
			var x backupMed
			if rows.Scan(&x.Date, &x.Taken, &x.DosesJSON, &x.Ts) == nil {
				b.Med = append(b.Med, x)
			}
		}
		rows.Close()
	}

	if rows, err := s.db.Query(`SELECT date, slot, status, updated_at FROM meal_plan ORDER BY date, slot`); err == nil {
		for rows.Next() {
			var x backupMeal
			if rows.Scan(&x.Date, &x.Slot, &x.Status, &x.UpdatedAt) == nil {
				b.Meals = append(b.Meals, x)
			}
		}
		rows.Close()
	}

	var jobIDs []int64
	if rows, err := s.db.Query(`SELECT id, COALESCE(uid, ''), date, customer, channel, service, price, status, note, ts, COALESCE(updated_at, 0) FROM work_jobs ORDER BY date, id`); err == nil {
		for rows.Next() {
			var jid int64
			var x backupWorkJob
			if rows.Scan(&jid, &x.UID, &x.Date, &x.Customer, &x.Channel, &x.Service, &x.Price, &x.Status, &x.Note, &x.Ts, &x.UpdatedAt) == nil {
				b.WorkJobs = append(b.WorkJobs, x)
				jobIDs = append(jobIDs, jid)
			}
		}
		rows.Close()
	}
	if len(b.WorkJobs) > 0 {
		jobIdxByID := map[int64]int{}
		for i, jid := range jobIDs {
			jobIdxByID[jid] = i
		}
		if prows, err := s.db.Query(`SELECT job_id, COALESCE(uid, ''), date, amount, note, ts FROM work_job_payments ORDER BY date ASC, id ASC`); err == nil {
			for prows.Next() {
				var jid int64
				var p backupWorkJobPayment
				if prows.Scan(&jid, &p.UID, &p.Date, &p.Amount, &p.Note, &p.Ts) == nil {
					if idx, ok := jobIdxByID[jid]; ok {
						b.WorkJobs[idx].Payments = append(b.WorkJobs[idx].Payments, p)
					}
				}
			}
			prows.Close()
		}
	}

	var ledgerIDs []int64
	if rows, err := s.db.Query(`SELECT id, COALESCE(uid, ''), date, category, amount, note, ts, COALESCE(updated_at, 0) FROM work_ledger ORDER BY date, id`); err == nil {
		for rows.Next() {
			var id int64
			var x backupWorkLedger
			if rows.Scan(&id, &x.UID, &x.Date, &x.Category, &x.Amount, &x.Note, &x.Ts, &x.UpdatedAt) == nil {
				b.WorkLedger = append(b.WorkLedger, x)
				ledgerIDs = append(ledgerIDs, id)
			}
		}
		rows.Close()
	}
	if len(b.WorkLedger) > 0 {
		idxByID := map[int64]int{}
		for i, id := range ledgerIDs {
			idxByID[id] = i
		}
		if arows, err := s.db.Query(`SELECT ledger_id, COALESCE(uid, ''), date, amount, note, ts FROM work_ledger_additions ORDER BY date ASC, id ASC`); err == nil {
			for arows.Next() {
				var lid int64
				var add backupWorkLedgerAddition
				if arows.Scan(&lid, &add.UID, &add.Date, &add.Amount, &add.Note, &add.Ts) == nil {
					if idx, ok := idxByID[lid]; ok {
						b.WorkLedger[idx].Additions = append(b.WorkLedger[idx].Additions, add)
					}
				}
			}
			arows.Close()
		}
		if rrows, err := s.db.Query(`SELECT ledger_id, COALESCE(uid, ''), date, amount, note, ts FROM work_ledger_repayments ORDER BY date ASC, id ASC`); err == nil {
			for rrows.Next() {
				var lid int64
				var rep backupWorkLedgerRepayment
				if rrows.Scan(&lid, &rep.UID, &rep.Date, &rep.Amount, &rep.Note, &rep.Ts) == nil {
					if idx, ok := idxByID[lid]; ok {
						b.WorkLedger[idx].Repayments = append(b.WorkLedger[idx].Repayments, rep)
					}
				}
			}
			rrows.Close()
		}
	}
	if ts := s.queryAllTombstones(); len(ts) > 0 {
		b.WorkTombstones = ts
	}

	fname := fmt.Sprintf("quyenanh-backup-%s.json", s.today())
	w.Header().Set("Content-Disposition", fmt.Sprintf(`attachment; filename="%s"`, fname))
	writeJSON(w, 200, b)
}

func (s *Server) handleRestore(w http.ResponseWriter, r *http.Request) {
	var b backupData
	if !readJSON(w, r, &b) {
		return
	}
	tx, err := s.db.Begin()
	if err != nil {
		serverErr(w, err)
		return
	}
	defer tx.Rollback()

	for k, v := range b.Settings {
		if _, ok := defaultSettings[k]; !ok {
			continue
		}
		if _, err := tx.Exec(`INSERT INTO settings(key,value) VALUES(?,?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, k, v); err != nil {
			serverErr(w, err)
			return
		}
	}

	today := s.today()

	if _, err := tx.Exec(`DELETE FROM water_log`); err != nil {
		serverErr(w, err)
		return
	}
	for _, x := range b.Water {
		if x.Date != today || x.Ml < 1 || x.Ml > 5000 || !validDate(x.Date) {
			continue
		}
		var cid any
		if x.Cid != nil && *x.Cid != "" {
			cid = *x.Cid
		}
		if _, err := tx.Exec(`INSERT OR IGNORE INTO water_log(cid,ts,date,ml) VALUES(?,?,?,?)`, cid, x.Ts, x.Date, x.Ml); err != nil {
			serverErr(w, err)
			return
		}
	}

	if _, err := tx.Exec(`DELETE FROM weight_log`); err != nil {
		serverErr(w, err)
		return
	}
	var latestW *backupWeight
	for i := range b.Weight {
		x := &b.Weight[i]
		if x.Kg < 30 || x.Kg > 300 || !validDate(x.Date) {
			continue
		}
		if latestW == nil || x.Date > latestW.Date || (x.Date == latestW.Date && x.Ts > latestW.Ts) {
			latestW = x
		}
	}
	if latestW != nil {
		if _, err := tx.Exec(`INSERT INTO weight_log(date,kg,ts) VALUES(?,?,?)`, latestW.Date, latestW.Kg, latestW.Ts); err != nil {
			serverErr(w, err)
			return
		}
	}

	if _, err := tx.Exec(`DELETE FROM med_log`); err != nil {
		serverErr(w, err)
		return
	}
	for _, x := range b.Med {
		if x.Date != today || !validDate(x.Date) {
			continue
		}
		t := x.Taken
		if t < 0 {
			t = 0
		}
		if t > 20 {
			t = 20
		}
		if _, err := tx.Exec(`INSERT INTO med_log(date,taken,doses_json,ts) VALUES(?,?,?,?) ON CONFLICT(date) DO UPDATE SET taken=excluded.taken, doses_json=excluded.doses_json, ts=excluded.ts`, x.Date, t, x.DosesJSON, x.Ts); err != nil {
			serverErr(w, err)
			return
		}
	}

	if _, err := tx.Exec(`DELETE FROM meal_plan`); err != nil {
		serverErr(w, err)
		return
	}
	for _, x := range b.Meals {
		if x.Date != today || !validDate(x.Date) || !validSlot(x.Slot) {
			continue
		}
		st := "pending"
		if x.Status == "done" {
			st = "done"
		}
		if _, err := tx.Exec(`INSERT INTO meal_plan(date,slot,items_json,kcal,status,actual_note,updated_at) VALUES(?,?,'[]',0,?,'',?)
			ON CONFLICT(date,slot) DO UPDATE SET status=excluded.status, items_json='[]', kcal=0, actual_note='', updated_at=excluded.updated_at`,
			x.Date, x.Slot, st, x.UpdatedAt); err != nil {
			serverErr(w, err)
			return
		}
	}

	if b.WorkJobs != nil {
		if _, err := tx.Exec(`DELETE FROM work_job_payments`); err != nil {
			serverErr(w, err)
			return
		}
		if _, err := tx.Exec(`DELETE FROM work_jobs`); err != nil {
			serverErr(w, err)
			return
		}
		for _, x := range b.WorkJobs {
			if !validDate(x.Date) || strings.TrimSpace(x.Customer) == "" || strings.TrimSpace(x.Service) == "" || x.Price <= 0 {
				continue
			}
			price := normalizeVND(x.Price)
			uid := sanitizeSyncUID(x.UID)
			if uid == "" {
				uid = s.nextUID("job")
			}
			updatedAt := x.UpdatedAt
			if updatedAt <= 0 {
				updatedAt = x.Ts
			}
			res, err := tx.Exec(`INSERT INTO work_jobs(uid,date,customer,channel,service,price,status,note,ts,updated_at) VALUES(?,?,?,?,?,?,?,?,?,?)`,
				uid, x.Date, strings.TrimSpace(x.Customer), validChannel(x.Channel), strings.TrimSpace(x.Service), price, validJobStatus(x.Status), x.Note, x.Ts, updatedAt)
			if err != nil {
				serverErr(w, err)
				return
			}
			if len(x.Payments) > 0 {
				jid, _ := res.LastInsertId()
				pays := make([]workJobPayment, 0, len(x.Payments))
				for _, p := range x.Payments {
					pays = append(pays, workJobPayment{
						UID:    p.UID,
						Date:   p.Date,
						Amount: p.Amount,
						Note:   p.Note,
						Ts:     p.Ts,
					})
				}
				if err := s.insertVaultJobPayments(tx, jid, price, x.Ts, pays, nil); err != nil {
					serverErr(w, err)
					return
				}
			}
		}
	}

	if b.WorkLedger != nil {
		if _, err := tx.Exec(`DELETE FROM work_ledger_additions`); err != nil {
			serverErr(w, err)
			return
		}
		if _, err := tx.Exec(`DELETE FROM work_ledger_repayments`); err != nil {
			serverErr(w, err)
			return
		}
		if _, err := tx.Exec(`DELETE FROM work_ledger`); err != nil {
			serverErr(w, err)
			return
		}
		for _, x := range b.WorkLedger {
			if !validDate(x.Date) || !validLedgerCategory(x.Category) || x.Amount <= 0 {
				continue
			}
			amt := normalizeVND(x.Amount)
			uid := sanitizeSyncUID(x.UID)
			if uid == "" {
				uid = s.nextUID("ldg")
			}
			updatedAt := x.UpdatedAt
			if updatedAt <= 0 {
				updatedAt = x.Ts
			}
			res, err := tx.Exec(`INSERT INTO work_ledger(uid,date,category,amount,note,ts,updated_at) VALUES(?,?,?,?,?,?,?)`,
				uid, x.Date, x.Category, amt, x.Note, x.Ts, updatedAt)
			if err != nil {
				serverErr(w, err)
				return
			}
			if x.Category == "borrow" && (len(x.Additions) > 0 || len(x.Repayments) > 0) {
				lid, _ := res.LastInsertId()
				addedSum := 0
				if len(x.Additions) > 0 {
					adds := make([]workLedgerAddition, 0, len(x.Additions))
					for _, a := range x.Additions {
						adds = append(adds, workLedgerAddition{
							UID:    a.UID,
							Date:   a.Date,
							Amount: a.Amount,
							Note:   a.Note,
							Ts:     a.Ts,
						})
					}
					if err := s.insertVaultAdditions(tx, lid, x.Ts, adds, nil); err != nil {
						serverErr(w, err)
						return
					}
					_ = tx.QueryRow(`SELECT COALESCE(SUM(amount), 0) FROM work_ledger_additions WHERE ledger_id=?`, lid).Scan(&addedSum)
				}
				if len(x.Repayments) > 0 {
					reps := make([]workLedgerRepayment, 0, len(x.Repayments))
					for _, r := range x.Repayments {
						reps = append(reps, workLedgerRepayment{
							UID:    r.UID,
							Date:   r.Date,
							Amount: r.Amount,
							Note:   r.Note,
							Ts:     r.Ts,
						})
					}
					if err := s.insertVaultRepayments(tx, lid, amt+addedSum, x.Ts, reps, nil); err != nil {
						serverErr(w, err)
						return
					}
				}
			}
		}
	}

	if b.WorkTombstones != nil {
		if _, err := tx.Exec(`DELETE FROM work_tombstones`); err != nil {
			serverErr(w, err)
			return
		}
		for _, tb := range b.WorkTombstones {
			if err := recordTombstoneTx(tx, tb.Kind, tb.UID, tb.Sig, tb.DeletedAt); err != nil {
				serverErr(w, err)
				return
			}
		}
	}

	if _, err := consolidateDuplicateBorrowsTx(tx, s.now().Unix()); err != nil {
		serverErr(w, err)
		return
	}

	if err := tx.Commit(); err != nil {
		serverErr(w, err)
		return
	}
	s.bumpHealthRev()
	s.bumpWorkRev()
	writeJSON(w, 200, map[string]bool{"ok": true})
}

// ---------- Web Push (VAPID) & Nhắc nhở ----------

func (s *Server) vapidKeys() (priv, pub string, err error) {
	err1 := s.db.QueryRow(`SELECT value FROM settings WHERE key='_vapid_priv'`).Scan(&priv)
	err2 := s.db.QueryRow(`SELECT value FROM settings WHERE key='_vapid_pub'`).Scan(&pub)
	if err1 == nil && err2 == nil && priv != "" && pub != "" {
		return priv, pub, nil
	}
	priv, pub, err = webpush.GenerateVAPIDKeys()
	if err != nil {
		return "", "", err
	}
	_, _ = s.db.Exec(`INSERT INTO settings(key,value) VALUES('_vapid_priv',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, priv)
	_, _ = s.db.Exec(`INSERT INTO settings(key,value) VALUES('_vapid_pub',?) ON CONFLICT(key) DO UPDATE SET value=excluded.value`, pub)
	return priv, pub, nil
}

func (s *Server) handlePushKey(w http.ResponseWriter, r *http.Request) {
	_, pub, err := s.vapidKeys()
	if err != nil {
		serverErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]string{"publicKey": pub})
}

func (s *Server) handlePushSubscribe(w http.ResponseWriter, r *http.Request) {
	var in struct {
		Endpoint string `json:"endpoint"`
		Keys     struct {
			P256dh string `json:"p256dh"`
			Auth   string `json:"auth"`
		} `json:"keys"`
	}
	if !readJSON(w, r, &in) {
		return
	}
	if in.Endpoint == "" || in.Keys.P256dh == "" || in.Keys.Auth == "" {
		httpErr(w, 400, "subscription thiếu thông tin")
		return
	}
	if _, err := s.db.Exec(`INSERT INTO push_sub(endpoint,p256dh,auth) VALUES(?,?,?)
		ON CONFLICT(endpoint) DO UPDATE SET p256dh=excluded.p256dh, auth=excluded.auth`,
		in.Endpoint, in.Keys.P256dh, in.Keys.Auth); err != nil {
		serverErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]bool{"ok": true})
}

type pushResult struct {
	Sent      int    `json:"sent"`
	Total     int    `json:"total"`
	LastCode  int    `json:"status"`
	LastError string `json:"error,omitempty"`
}

func (s *Server) handlePushTest(w http.ResponseWriter, r *http.Request) {
	res, err := s.sendPushDetailed("Quyền Anh", "Thông báo thử thành công! Nhắc nhở sức khoẻ hoạt động tốt.", "/")
	if err != nil {
		serverErr(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{
		"ok":     true,
		"sent":   res.Sent,
		"total":  res.Total,
		"status": res.LastCode,
		"error":  res.LastError,
	})
}

func (s *Server) sendPushDetailed(title, body, url string) (pushResult, error) {
	var res pushResult
	priv, pub, err := s.vapidKeys()
	if err != nil {
		return res, err
	}
	rows, err := s.db.Query(`SELECT endpoint, p256dh, auth FROM push_sub`)
	if err != nil {
		return res, err
	}
	defer rows.Close()

	type subRow struct{ ep, p256dh, auth string }
	var subs []subRow
	for rows.Next() {
		var x subRow
		if rows.Scan(&x.ep, &x.p256dh, &x.auth) == nil {
			subs = append(subs, x)
		}
	}
	res.Total = len(subs)
	if len(subs) == 0 {
		return res, nil
	}
	payload, _ := json.Marshal(map[string]string{"title": title, "body": body, "url": url})
	sub := s.cfg.VapidSubject
	if sub == "" {
		sub = "quyenhealth.app@gmail.com"
	} else {
		sub = strings.TrimPrefix(sub, "mailto:")
	}
	for _, x := range subs {
		resp, err := webpush.SendNotification(payload, &webpush.Subscription{
			Endpoint: x.ep,
			Keys:     webpush.Keys{P256dh: x.p256dh, Auth: x.auth},
		}, &webpush.Options{
			Subscriber:      sub,
			VAPIDPublicKey:  pub,
			VAPIDPrivateKey: priv,
			TTL:             3600,
			Urgency:         webpush.UrgencyHigh,
		})
		if err != nil {
			res.LastError = err.Error()
			log.Printf("[PUSH ERROR] ep=%s: %v", x.ep, err)
			continue
		}
		code := resp.StatusCode
		bodyBytes, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		res.LastCode = code

		if code >= 200 && code < 300 {
			res.Sent++
			log.Printf("[PUSH SUCCESS] code=%d ep=%s", code, x.ep)
		} else {
			res.LastError = strings.TrimSpace(string(bodyBytes))
			log.Printf("[PUSH FAIL] code=%d body=%s ep=%s", code, res.LastError, x.ep)
			if code == http.StatusGone || code == http.StatusNotFound {
				_, _ = s.db.Exec(`DELETE FROM push_sub WHERE endpoint=?`, x.ep)
			}
		}
	}
	return res, nil
}

func (s *Server) sendPush(title, body, url string) (int, error) {
	res, err := s.sendPushDetailed(title, body, url)
	return res.Sent, err
}

// handleTick dùng cho cron bên ngoài (cron-job.org / UptimeRobot) ping giữ/đánh thức Koyeb
// và kích hoạt kiểm tra nhắc nhở.
func (s *Server) handleTick(w http.ResponseWriter, r *http.Request) {
	if s.cfg.TickToken != "" {
		tok := r.URL.Query().Get("token")
		if tok == "" {
			tok = r.Header.Get("X-Tick-Token")
		}
		if subtle.ConstantTimeCompare([]byte(tok), []byte(s.cfg.TickToken)) != 1 && !s.authed(r) {
			httpErr(w, http.StatusUnauthorized, "sai tick token")
			return
		}
	}
	triggered := s.tick(s.now())
	writeJSON(w, 200, map[string]any{"ok": true, "triggered": triggered, "date": s.today()})
}

func (s *Server) markNotified(key string, now time.Time) bool {
	var ts int64
	if err := s.db.QueryRow(`SELECT ts FROM notif_log WHERE key=?`, key).Scan(&ts); err == nil {
		return false
	}
	_, err := s.db.Exec(`INSERT OR IGNORE INTO notif_log(key,ts) VALUES(?,?)`, key, now.Unix())
	return err == nil
}

// reachedHM kiểm tra hiện tại đã qua giờ hm ("HH:MM") trong ngày và không trễ quá 90 phút.
func reachedHM(nowVN time.Time, hm string) bool {
	t, err := time.Parse("15:04", hm)
	if err != nil {
		return false
	}
	cur := nowVN.Hour()*60 + nowVN.Minute()
	due := t.Hour()*60 + t.Minute()
	return cur >= due && cur <= due+90
}

func parseHMList(raw, fallback string) []string {
	s := strings.TrimSpace(raw)
	if s == "" {
		s = strings.TrimSpace(fallback)
	}
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	var out []string
	seen := map[string]bool{}
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if validHM(p) && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	sort.Strings(out)
	return out
}

func (s *Server) tick(now time.Time) []string {
	set := s.settings()
	nowVN := now.In(s.loc)
	date := nowVN.Format("2006-01-02")
	var fired []string

	// Dọn notif_log cũ hơn 7 ngày và chỉ giữ dữ liệu sức khoẻ ngày hôm nay
	_, _ = s.db.Exec(`DELETE FROM notif_log WHERE ts < ?`, now.Add(-7*24*time.Hour).Unix())
	s.pruneOldHealthData(date)

	// 1. Nhắc đo cân nặng buổi sáng (hỗ trợ nhiều mốc tự chọn)
	weightTimes := parseHMList(set["remind_weight_times"], set["t_weight"])
	for i, hm := range weightTimes {
		if reachedHM(nowVN, hm) {
			var kg float64
			if err := s.db.QueryRow(`SELECT kg FROM weight_log WHERE date=?`, date).Scan(&kg); err != nil {
				key := fmt.Sprintf("%s|weight_%s", date, hm)
				if s.markNotified(key, now) {
					msg := "Quyền ơi, nhớ bước lên cân trước khi ăn sáng nhé!"
					if i > 0 {
						msg = fmt.Sprintf("Mốc nhắc %s: Quyền chưa ghi nhận cân nặng hôm nay, nhớ cân và lưu nhé!", hm)
					}
					_, _ = s.sendPush("Đo cân buổi sáng", msg, "/#weight")
					fired = append(fired, key)
				}
			}
		}
	}

	// 2. Nhắc uống thuốc theo đúng số lần đặt lịch nhắc (mỗi mốc nhắc = 1 cữ uống thuốc)
	medTimes := s.medScheduleTimes(set)
	medTarget := len(medTimes)
	takenCount := s.medTakenCount(date)
	for i, hm := range medTimes {
		needCount := i + 1
		if reachedHM(nowVN, hm) && takenCount < needCount {
			key := fmt.Sprintf("%s|med_%s", date, hm)
			if s.markNotified(key, now) {
				msg := fmt.Sprintf("Cữ thuốc lần %d/%d (%s): Đến giờ uống thuốc rồi Quyền ơi! (Đã uống %d/%d lần)", needCount, medTarget, hm, takenCount, medTarget)
				_, _ = s.sendPush("Nhắc uống thuốc", msg, "/")
				fired = append(fired, key)
			}
		}
	}

	// 3. Nhắc uống nước theo các mốc giờ tự chọn
	waterTimes := parseHMList(set["remind_water_times"], "10:00,14:00,17:00,20:00")
	waterTotal := s.waterTotal(date)
	waterMin := int(fnum(set, "water_min"))
	if waterMin <= 0 {
		waterMin = 2500
	}
	numWaterTimes := len(waterTimes)
	if numWaterTimes > 0 {
		for i, hm := range waterTimes {
			ratio := float64(i+1) / float64(numWaterTimes)
			if ratio > 0.92 {
				ratio = 0.92
			}
			need := int(float64(waterMin) * ratio)
			if reachedHM(nowVN, hm) && waterTotal < need {
				key := fmt.Sprintf("%s|water_%s", date, hm)
				if s.markNotified(key, now) {
					msg := fmt.Sprintf("Mới uống %d/%dml hôm nay. Làm thêm 1 cốc nước lọc nhé!", waterTotal, waterMin)
					_, _ = s.sendPush("Uống thêm nước lọc", msg, "/")
					fired = append(fired, key)
				}
			}
		}
	}

	// 4. Nhắc đi ngủ sớm (hỗ trợ nhiều mốc tự chọn)
	sleepTimes := parseHMList(set["remind_sleep_times"], set["t_sleep"])
	for i, hm := range sleepTimes {
		if reachedHM(nowVN, hm) {
			key := fmt.Sprintf("%s|sleep_%s", date, hm)
			if s.markNotified(key, now) {
				msg := "Bác sĩ dặn hạn chế thức khuya để tốt cho gan. Chuẩn bị đi ngủ thôi Quyền ơi!"
				if i > 0 {
					msg = fmt.Sprintf("Mốc nhắc %s: Đã muộn rồi, Quyền hãy nghỉ ngơi và đi ngủ để bảo vệ gan nhé.", hm)
				}
				_, _ = s.sendPush("Đến giờ nghỉ ngơi", msg, "/")
				fired = append(fired, key)
			}
		}
	}

	return fired
}

