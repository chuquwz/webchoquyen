package app

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	db, err := OpenDB(t.TempDir())
	if err != nil {
		t.Fatalf("OpenDB: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	static := fstest.MapFS{
		"index.html": {Data: []byte("<html></html>")},
		"style.css":  {Data: []byte("body{}")},
		"app.js":     {Data: []byte("")},
		"sw.js":      {Data: []byte("")},
	}
	srv, err := New(Config{Pin: "0312"}, db, static)
	if err != nil {
		t.Fatalf("New server: %v", err)
	}
	return srv
}

func authedReq(srv *Server, method, target string, body any) *http.Request {
	var buf bytes.Buffer
	if body != nil {
		_ = json.NewEncoder(&buf).Encode(body)
	}
	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(&http.Cookie{Name: "qh", Value: srv.sessionToken()})
	return req
}

func TestWorkFlowAndExport(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	today := srv.today()

	// 1. Tạo 2 đơn dịch vụ: 1 đơn TT (200k), 1 đơn CTT (80k)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/job", map[string]any{
		"date":     today,
		"customer": "Lý Tuấn",
		"channel":  "ZL",
		"service":  "BYPASS MDM X4",
		"price":    200, // tự động nhân 1000 -> 200.000đ
		"status":   "TT",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 creating job 1, got %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/job", map[string]any{
		"date":     today,
		"customer": "Điện Thoại Nguyên Trường",
		"channel":  "ZL",
		"service":  "FIX VOLTE OPPO A55S 5G",
		"price":    80000,
		"status":   "CTT",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 creating job 2, got %d: %s", w.Code, w.Body.String())
	}

	// 2. Tạo 2 khoản thu chi / quỹ: 10k thuê tools (expense) + 155k nộp quỹ (fund_in)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/ledger", map[string]any{
		"date":     today,
		"category": "expense",
		"amount":   10, // 10.000đ
		"note":     "Thuê tools",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 creating ledger 1, got %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/ledger", map[string]any{
		"date":     today,
		"category": "fund_in",
		"amount":   155000,
		"note":     "Nộp quỹ ngày",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 creating ledger 2, got %d: %s", w.Code, w.Body.String())
	}

	// 3. Kiểm tra GET /api/work
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work?date="+today, nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 GET /api/work, got %d", w.Code)
	}
	var resp struct {
		DaySummary      workSummary           `json:"day_summary"`
		UnpaidGroups    []unpaidCustomerGroup `json:"unpaid_groups"`
		TotalUnpaidAll  int                   `json:"total_unpaid_all"`
		TotalUnpaidJobs int                   `json:"total_unpaid_jobs"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &resp); err != nil {
		t.Fatalf("unmarshal work response: %v", err)
	}
	if resp.DaySummary.TotalRevenue != 280000 {
		t.Fatalf("expected total revenue 280000, got %d", resp.DaySummary.TotalRevenue)
	}
	if resp.DaySummary.PaidAmount != 200000 || resp.DaySummary.UnpaidAmount != 80000 {
		t.Fatalf("unexpected paid/unpaid: %+v", resp.DaySummary)
	}
	if resp.DaySummary.ExpenseAmount != 10000 || resp.DaySummary.NetCash != 190000 || resp.DaySummary.FundIn != 155000 {
		t.Fatalf("unexpected ledger summary: %+v", resp.DaySummary)
	}
	if len(resp.UnpaidGroups) != 1 || resp.UnpaidGroups[0].Customer != "Điện Thoại Nguyên Trường" || resp.TotalUnpaidAll != 80000 {
		t.Fatalf("unexpected unpaid groups: %+v", resp.UnpaidGroups)
	}

	// 4. Kiểm tra xuất file CSV Excel
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work/export?month="+today[:7], nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 GET /api/work/export, got %d", w.Code)
	}
	csvBody := w.Body.String()
	if !strings.Contains(csvBody, "BYPASS MDM X4") || !strings.Contains(csvBody, "Điện Thoại Nguyên Trường") {
		t.Fatalf("CSV export missing expected content: %s", csvBody)
	}

	// 5. Tất toán toàn bộ nợ CTT của khách "Điện Thoại Nguyên Trường"
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/job/pay-customer", map[string]any{
		"customer": "Điện Thoại Nguyên Trường",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 pay-customer, got %d", w.Code)
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work?date="+today, nil))
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.DaySummary.PaidAmount != 280000 || resp.DaySummary.UnpaidAmount != 0 || len(resp.UnpaidGroups) != 0 {
		t.Fatalf("expected all paid after pay-customer, got %+v", resp.DaySummary)
	}

	// 6. Kiểm tra đồng bộ Két Tài Chính Máy Cá Nhân (/api/work/vault) khi Redeploy sang DB mới
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work/vault", nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 GET /api/work/vault, got %d", w.Code)
	}
	var vault struct {
		DBID   string       `json:"db_id"`
		Jobs   []workJob    `json:"jobs"`
		Ledger []workLedger `json:"ledger"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &vault)
	if len(vault.Jobs) != 2 || len(vault.Ledger) != 2 || vault.DBID == "" {
		t.Fatalf("unexpected vault content: %+v", vault)
	}

	// Tạo server mới hoàn toàn (mô phỏng container mới sau khi Redeploy trên Koyeb)
	freshSrv := newTestServer(t)
	freshH := freshSrv.Handler()

	w = httptest.NewRecorder()
	freshH.ServeHTTP(w, authedReq(freshSrv, "POST", "/api/work/vault", map[string]any{
		"mode":   "merge",
		"jobs":   vault.Jobs,
		"ledger": vault.Ledger,
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 POST /api/work/vault on fresh server, got %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	freshH.ServeHTTP(w, authedReq(freshSrv, "GET", "/api/work?date="+today, nil))
	_ = json.Unmarshal(w.Body.Bytes(), &resp)
	if resp.DaySummary.TotalRevenue != 280000 || resp.DaySummary.NetCash != 270000 {
		t.Fatalf("expected restored revenue 280000 and net 270000 on fresh server, got %+v", resp.DaySummary)
	}
}

func TestMultiDoseMedByReminderSchedule(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	today := srv.today()

	// Mặc định có 3 mốc nhắc thuốc (08:00, 12:30, 20:00) -> target_count = 3
	w := httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/today", nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 GET /api/today, got %d", w.Code)
	}
	var todayResp struct {
		Med struct {
			Taken       bool     `json:"taken"`
			TakenCount  int      `json:"taken_count"`
			TargetCount int      `json:"target_count"`
			Times       []string `json:"times"`
		} `json:"med"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &todayResp)
	if todayResp.Med.TargetCount != 3 || todayResp.Med.TakenCount != 0 || todayResp.Med.Taken {
		t.Fatalf("expected target 3 and taken 0, got %+v", todayResp.Med)
	}

	// Ghi nhận uống lần 1/3 -> taken_count = 1, taken = false (chưa đủ 3 lần)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "PUT", "/api/med", map[string]any{
		"date":        today,
		"taken_count": 1,
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 PUT /api/med, got %d", w.Code)
	}
	var medResp struct {
		Taken       bool `json:"taken"`
		TakenCount  int  `json:"taken_count"`
		TargetCount int  `json:"target_count"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &medResp)
	if medResp.TakenCount != 1 || medResp.TargetCount != 3 || medResp.Taken {
		t.Fatalf("expected 1/3 not yet complete, got %+v", medResp)
	}

	// Ghi nhận uống đủ 3/3 -> taken_count = 3, taken = true
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "PUT", "/api/med", map[string]any{
		"date":        today,
		"taken_count": 3,
	}))
	_ = json.Unmarshal(w.Body.Bytes(), &medResp)
	if medResp.TakenCount != 3 || !medResp.Taken {
		t.Fatalf("expected 3/3 complete, got %+v", medResp)
	}
}

func TestMealChecklistDefault3Meals(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	today := srv.today()

	// 1. Mặc định GET /api/today trả về đúng 3 bữa (breakfast, lunch, dinner) với status = "pending"
	w := httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/today", nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 GET /api/today, got %d", w.Code)
	}
	var todayResp struct {
		MealsTarget int       `json:"meals_target"`
		Meals       []mealRow `json:"meals"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &todayResp); err != nil {
		t.Fatalf("unmarshal /api/today: %v", err)
	}
	if todayResp.MealsTarget != 3 || len(todayResp.Meals) != 3 {
		t.Fatalf("expected 3 default meals, got target=%d len=%d", todayResp.MealsTarget, len(todayResp.Meals))
	}
	expectedSlots := []string{"breakfast", "lunch", "dinner"}
	for i, sl := range expectedSlots {
		if todayResp.Meals[i].Slot != sl || todayResp.Meals[i].Status != "pending" {
			t.Fatalf("meal %d expected (%s, pending), got (%s, %s)", i, sl, todayResp.Meals[i].Slot, todayResp.Meals[i].Status)
		}
	}

	// 2. POST /api/meals/check đánh dấu breakfast là "done" (200) và từ chối "swapped" (400)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/meals/check", map[string]any{
		"slot":   "breakfast",
		"status": "done",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 POST /api/meals/check done, got %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/meals/check", map[string]any{
		"slot":   "lunch",
		"status": "swapped",
	}))
	if w.Code != 400 {
		t.Fatalf("expected 400 POST /api/meals/check swapped, got %d: %s", w.Code, w.Body.String())
	}

	// 3. GET /api/today phản ánh đúng breakfast="done", lunch/dinner="pending"
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/today", nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 GET /api/today after check, got %d", w.Code)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &todayResp); err != nil {
		t.Fatalf("unmarshal /api/today after check: %v", err)
	}
	if len(todayResp.Meals) != 3 {
		t.Fatalf("expected 3 meals in /api/today, got %d", len(todayResp.Meals))
	}
	wantStatus := map[string]string{"breakfast": "done", "lunch": "pending", "dinner": "pending"}
	for _, r := range todayResp.Meals {
		if r.Date != today {
			t.Fatalf("expected today (%s), got %s", today, r.Date)
		}
		if r.Status != wantStatus[r.Slot] {
			t.Fatalf("slot %s expected status %s, got %s", r.Slot, wantStatus[r.Slot], r.Status)
		}
	}
}

func TestPruneOldHealthDataPrunesWeightHistory(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	today := srv.today()
	yesterday := addDays(today, -1)

	// Ghi dữ liệu sức khoẻ ngày hôm qua và cân nặng 2 ngày
	if _, err := srv.db.Exec(`INSERT INTO water_log(ts, date, ml) VALUES(?, ?, ?)`, 1000, yesterday, 500); err != nil {
		t.Fatalf("insert old water: %v", err)
	}
	if _, err := srv.db.Exec(`INSERT INTO med_log(date, taken, ts) VALUES(?, ?, ?)`, yesterday, 2, 1000); err != nil {
		t.Fatalf("insert old med: %v", err)
	}
	if _, err := srv.db.Exec(`INSERT INTO meal_plan(date, slot, items_json, kcal, status, actual_note, updated_at) VALUES(?, 'breakfast', '[]', 0, 'done', '', 1000)`, yesterday); err != nil {
		t.Fatalf("insert old meal: %v", err)
	}
	if _, err := srv.db.Exec(`INSERT INTO weight_log(date, kg, ts) VALUES(?, ?, ?), (?, ?, ?)`, yesterday, 97.5, 1000, today, 97.0, 2000); err != nil {
		t.Fatalf("insert weights: %v", err)
	}

	// Gọi GET /api/today -> tự động xoá nước/thuốc/bữa ăn ngày cũ và xoá lịch sử cân cũ (chỉ giữ 1 mốc mới nhất)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/today", nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 GET /api/today, got %d", w.Code)
	}

	var cnt int
	_ = srv.db.QueryRow(`SELECT COUNT(*) FROM water_log WHERE date=?`, yesterday).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("expected old water_log deleted, got %d", cnt)
	}
	_ = srv.db.QueryRow(`SELECT COUNT(*) FROM med_log WHERE date=?`, yesterday).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("expected old med_log deleted, got %d", cnt)
	}
	_ = srv.db.QueryRow(`SELECT COUNT(*) FROM meal_plan WHERE date=?`, yesterday).Scan(&cnt)
	if cnt != 0 {
		t.Fatalf("expected old meal_plan deleted, got %d", cnt)
	}
	_ = srv.db.QueryRow(`SELECT COUNT(*) FROM weight_log`).Scan(&cnt)
	if cnt != 1 {
		t.Fatalf("expected only latest weight_log preserved, got %d", cnt)
	}

	var todayResp struct {
		Weight map[string]json.RawMessage `json:"weight"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &todayResp); err != nil {
		t.Fatalf("unmarshal /api/today weight: %v", err)
	}
	if _, hasRows := todayResp.Weight["rows"]; hasRows {
		t.Fatalf("expected /api/today weight.rows removed, got %s", string(todayResp.Weight["rows"]))
	}
	var todayVal float64
	if err := json.Unmarshal(todayResp.Weight["today"], &todayVal); err != nil || todayVal != 97.0 {
		t.Fatalf("expected weight.today == 97.0, got %s (%v)", string(todayResp.Weight["today"]), err)
	}
	var lastRow weightRow
	if err := json.Unmarshal(todayResp.Weight["last"], &lastRow); err != nil || lastRow.Kg != 97.0 {
		t.Fatalf("expected weight.last.kg == 97.0, got %s (%v)", string(todayResp.Weight["last"]), err)
	}
}

func TestBorrowPartialRepaymentAndVaultSync(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	today := srv.today()
	nextDay := addDays(today, 1)

	// 1. Tạo khoản Mượn 2.000.000đ ("A Mạnh")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/ledger", map[string]any{
		"date":     today,
		"category": "borrow",
		"amount":   2000000,
		"note":     "A Mạnh",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 creating borrow, got %d: %s", w.Code, w.Body.String())
	}
	var createResp struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &createResp)
	if createResp.ID <= 0 {
		t.Fatalf("expected valid ledger id, got %+v", createResp)
	}

	// 2. Trả lần 1: 500 (tự nhân 1000 = 500.000đ) vào hôm nay
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/ledger/"+strconvItoa64(createResp.ID)+"/repay", map[string]any{
		"date":   today,
		"amount": 500,
		"note":   "Chuyển khoản lần 1",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 repay 1, got %d: %s", w.Code, w.Body.String())
	}
	var repay1Resp struct {
		RepaymentID     int64 `json:"repayment_id"`
		PaidAmount      int   `json:"paid_amount"`
		RemainingAmount int   `json:"remaining_amount"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &repay1Resp)
	if repay1Resp.PaidAmount != 500000 || repay1Resp.RemainingAmount != 1500000 {
		t.Fatalf("unexpected repay 1 totals: %+v", repay1Resp)
	}

	// 3. Trả lần 2: 300.000đ vào ngày hôm sau -> còn nợ 1.200.000đ
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/ledger/"+strconvItoa64(createResp.ID)+"/repay", map[string]any{
		"date":   nextDay,
		"amount": 300000,
		"note":   "Tiền mặt lần 2",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 repay 2, got %d: %s", w.Code, w.Body.String())
	}
	var repay2Resp struct {
		RepaymentID     int64 `json:"repayment_id"`
		PaidAmount      int   `json:"paid_amount"`
		RemainingAmount int   `json:"remaining_amount"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &repay2Resp)
	if repay2Resp.PaidAmount != 800000 || repay2Resp.RemainingAmount != 1200000 {
		t.Fatalf("unexpected repay 2 totals: %+v", repay2Resp)
	}

	// 4. Cho phép trả thừa (còn 1.200.000đ, trả 1.500.000đ) -> remaining_amount về 0, settled = true
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/ledger/"+strconvItoa64(createResp.ID)+"/repay", map[string]any{
		"date":   today,
		"amount": 1500000,
		"note":   "Trả hết + thêm 300k",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 over-repay, got %d: %s", w.Code, w.Body.String())
	}
	var overResp struct {
		RepaymentID     int64 `json:"repayment_id"`
		PaidAmount      int   `json:"paid_amount"`
		RemainingAmount int   `json:"remaining_amount"`
		OverpaidAmount  int   `json:"overpaid_amount"`
		Settled         bool  `json:"settled"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &overResp)
	if !overResp.Settled || overResp.RemainingAmount != 0 || overResp.PaidAmount != 2300000 || overResp.OverpaidAmount != 300000 {
		t.Fatalf("unexpected over-repay totals: %+v", overResp)
	}

	// 5. Kiểm tra GET /api/work?date=today
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work?date="+today, nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 GET /api/work, got %d", w.Code)
	}
	var workResp struct {
		Ledger     []workLedger `json:"ledger"`
		DaySummary workSummary  `json:"day_summary"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &workResp)
	if len(workResp.Ledger) != 1 {
		t.Fatalf("expected 1 ledger item, got %d", len(workResp.Ledger))
	}
	bItem := workResp.Ledger[0]
	if bItem.Amount != 2000000 || bItem.PaidAmount != 2300000 || bItem.RemainingAmount != 0 || len(bItem.Repayments) != 3 {
		t.Fatalf("unexpected settled borrow item state: %+v", bItem)
	}
	if workResp.DaySummary.BorrowAmount != 0 || workResp.DaySummary.RepayAmount != 2000000 {
		t.Fatalf("unexpected settled day summary: %+v", workResp.DaySummary)
	}

	// 6. Kiểm tra đồng bộ Vault sang server mới khi redeploy giữ nguyên cả lần trả thừa
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work/vault", nil))
	var vault struct {
		Jobs   []workJob    `json:"jobs"`
		Ledger []workLedger `json:"ledger"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &vault)

	freshSrv := newTestServer(t)
	freshH := freshSrv.Handler()
	w = httptest.NewRecorder()
	freshH.ServeHTTP(w, authedReq(freshSrv, "POST", "/api/work/vault", map[string]any{
		"mode":   "merge",
		"jobs":   vault.Jobs,
		"ledger": vault.Ledger,
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 vault sync, got %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	freshH.ServeHTTP(w, authedReq(freshSrv, "GET", "/api/work?date="+today, nil))
	_ = json.Unmarshal(w.Body.Bytes(), &workResp)
	if len(workResp.Ledger) != 1 || len(workResp.Ledger[0].Repayments) != 3 || workResp.Ledger[0].RemainingAmount != 0 || workResp.Ledger[0].PaidAmount != 2300000 {
		t.Fatalf("expected over-repayments preserved after vault sync, got %+v", workResp.Ledger)
	}

	// 7. Xoá lần trả thừa trên server gốc -> số tiền nợ khôi phục đúng 1.200.000đ
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "DELETE", "/api/work/repayment/"+strconvItoa64(overResp.RepaymentID), nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 delete repayment, got %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work?date="+today, nil))
	_ = json.Unmarshal(w.Body.Bytes(), &workResp)
	if workResp.Ledger[0].RemainingAmount != 1200000 || len(workResp.Ledger[0].Repayments) != 2 {
		t.Fatalf("expected remaining 1200000 and 2 repayments after delete, got %+v", workResp.Ledger[0])
	}

	// 8. Xoá hoàn toàn khoản mượn bất cứ lúc nào -> cascade xoá luôn lịch sử trả tiền
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "DELETE", "/api/work/ledger/"+strconvItoa64(createResp.ID), nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 delete borrow, got %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work?date="+today, nil))
	_ = json.Unmarshal(w.Body.Bytes(), &workResp)
	if len(workResp.Ledger) != 0 {
		t.Fatalf("expected empty ledger after borrow deletion, got %+v", workResp.Ledger)
	}
}

func TestDebtJobPartialPaymentAndVaultSync(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	today := srv.today()
	nextDay := "2026-11-28"
	if today == nextDay {
		nextDay = "2026-11-29"
	}

	// 1. Tạo 1 đơn nợ CTT (2.000.000đ) và 1 đơn tiền mặt TT (500.000đ)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/job", map[string]any{
		"date":     today,
		"customer": "Nghia va Binh",
		"channel":  "ZL",
		"service":  "UP VƯỢT QUYỀN",
		"price":    2000000,
		"status":   "CTT",
		"note":     "Ghi nợ ban đầu",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 creating CTT job, got %d: %s", w.Code, w.Body.String())
	}
	var createDebtResp struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &createDebtResp)
	debtJobID := createDebtResp.ID

	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/job", map[string]any{
		"date":     today,
		"customer": "Khách Lẻ",
		"channel":  "FB",
		"service":  "FRP SS",
		"price":    500000,
		"status":   "TT",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 creating cash job, got %d: %s", w.Code, w.Body.String())
	}

	// Đơn TT ngay từ đầu không xuất hiện trong debt_groups
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work?date="+today, nil))
	var initResp struct {
		UnpaidGroups []unpaidCustomerGroup `json:"unpaid_groups"`
		DebtGroups   []unpaidCustomerGroup `json:"debt_groups"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &initResp)
	if len(initResp.DebtGroups) != 1 || len(initResp.UnpaidGroups) != 1 {
		t.Fatalf("expected 1 debt group and 1 unpaid group, got debt=%d unpaid=%d", len(initResp.DebtGroups), len(initResp.UnpaidGroups))
	}

	// 2. Trả lần 1: 500.000đ vào today -> còn nợ 1.500.000đ, status vẫn là CTT
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/job/"+strconvItoa64(debtJobID)+"/pay", map[string]any{
		"date":   today,
		"amount": 500000,
		"note":   "CK lần 1",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 debt pay 1, got %d: %s", w.Code, w.Body.String())
	}
	var pay1Resp struct {
		PaymentID       int64  `json:"payment_id"`
		Status          string `json:"status"`
		PaidAmount      int    `json:"paid_amount"`
		RemainingAmount int    `json:"remaining_amount"`
		Settled         bool   `json:"settled"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &pay1Resp)
	if pay1Resp.Settled || pay1Resp.Status != "CTT" || pay1Resp.PaidAmount != 500000 || pay1Resp.RemainingAmount != 1500000 {
		t.Fatalf("unexpected pay 1 totals: %+v", pay1Resp)
	}

	// 3. Trả lần 2: 300.000đ vào nextDay -> còn nợ 1.200.000đ
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/job/"+strconvItoa64(debtJobID)+"/pay", map[string]any{
		"date":   nextDay,
		"amount": 300000,
		"note":   "Tiền mặt lần 2",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 debt pay 2, got %d: %s", w.Code, w.Body.String())
	}

	// Kiểm tra tổng kết nextDay có PaidAmount = 300.000đ (ghi nhận đúng theo ngày trả)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work?date="+nextDay, nil))
	var nextWorkResp struct {
		DaySummary workSummary `json:"day_summary"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &nextWorkResp)
	if nextWorkResp.DaySummary.PaidAmount != 300000 {
		t.Fatalf("expected nextDay PaidAmount=300000 from job payment, got %+v", nextWorkResp.DaySummary)
	}

	// 4. Trả lần 3 (cho phép trả thừa: còn 1.200.000đ, trả 1.500.000đ) -> settled = true, status = TT
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/job/"+strconvItoa64(debtJobID)+"/pay", map[string]any{
		"date":   today,
		"amount": 1500000,
		"note":   "Trả hết + thêm 300k",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 over-pay debt, got %d: %s", w.Code, w.Body.String())
	}
	var overPayResp struct {
		PaymentID       int64  `json:"payment_id"`
		Status          string `json:"status"`
		PaidAmount      int    `json:"paid_amount"`
		RemainingAmount int    `json:"remaining_amount"`
		OverpaidAmount  int    `json:"overpaid_amount"`
		Settled         bool   `json:"settled"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &overPayResp)
	if !overPayResp.Settled || overPayResp.Status != "TT" || overPayResp.RemainingAmount != 0 || overPayResp.PaidAmount != 2300000 || overPayResp.OverpaidAmount != 300000 {
		t.Fatalf("unexpected over-pay totals: %+v", overPayResp)
	}

	// 5. GET /api/work?date=today: unpaid_groups rỗng nhưng debt_groups vẫn lưu lịch sử + settled = true
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work?date="+today, nil))
	var workResp struct {
		UnpaidGroups []unpaidCustomerGroup `json:"unpaid_groups"`
		DebtGroups   []unpaidCustomerGroup `json:"debt_groups"`
		DaySummary   workSummary           `json:"day_summary"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &workResp)
	if len(workResp.UnpaidGroups) != 0 {
		t.Fatalf("expected 0 unpaid_groups when settled, got %+v", workResp.UnpaidGroups)
	}
	if len(workResp.DebtGroups) != 1 || !workResp.DebtGroups[0].Settled || workResp.DebtGroups[0].SettledCount != 1 {
		t.Fatalf("expected 1 settled debt group, got %+v", workResp.DebtGroups)
	}
	dJob := workResp.DebtGroups[0].Jobs[0]
	if dJob.Status != "TT" || dJob.PaidAmount != 2300000 || dJob.RemainingAmount != 0 || len(dJob.Payments) != 3 {
		t.Fatalf("unexpected settled debt job: %+v", dJob)
	}
	if workResp.DaySummary.UnpaidAmount != 0 || workResp.DaySummary.PaidAmount != 2500000 {
		t.Fatalf("unexpected day summary after debt settlement: %+v", workResp.DaySummary)
	}

	// 6. Đồng bộ Vault sang server mới giữ nguyên lịch sử trả nợ + trạng thái Đã trả xong
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work/vault", nil))
	var vault struct {
		Jobs   []workJob    `json:"jobs"`
		Ledger []workLedger `json:"ledger"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &vault)

	freshSrv := newTestServer(t)
	freshH := freshSrv.Handler()
	w = httptest.NewRecorder()
	freshH.ServeHTTP(w, authedReq(freshSrv, "POST", "/api/work/vault", map[string]any{
		"mode":   "merge",
		"jobs":   vault.Jobs,
		"ledger": vault.Ledger,
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 debt vault merge sync, got %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	freshH.ServeHTTP(w, authedReq(freshSrv, "GET", "/api/work?date="+today, nil))
	_ = json.Unmarshal(w.Body.Bytes(), &workResp)
	if len(workResp.DebtGroups) != 1 || len(workResp.DebtGroups[0].Jobs[0].Payments) != 3 || !workResp.DebtGroups[0].Settled {
		t.Fatalf("expected settled debt group & 3 payments preserved after vault sync, got %+v", workResp.DebtGroups)
	}

	// 7. Xoá lần trả thừa -> đơn tự động quay lại CTT với remaining_amount = 1.200.000đ
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "DELETE", "/api/work/job-payment/"+strconvItoa64(overPayResp.PaymentID), nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 delete job payment, got %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work?date="+today, nil))
	_ = json.Unmarshal(w.Body.Bytes(), &workResp)
	if len(workResp.UnpaidGroups) != 1 || workResp.UnpaidGroups[0].TotalAmount != 1200000 {
		t.Fatalf("expected unpaid group 1200000 after payment delete, got %+v", workResp.UnpaidGroups)
	}
	if workResp.DebtGroups[0].Settled || workResp.DebtGroups[0].Jobs[0].Status != "CTT" || len(workResp.DebtGroups[0].Jobs[0].Payments) != 2 {
		t.Fatalf("expected job reverted to CTT with 2 payments, got %+v", workResp.DebtGroups[0])
	}

	// 8. Thu hết nợ theo khách -> tự ghi nhận lần trả còn lại và vẫn lưu trong debt_groups
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/job/pay-customer", map[string]any{
		"customer": "Nghia va Binh",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 pay-customer, got %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work?date="+today, nil))
	_ = json.Unmarshal(w.Body.Bytes(), &workResp)
	if len(workResp.UnpaidGroups) != 0 || len(workResp.DebtGroups) != 1 || !workResp.DebtGroups[0].Settled {
		t.Fatalf("expected unpaid=0 and settled debt_group=1 after pay-customer, got unpaid=%+v debt=%+v", workResp.UnpaidGroups, workResp.DebtGroups)
	}
	if len(workResp.DebtGroups[0].Jobs[0].Payments) != 3 || workResp.DebtGroups[0].Jobs[0].PaidAmount != 2000000 {
		t.Fatalf("expected auto-recorded final payment totaling 2000000, got %+v", workResp.DebtGroups[0].Jobs[0])
	}

	// 9. Xoá hoàn toàn đơn nợ bất cứ lúc nào -> cascade xoá luôn lịch sử trả nợ
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "DELETE", "/api/work/job/"+strconvItoa64(debtJobID), nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 delete debt job, got %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work?date="+today, nil))
	_ = json.Unmarshal(w.Body.Bytes(), &workResp)
	if len(workResp.DebtGroups) != 0 || len(workResp.UnpaidGroups) != 0 {
		t.Fatalf("expected empty debt/unpaid groups after job deletion, got debt=%+v unpaid=%+v", workResp.DebtGroups, workResp.UnpaidGroups)
	}
}

func TestSyncStateAndMedDoses(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	today := srv.today()

	var s0 struct {
		OK        bool   `json:"ok"`
		HealthRev int64  `json:"health_rev"`
		WorkRev   int64  `json:"work_rev"`
		DBID      string `json:"db_id"`
		Today     string `json:"today"`
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/sync/state", nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 GET /api/sync/state, got %d: %s", w.Code, w.Body.String())
	}
	_ = json.Unmarshal(w.Body.Bytes(), &s0)
	if !s0.OK || s0.HealthRev <= 0 || s0.WorkRev <= 0 || s0.DBID == "" || s0.Today != today {
		t.Fatalf("unexpected initial sync state: %+v", s0)
	}

	// Cập nhật slot liều thuốc từ máy 1 -> máy 2 đọc qua /api/med & /api/today thấy đúng slot đã uống
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "PUT", "/api/med", map[string]any{
		"date":  today,
		"count": 3,
		"doses": []bool{false, true, false},
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 PUT /api/med, got %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/sync/state", nil))
	var s1 struct {
		HealthRev int64 `json:"health_rev"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &s1)
	if s1.HealthRev <= s0.HealthRev {
		t.Fatalf("expected health_rev to increment after PUT /api/med (%d -> %d)", s0.HealthRev, s1.HealthRev)
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/today", nil))
	var todayResp struct {
		HealthRev int64 `json:"health_rev"`
		Med       struct {
			Count int    `json:"taken_count"`
			Doses []bool `json:"doses"`
		} `json:"med"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &todayResp)
	if todayResp.Med.Count != 1 || len(todayResp.Med.Doses) != 3 || todayResp.Med.Doses[0] || !todayResp.Med.Doses[1] || todayResp.Med.Doses[2] {
		t.Fatalf("expected med count=1 doses=[false true false], got %+v", todayResp.Med)
	}

	// Replay /api/water với cùng cid chỉ ghi nhận 1 lần (chống nhân đôi khi đồng bộ lại hàng đợi)
	for i := 0; i < 2; i++ {
		w = httptest.NewRecorder()
		h.ServeHTTP(w, authedReq(srv, "POST", "/api/water", map[string]any{
			"date": today,
			"ml":   300,
			"cid":  "water_retry_cid_1",
		}))
		if w.Code != 200 {
			t.Fatalf("expected 200 POST /api/water attempt %d, got %d: %s", i+1, w.Code, w.Body.String())
		}
	}
	var waterResp struct {
		Total int `json:"total"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &waterResp)
	if waterResp.Total != 300 {
		t.Fatalf("expected idempotent water total=300, got %d", waterResp.Total)
	}
}

func TestWorkDeleteTombstonesPreventResurrection(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	today := srv.today()

	// 1. Máy 1 tạo 1 công việc và 1 khoản mượn với client uid ổn định
	w := httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/job", map[string]any{
		"uid":      "phone1_job_1",
		"date":     today,
		"customer": "Khach A",
		"channel":  "FB",
		"service":  "Makeup",
		"price":    500000,
		"status":   "CTT",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 POST /api/work/job, got %d: %s", w.Code, w.Body.String())
	}
	var jobCreateResp struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &jobCreateResp)

	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/ledger", map[string]any{
		"uid":      "phone1_ldg_1",
		"date":     today,
		"category": "borrow",
		"amount":   300000,
		"note":     "Chi Lan",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 POST /api/work/ledger, got %d: %s", w.Code, w.Body.String())
	}
	var ldgCreateResp struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &ldgCreateResp)

	// 2. Máy 2 từng tải snapshot vault trước khi bị xoá
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work/vault", nil))
	var staleVault struct {
		WorkRev int64        `json:"work_rev"`
		Jobs    []workJob    `json:"jobs"`
		Ledger  []workLedger `json:"ledger"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &staleVault)
	if len(staleVault.Jobs) != 1 || len(staleVault.Ledger) != 1 {
		t.Fatalf("expected 1 job and 1 ledger in initial vault, got jobs=%d ledger=%d", len(staleVault.Jobs), len(staleVault.Ledger))
	}

	// 3. Máy 1 xoá cả 2 bản ghi -> server lưu tombstone & tăng work_rev
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "DELETE", "/api/work/job/"+strconvItoa64(jobCreateResp.ID), nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 delete job, got %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "DELETE", "/api/work/ledger/"+strconvItoa64(ldgCreateResp.ID), nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 delete ledger, got %d: %s", w.Code, w.Body.String())
	}

	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/sync/state", nil))
	var stAfterDel struct {
		WorkRev int64 `json:"work_rev"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &stAfterDel)
	if stAfterDel.WorkRev <= staleVault.WorkRev {
		t.Fatalf("expected work_rev bump after deletes (%d -> %d)", staleVault.WorkRev, stAfterDel.WorkRev)
	}

	// 4. Máy 2 online lại và gửi merge vault CŨ -> tombstone ngăn hồi sinh bản ghi đã xoá
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/vault", map[string]any{
		"mode":   "merge",
		"jobs":   staleVault.Jobs,
		"ledger": staleVault.Ledger,
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 POST /api/work/vault merge, got %d: %s", w.Code, w.Body.String())
	}
	var mergedVault struct {
		Jobs       []workJob       `json:"jobs"`
		Ledger     []workLedger    `json:"ledger"`
		Tombstones []workTombstone `json:"tombstones"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &mergedVault)
	if len(mergedVault.Jobs) != 0 || len(mergedVault.Ledger) != 0 {
		t.Fatalf("expected tombstones to prevent resurrection, got jobs=%+v ledger=%+v", mergedVault.Jobs, mergedVault.Ledger)
	}
	if len(mergedVault.Tombstones) < 2 {
		t.Fatalf("expected at least 2 tombstones returned, got %+v", mergedVault.Tombstones)
	}

	// 5. Tạo việc mới trên server rồi xoá từ phía client thông qua tombstone merge
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/job", map[string]any{
		"uid":      "phone1_job_2",
		"date":     today,
		"customer": "Khach B",
		"channel":  "ZL",
		"service":  "Toc",
		"price":    200000,
		"status":   "TT",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 POST /api/work/job #2, got %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/vault", map[string]any{
		"mode": "merge",
		"tombstones": []workTombstone{
			{UID: "phone1_job_2", Kind: "job", DeletedAt: srv.now().Unix() + 10},
		},
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 tombstone delete via vault merge, got %d: %s", w.Code, w.Body.String())
	}
	_ = json.Unmarshal(w.Body.Bytes(), &mergedVault)
	if len(mergedVault.Jobs) != 0 {
		t.Fatalf("expected client tombstone to delete phone1_job_2, got %+v", mergedVault.Jobs)
	}
}

func TestWorkIdempotentUIDAndLastWriteWins(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	today := srv.today()

	// 1. Gửi lại cùng uid 2 lần không tạo bản ghi trùng
	var id1, id2 int64
	for i := 0; i < 2; i++ {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/job", map[string]any{
			"uid":      "retry_job_1",
			"date":     today,
			"customer": "Khach Idem",
			"channel":  "FB",
			"service":  "Nail",
			"price":    400000,
			"status":   "CTT",
		}))
		if w.Code != 200 {
			t.Fatalf("expected 200 POST /api/work/job try %d, got %d: %s", i+1, w.Code, w.Body.String())
		}
		var resp struct {
			ID int64 `json:"id"`
		}
		_ = json.Unmarshal(w.Body.Bytes(), &resp)
		if i == 0 {
			id1 = resp.ID
		} else {
			id2 = resp.ID
		}
	}
	if id1 == 0 || id1 != id2 {
		t.Fatalf("expected idempotent uid job ID (%d == %d)", id1, id2)
	}

	// 2. Cập nhật bằng ?uid= (hữu ích cho hàng đợi offline tạo mới rồi sửa trước khi sync xong)
	w := httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "PUT", "/api/work/job/0?uid=retry_job_1", map[string]any{
		"service":    "Nail Gel",
		"price":      550000,
		"updated_at": srv.now().Unix() + 100,
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 PUT /api/work/job/0?uid=retry_job_1, got %d: %s", w.Code, w.Body.String())
	}

	// 3. Vault cũ (updated_at nhỏ hơn) merge lên không ghi đè bản mới hơn
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/vault", map[string]any{
		"mode": "merge",
		"jobs": []workJob{{
			UID:       "retry_job_1",
			Date:      today,
			Customer:  "Khach Idem",
			Channel:   "FB",
			Service:   "Nail Cu",
			Price:     300000,
			Status:    "CTT",
			Ts:        1000,
			UpdatedAt: 1000,
		}},
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 POST /api/work/vault stale merge, got %d: %s", w.Code, w.Body.String())
	}
	var merged struct {
		Jobs []workJob `json:"jobs"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &merged)
	if len(merged.Jobs) != 1 || merged.Jobs[0].Service != "Nail Gel" || merged.Jobs[0].Price != 550000 {
		t.Fatalf("expected newer edit Nail Gel/550000 preserved, got %+v", merged.Jobs)
	}
}

func TestBorrowMoreHistoryAndVaultSync(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	today := srv.today()
	nextDay := addDays(today, 1)

	// 1. Tạo khoản Mượn 1.050.000đ ("quan dep trai")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/ledger", map[string]any{
		"date":     today,
		"category": "borrow",
		"amount":   1050000,
		"note":     "quan dep trai",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 creating borrow, got %d: %s", w.Code, w.Body.String())
	}
	var createResp struct {
		ID  int64  `json:"id"`
		UID string `json:"uid"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &createResp)
	if createResp.ID <= 0 {
		t.Fatalf("expected valid ledger id, got %+v", createResp)
	}

	// 2. Vay thêm 120 (tự nhân 1000 = 120.000đ) -> tổng 1.170.000đ
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/ledger/"+strconvItoa64(createResp.ID)+"/borrow-more", map[string]any{
		"uid":    "add_uid_1",
		"date":   today,
		"amount": 120,
		"note":   "Vay thêm tiền ăn",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 borrow-more 1, got %d: %s", w.Code, w.Body.String())
	}
	var add1Resp struct {
		AdditionID      int64 `json:"addition_id"`
		BaseAmount      int   `json:"base_amount"`
		AddedAmount     int   `json:"added_amount"`
		TotalAmount     int   `json:"total_amount"`
		RemainingAmount int   `json:"remaining_amount"`
		Settled         bool  `json:"settled"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &add1Resp)
	if add1Resp.BaseAmount != 1050000 || add1Resp.AddedAmount != 120000 || add1Resp.TotalAmount != 1170000 || add1Resp.RemainingAmount != 1170000 || add1Resp.Settled {
		t.Fatalf("unexpected borrow-more 1 totals: %+v", add1Resp)
	}

	// Idempotent retry với cùng uid
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/ledger/"+strconvItoa64(createResp.ID)+"/borrow-more", map[string]any{
		"uid":    "add_uid_1",
		"date":   today,
		"amount": 120,
		"note":   "Vay thêm tiền ăn",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 idempotent borrow-more, got %d", w.Code)
	}
	var addRetryResp struct {
		AdditionID  int64 `json:"addition_id"`
		AddedAmount int   `json:"added_amount"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &addRetryResp)
	if addRetryResp.AdditionID != add1Resp.AdditionID || addRetryResp.AddedAmount != 120000 {
		t.Fatalf("expected idempotent retry, got %+v", addRetryResp)
	}

	// 3. Trả 500k rồi 670k -> Đã trả xong
	for _, amt := range []int{500000, 670000} {
		w = httptest.NewRecorder()
		h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/ledger/"+strconvItoa64(createResp.ID)+"/repay", map[string]any{
			"date":   today,
			"amount": amt,
		}))
		if w.Code != 200 {
			t.Fatalf("expected 200 repay %d, got %d: %s", amt, w.Code, w.Body.String())
		}
	}
	var repaySettled struct {
		RemainingAmount int  `json:"remaining_amount"`
		Settled         bool `json:"settled"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &repaySettled)
	if !repaySettled.Settled || repaySettled.RemainingAmount != 0 {
		t.Fatalf("expected settled after paying 1.170.000đ, got %+v", repaySettled)
	}

	// 4. Vay thêm 200k sau khi đã trả xong -> mở lại nợ còn 200.000đ, tổng vay 1.370.000đ
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/ledger/"+strconvItoa64(createResp.ID)+"/borrow-more", map[string]any{
		"date":   nextDay,
		"amount": 200000,
		"note":   "Vay thêm đợt 2",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 borrow-more 2, got %d: %s", w.Code, w.Body.String())
	}
	var add2Resp struct {
		AdditionID      int64 `json:"addition_id"`
		AddedAmount     int   `json:"added_amount"`
		TotalAmount     int   `json:"total_amount"`
		PaidAmount      int   `json:"paid_amount"`
		RemainingAmount int   `json:"remaining_amount"`
		Settled         bool  `json:"settled"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &add2Resp)
	if add2Resp.Settled || add2Resp.AddedAmount != 320000 || add2Resp.TotalAmount != 1370000 || add2Resp.PaidAmount != 1170000 || add2Resp.RemainingAmount != 200000 {
		t.Fatalf("unexpected borrow-more 2 totals: %+v", add2Resp)
	}

	// 5. GET /api/work?date=today phản ánh đúng additions & remaining_amount
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work?date="+today, nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 GET /api/work, got %d", w.Code)
	}
	var workResp struct {
		Ledger     []workLedger `json:"ledger"`
		DaySummary workSummary  `json:"day_summary"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &workResp)
	if len(workResp.Ledger) != 1 || len(workResp.Ledger[0].Additions) != 2 || workResp.Ledger[0].AddedAmount != 320000 || workResp.Ledger[0].RemainingAmount != 200000 {
		t.Fatalf("unexpected GET /api/work ledger state: %+v", workResp.Ledger)
	}
	if workResp.DaySummary.BorrowAmount != 200000 {
		t.Fatalf("expected day_summary.borrow_amount 200000, got %+v", workResp.DaySummary)
	}

	// 6. Kiểm tra đồng bộ Vault & Backup/Restore sang server mới
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work/vault", nil))
	var vault struct {
		Jobs       []workJob       `json:"jobs"`
		Ledger     []workLedger    `json:"ledger"`
		Tombstones []workTombstone `json:"tombstones"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &vault)

	freshSrv := newTestServer(t)
	freshH := freshSrv.Handler()
	w = httptest.NewRecorder()
	freshH.ServeHTTP(w, authedReq(freshSrv, "POST", "/api/work/vault", map[string]any{
		"mode":   "merge",
		"jobs":   vault.Jobs,
		"ledger": vault.Ledger,
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 vault merge, got %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	freshH.ServeHTTP(w, authedReq(freshSrv, "GET", "/api/work?date="+today, nil))
	_ = json.Unmarshal(w.Body.Bytes(), &workResp)
	if len(workResp.Ledger) != 1 || len(workResp.Ledger[0].Additions) != 2 || workResp.Ledger[0].RemainingAmount != 200000 {
		t.Fatalf("expected additions preserved after vault merge, got %+v", workResp.Ledger)
	}

	// Backup & Restore
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/backup", nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 GET /api/backup, got %d", w.Code)
	}
	backupRaw := w.Body.Bytes()
	restoreSrv := newTestServer(t)
	restoreH := restoreSrv.Handler()
	reqRestore := httptest.NewRequest("POST", "/api/restore", bytes.NewReader(backupRaw))
	reqRestore.Header.Set("Content-Type", "application/json")
	reqRestore.AddCookie(&http.Cookie{Name: "qh", Value: restoreSrv.sessionToken()})
	w = httptest.NewRecorder()
	restoreH.ServeHTTP(w, reqRestore)
	if w.Code != 200 {
		t.Fatalf("expected 200 POST /api/restore, got %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	restoreH.ServeHTTP(w, authedReq(restoreSrv, "GET", "/api/work?date="+today, nil))
	_ = json.Unmarshal(w.Body.Bytes(), &workResp)
	if len(workResp.Ledger) != 1 || len(workResp.Ledger[0].Additions) != 2 || workResp.Ledger[0].RemainingAmount != 200000 {
		t.Fatalf("expected additions preserved after backup/restore, got %+v", workResp.Ledger)
	}

	// 7. Xoá lần vay thêm 2 trên server gốc -> remaining về 0, tombstone chặn hồi sinh khi vault merge
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "DELETE", "/api/work/addition/"+strconvItoa64(add2Resp.AdditionID), nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 delete addition, got %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work/vault", nil))
	var afterDelVault struct {
		Jobs       []workJob       `json:"jobs"`
		Ledger     []workLedger    `json:"ledger"`
		Tombstones []workTombstone `json:"tombstones"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &afterDelVault)
	if len(afterDelVault.Ledger) != 1 || len(afterDelVault.Ledger[0].Additions) != 1 || afterDelVault.Ledger[0].RemainingAmount != 0 {
		t.Fatalf("expected 1 addition and 0 remaining after delete, got %+v", afterDelVault.Ledger)
	}

	// Merge lại với vault cũ (vẫn chứa 2 additions) + tombstones mới -> không hồi sinh addition đã xoá
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/vault", map[string]any{
		"mode":       "merge",
		"jobs":       vault.Jobs,
		"ledger":     vault.Ledger,
		"tombstones": afterDelVault.Tombstones,
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 vault merge with addition tombstone, got %d", w.Code)
	}
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work?date="+today, nil))
	_ = json.Unmarshal(w.Body.Bytes(), &workResp)
	if len(workResp.Ledger[0].Additions) != 1 || workResp.Ledger[0].RemainingAmount != 0 {
		t.Fatalf("expected tombstone to prevent deleted addition resurrection, got %+v", workResp.Ledger[0])
	}

	// 8. Validation: không cho vay thêm vào khoản chi tiêu (expense) & chặn tài khoản chỉ xem (dev)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/ledger", map[string]any{
		"date":     today,
		"category": "expense",
		"amount":   50000,
		"note":     "Chi vặt",
	}))
	var expResp struct {
		ID int64 `json:"id"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &expResp)
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/ledger/"+strconvItoa64(expResp.ID)+"/borrow-more", map[string]any{
		"date":   today,
		"amount": 10000,
	}))
	if w.Code != 400 {
		t.Fatalf("expected 400 borrow-more on expense, got %d: %s", w.Code, w.Body.String())
	}

	devReq := httptest.NewRequest("POST", "/api/work/ledger/"+strconvItoa64(createResp.ID)+"/borrow-more", strings.NewReader(`{"amount":50000}`))
	devReq.Header.Set("Content-Type", "application/json")
	devReq.AddCookie(&http.Cookie{Name: "qh", Value: srv.sessionTokenFor("dev")})
	w = httptest.NewRecorder()
	h.ServeHTTP(w, devReq)
	if w.Code != 403 {
		t.Fatalf("expected 403 borrow-more for dev read-only user, got %d: %s", w.Code, w.Body.String())
	}
}

func TestConsolidateDuplicateBorrows(t *testing.T) {
	srv := newTestServer(t)
	h := srv.Handler()
	today := srv.today()
	d1 := "2026-11-21"
	d2 := "2026-11-24"

	// 1. Chèn trực tiếp 2 khoản vay trùng tên ("quan dep trai" & " Quan  Dep Trai ") kèm các lần trả trên DB
	res1, err := srv.db.Exec(
		`INSERT INTO work_ledger(uid, date, category, amount, note, ts, updated_at) VALUES(?,?,?,?,?,?,?)`,
		"ldg_dup_1", d1, "borrow", 1050000, "quan dep trai", 1700000100, 1700000100,
	)
	if err != nil {
		t.Fatalf("insert dup 1: %v", err)
	}
	id1, _ := res1.LastInsertId()
	if _, err := srv.db.Exec(
		`INSERT INTO work_ledger_repayments(uid, ledger_id, date, amount, note, ts) VALUES(?,?,?,?,?,?)`,
		"lrep_dup_1", id1, d1, 200000, "Trả lần 1", 1700000200,
	); err != nil {
		t.Fatalf("insert repay 1: %v", err)
	}

	res2, err := srv.db.Exec(
		`INSERT INTO work_ledger(uid, date, category, amount, note, ts, updated_at) VALUES(?,?,?,?,?,?,?)`,
		"ldg_dup_2", d2, "borrow", 120000, " Quan  Dep Trai ", 1700000300, 1700000300,
	)
	if err != nil {
		t.Fatalf("insert dup 2: %v", err)
	}
	id2, _ := res2.LastInsertId()
	if _, err := srv.db.Exec(
		`INSERT INTO work_ledger_repayments(uid, ledger_id, date, amount, note, ts) VALUES(?,?,?,?,?,?)`,
		"lrep_dup_2", id2, d2, 50000, "Trả lần 2", 1700000400,
	); err != nil {
		t.Fatalf("insert repay 2: %v", err)
	}

	if err := consolidateDuplicateBorrowsDB(srv.db); err != nil {
		t.Fatalf("consolidateDuplicateBorrowsDB: %v", err)
	}

	// Kiểm tra chỉ còn 1 khoản với 1 addition (120k), 2 repayments (250k), remaining = 920k và có tombstone
	w := httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "GET", "/api/work/vault", nil))
	if w.Code != 200 {
		t.Fatalf("expected 200 GET /api/work/vault, got %d", w.Code)
	}
	var vault1 struct {
		Ledger     []workLedger    `json:"ledger"`
		Tombstones []workTombstone `json:"tombstones"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &vault1)
	if len(vault1.Ledger) != 1 {
		t.Fatalf("expected 1 consolidated borrow row, got %+v", vault1.Ledger)
	}
	got := vault1.Ledger[0]
	if got.Amount != 1050000 || got.AddedAmount != 120000 || len(got.Additions) != 1 || got.PaidAmount != 250000 || got.RemainingAmount != 920000 || len(got.Repayments) != 2 {
		t.Fatalf("unexpected consolidated borrow row: %+v", got)
	}
	foundTombstone := false
	for _, tb := range vault1.Tombstones {
		if tb.Kind == "ledger" && tb.UID == "ldg_dup_2" {
			foundTombstone = true
		}
	}
	if !foundTombstone {
		t.Fatalf("expected tombstone for merged-away ldg_dup_2, got %+v", vault1.Tombstones)
	}

	// 2. POST /api/work/ledger tạo thêm khoản mượn trùng tên -> tự gộp thành addition
	w = httptest.NewRecorder()
	h.ServeHTTP(w, authedReq(srv, "POST", "/api/work/ledger", map[string]any{
		"date":     today,
		"category": "borrow",
		"amount":   80000,
		"note":     "quan dep trai",
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 POST /api/work/ledger merged, got %d: %s", w.Code, w.Body.String())
	}
	var postResp struct {
		ID     int64 `json:"id"`
		Merged bool  `json:"merged"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &postResp)
	if !postResp.Merged || postResp.ID != got.ID {
		t.Fatalf("expected merged=true into id %d, got %+v", got.ID, postResp)
	}

	// 3. POST /api/work/vault (mode: merge) chứa 2 khoản trùng tên chưa gộp -> trả về 1 khoản đã gộp
	freshSrv := newTestServer(t)
	freshH := freshSrv.Handler()
	w = httptest.NewRecorder()
	freshH.ServeHTTP(w, authedReq(freshSrv, "POST", "/api/work/vault", map[string]any{
		"mode": "merge",
		"jobs": []workJob{},
		"ledger": []workLedger{
			{UID: "v_1", Date: d1, Category: "borrow", Amount: 1050000, Note: "quan dep trai", Ts: 1700000100},
			{UID: "v_2", Date: d2, Category: "borrow", Amount: 120000, Note: "quan dep trai", Ts: 1700000300},
		},
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 POST /api/work/vault merge, got %d: %s", w.Code, w.Body.String())
	}
	var vaultMergeResp struct {
		Ledger     []workLedger    `json:"ledger"`
		Tombstones []workTombstone `json:"tombstones"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &vaultMergeResp)
	if len(vaultMergeResp.Ledger) != 1 || vaultMergeResp.Ledger[0].Amount != 1050000 || vaultMergeResp.Ledger[0].AddedAmount != 120000 || len(vaultMergeResp.Ledger[0].Additions) != 1 {
		t.Fatalf("expected 1 consolidated row from vault merge, got %+v", vaultMergeResp.Ledger)
	}

	// 4. POST /api/restore chứa 2 khoản trùng tên -> tự gộp sạch
	restoreSrv := newTestServer(t)
	restoreH := restoreSrv.Handler()
	w = httptest.NewRecorder()
	restoreH.ServeHTTP(w, authedReq(restoreSrv, "POST", "/api/restore", map[string]any{
		"version": 1,
		"work_ledger": []backupWorkLedger{
			{UID: "r_1", Date: d1, Category: "borrow", Amount: 1050000, Note: "quan dep trai", Ts: 1700000100},
			{UID: "r_2", Date: d2, Category: "borrow", Amount: 120000, Note: "QUAN DEP TRAI", Ts: 1700000300},
		},
	}))
	if w.Code != 200 {
		t.Fatalf("expected 200 POST /api/restore, got %d: %s", w.Code, w.Body.String())
	}
	w = httptest.NewRecorder()
	restoreH.ServeHTTP(w, authedReq(restoreSrv, "GET", "/api/work/vault", nil))
	var restoredVault struct {
		Ledger []workLedger `json:"ledger"`
	}
	_ = json.Unmarshal(w.Body.Bytes(), &restoredVault)
	if len(restoredVault.Ledger) != 1 || restoredVault.Ledger[0].Amount != 1050000 || restoredVault.Ledger[0].AddedAmount != 120000 {
		t.Fatalf("expected 1 consolidated row after restore, got %+v", restoredVault.Ledger)
	}
}

func strconvItoa64(v int64) string {
	return strings.TrimSpace(jsonNumber(v))
}

func jsonNumber(v int64) string {
	b, _ := json.Marshal(v)
	return string(b)
}


