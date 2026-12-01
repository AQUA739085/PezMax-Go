package kadmin

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/GoAdminGroup/go-admin/plugins/admin/models"
	"github.com/gin-gonic/gin"
)

// seedAuditFile 覆盖审核队列/操作需要的 ptmj_file 行字段。
func seedAuditFile(db *fakeDatumDB, fileID, userID int64, name string, status, fileType int64, createBy string) {
	db.files = append(db.files, map[string]interface{}{
		"file_id": fileID, "user_id": userID, "file_name": name,
		"file_url": "http://files.example.com/ptmj/" + name, "file_size": int64(1024),
		"file_format": "pdf", "file_year": int64(2024), "file_type": fileType,
		"file_school": "QLU", "file_subject": "高数", "reviewer": "", "file_status": status,
		"del_flag": int64(0), "create_by": createBy,
		"create_time": "2026-11-01 10:00:00", "remark": "",
	})
}

// seedAuditReport 直接种一条举报单（绕过 HTTP），返回 reportID。
func seedAuditReport(db *fakeDatumDB, fileID, reporterID int64, reason, result string) int64 {
	db.nextDownloadID++
	reportID := db.nextDownloadID
	db.reports = append(db.reports, map[string]interface{}{
		"report_id": reportID, "file_id": fileID, "user_id": reporterID,
		"reason": reason, "result": result, "remark": "",
		"create_time": "2026-11-02 10:00:00", "update_time": "2026-11-02 10:00:00",
	})
	return reportID
}

// newExamAuditEngine 只挂审核 handler，注入管理端用户身份，避免 requireAuth
// 依赖真实 Redis；鉴权与权限中间件另由专测覆盖。
func newExamAuditEngine(t *testing.T, store *Store, adminID int64) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	engine := gin.New()
	group := engine.Group("/exam-file-audit", func(c *gin.Context) {
		c.Set("vben_user_id", adminID)
		c.Next()
	})
	group.GET("/pending", store.examFileAuditPending)
	group.GET("/reported", store.examFileAuditReported)
	group.POST("/approve", store.examFileAuditApprove)
	group.POST("/approve-user", store.examFileAuditApproveUser)
	group.POST("/reject", store.examFileAuditReject)
	group.POST("/audit", store.examFileAuditReview)
	return engine
}

func examAuditData(t *testing.T, recorder *httptest.ResponseRecorder) map[string]interface{} {
	t.Helper()
	if recorder.Code != http.StatusOK {
		t.Fatalf("status = %d body %s", recorder.Code, recorder.Body.String())
	}
	data, ok := datumBody(t, recorder)["data"].(map[string]interface{})
	if !ok {
		t.Fatalf("missing data: %s", recorder.Body.String())
	}
	return data
}

func examAuditItems(t *testing.T, data map[string]interface{}) []interface{} {
	t.Helper()
	items, ok := data["items"].([]interface{})
	if !ok {
		t.Fatalf("missing items: %v", data)
	}
	return items
}

func TestExamFileAuditPendingQueue(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	aliceID := db.seedUserID("alice")
	seedAuditFile(db, 2001, aliceID, "待审A.pdf", 0, 1, "alice")
	seedAuditFile(db, 2002, aliceID, "待审B.pdf", 0, 4, "alice")
	seedAuditFile(db, 2003, aliceID, "已通过.pdf", 1, 1, "alice")
	seedAuditFile(db, 2004, aliceID, "已删除.pdf", 0, 1, "alice")
	db.files[3]["del_flag"] = int64(1)
	engine := newExamAuditEngine(t, store, 1)

	data := examAuditData(t, datumJSON(t, engine, http.MethodGet, "/exam-file-audit/pending?page=1&pageSize=10", "", nil))
	if total := toDatumInt64(data["total"]); total != 2 {
		t.Fatalf("pending total = %d, want 2 (approved/deleted must be excluded)", total)
	}
	items := examAuditItems(t, data)
	if len(items) != 2 {
		t.Fatalf("pending items = %d, want 2", len(items))
	}

	data = examAuditData(t, datumJSON(t, engine, http.MethodGet, "/exam-file-audit/pending?fileName="+"待审B", "", nil))
	if total := toDatumInt64(data["total"]); total != 1 {
		t.Fatalf("fileName filter total = %d, want 1", total)
	}
	if item := examAuditItems(t, data)[0].(map[string]interface{}); toDatumInt64(item["fileId"]) != 2002 {
		t.Fatalf("fileName filter item = %v", item)
	}

	data = examAuditData(t, datumJSON(t, engine, http.MethodGet, "/exam-file-audit/pending?fileType=1", "", nil))
	if total := toDatumInt64(data["total"]); total != 1 {
		t.Fatalf("fileType filter total = %d, want 1", total)
	}

	data = examAuditData(t, datumJSON(t, engine, http.MethodGet, "/exam-file-audit/pending?user=alice", "", nil))
	if total := toDatumInt64(data["total"]); total != 2 {
		t.Fatalf("user filter total = %d, want 2", total)
	}

	data = examAuditData(t, datumJSON(t, engine, http.MethodGet, "/exam-file-audit/pending?page=2&pageSize=1", "", nil))
	items = examAuditItems(t, data)
	if len(items) != 1 || toDatumInt64(items[0].(map[string]interface{})["fileId"]) != 2001 {
		t.Fatalf("pagination items = %v, want [2001]", items)
	}
}

func TestExamFileAuditReportedQueue(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	seedDatumUser(t, db, "bob", "secret5", "1", false)
	aliceID, bobID := db.seedUserID("alice"), db.seedUserID("bob")
	seedAuditFile(db, 3001, aliceID, "被举报.pdf", 3, 1, "alice")
	reportID := seedAuditReport(db, 3001, bobID, "内容违规", "0")
	seedAuditFile(db, 3002, aliceID, "无举报.pdf", 3, 1, "alice")
	seedAuditFile(db, 3003, aliceID, "已结案.pdf", 3, 1, "alice")
	seedAuditReport(db, 3003, bobID, "已处理", "1")
	seedAuditFile(db, 3004, aliceID, "已上架.pdf", 1, 1, "alice")
	seedAuditReport(db, 3004, bobID, "待处理", "0")
	engine := newExamAuditEngine(t, store, 1)

	data := examAuditData(t, datumJSON(t, engine, http.MethodGet, "/exam-file-audit/reported?page=1&pageSize=10", "", nil))
	if total := toDatumInt64(data["total"]); total != 1 {
		t.Fatalf("reported total = %d, want 1 (only status=3 with pending report)", total)
	}
	item := examAuditItems(t, data)[0].(map[string]interface{})
	if toDatumInt64(item["fileId"]) != 3001 || toDatumInt64(item["reportId"]) != reportID {
		t.Fatalf("reported item = %v", item)
	}
	if toDatumString(item["reportReason"]) != "内容违规" || toDatumString(item["reporterName"]) != "bob" {
		t.Fatalf("reported item report fields = %v", item)
	}
	if toDatumInt64(item["fileStatus"]) != 3 {
		t.Fatalf("reported item status = %v", item["fileStatus"])
	}
}

func TestExamFileAuditApproveBatchAndApproveUser(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	seedDatumUser(t, db, "bob", "secret5", "1", false)
	aliceID, bobID := db.seedUserID("alice"), db.seedUserID("bob")
	seedAuditFile(db, 4001, aliceID, "待审1.pdf", 0, 1, "alice")
	seedAuditFile(db, 4002, aliceID, "待审2.pdf", 0, 1, "alice")
	seedAuditFile(db, 4003, aliceID, "已通过.pdf", 1, 1, "alice")
	seedAuditFile(db, 4004, aliceID, "已删除.pdf", 0, 1, "alice")
	db.files[3]["del_flag"] = int64(1)
	engine := newExamAuditEngine(t, store, 1)

	data := examAuditData(t, datumJSON(t, engine, http.MethodPost, "/exam-file-audit/approve", "", map[string]interface{}{
		"fileIds": []int64{4001, 4002, 4003, 4004, 9999},
	}))
	if approved := toDatumInt64(data["approved"]); approved != 2 {
		t.Fatalf("approved = %d, want 2 (only pending ids transition)", approved)
	}
	for _, index := range []int{0, 1} {
		if toDatumInt64(db.files[index]["file_status"]) != 1 || toDatumString(db.files[index]["reviewer"]) != "admin:1" {
			t.Fatalf("file %d after approve = %v", index, db.files[index])
		}
	}
	if toDatumInt64(db.files[3]["file_status"]) != 0 {
		t.Fatal("soft-deleted file must not be approved")
	}

	// 按用户一键通过：只处理该用户的 status=0。
	seedAuditFile(db, 4101, bobID, "bob待审1.pdf", 0, 1, "bob")
	seedAuditFile(db, 4102, bobID, "bob待审2.pdf", 0, 1, "bob")
	seedAuditFile(db, 4103, bobID, "bob已通过.pdf", 1, 1, "bob")
	data = examAuditData(t, datumJSON(t, engine, http.MethodPost, "/exam-file-audit/approve-user", "", map[string]interface{}{
		"userId": bobID,
	}))
	if approved := toDatumInt64(data["approved"]); approved != 2 {
		t.Fatalf("approve-user approved = %d, want 2", approved)
	}
	if toDatumInt64(db.files[5]["file_status"]) != 1 || toDatumInt64(db.files[6]["file_status"]) != 1 {
		t.Fatalf("bob pending files not approved: %v %v", db.files[5], db.files[6])
	}
}

func TestExamFileAuditRejectAndReview(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	seedDatumUser(t, db, "bob", "secret5", "1", false)
	aliceID, bobID := db.seedUserID("alice"), db.seedUserID("bob")
	engine := newExamAuditEngine(t, store, 2)

	// 驳回：0→2 + type-4 通知（内容为原因）。
	seedAuditFile(db, 6001, aliceID, "待审.pdf", 0, 1, "alice")
	data := examAuditData(t, datumJSON(t, engine, http.MethodPost, "/exam-file-audit/reject", "", map[string]interface{}{
		"fileId": 6001, "reason": "清晰度不足",
	}))
	if toDatumString(data["decision"]) != "reject" {
		t.Fatalf("reject data = %v", data)
	}
	if toDatumInt64(db.files[0]["file_status"]) != 2 {
		t.Fatalf("rejected file status = %v", db.files[0]["file_status"])
	}
	if len(db.notifications) != 1 {
		t.Fatalf("reject notifications = %d, want 1", len(db.notifications))
	}
	if note := db.notifications[0]; toDatumString(note["notify_type"]) != "4" ||
		toDatumString(note["content"]) != "清晰度不足" || toDatumInt64(note["upload_user_id"]) != aliceID {
		t.Fatalf("reject notification = %v", note)
	}

	// 复审-属实：3→2，举报置 1，通知上传者。
	seedAuditFile(db, 6002, aliceID, "被举报属实.pdf", 3, 1, "alice")
	rejectReportID := seedAuditReport(db, 6002, bobID, "确实违规", "0")
	db.notifications = nil
	data = examAuditData(t, datumJSON(t, engine, http.MethodPost, "/exam-file-audit/audit", "", map[string]interface{}{
		"fileId": 6002, "decision": "reject", "reason": "举报属实",
	}))
	if toDatumString(data["decision"]) != "reject" {
		t.Fatalf("review reject data = %v", data)
	}
	if toDatumInt64(db.files[1]["file_status"]) != 2 {
		t.Fatalf("review reject file status = %v", db.files[1]["file_status"])
	}
	if report := auditReportByID(t, db, rejectReportID); toDatumString(report["result"]) != "1" {
		t.Fatalf("review reject report = %v", report)
	}
	if len(db.notifications) != 1 || toDatumString(db.notifications[0]["notify_type"]) != "4" {
		t.Fatalf("review reject notifications = %v", db.notifications)
	}

	// 复审-不属实：3→1，举报置 2，无通知。
	seedAuditFile(db, 6003, aliceID, "被举报不实.pdf", 3, 1, "alice")
	approveReportID := seedAuditReport(db, 6003, bobID, "误报", "0")
	db.notifications = nil
	data = examAuditData(t, datumJSON(t, engine, http.MethodPost, "/exam-file-audit/audit", "", map[string]interface{}{
		"fileId": 6003, "decision": "approve", "reason": "举报不实",
	}))
	if toDatumString(data["decision"]) != "approve" {
		t.Fatalf("review approve data = %v", data)
	}
	if toDatumInt64(db.files[2]["file_status"]) != 1 {
		t.Fatalf("review approve file status = %v", db.files[2]["file_status"])
	}
	if report := auditReportByID(t, db, approveReportID); toDatumString(report["result"]) != "2" {
		t.Fatalf("review approve report = %v", report)
	}
	if len(db.notifications) != 0 {
		t.Fatalf("review approve must not notify: %v", db.notifications)
	}
}

// TestDatumReportAuditNotGuiltyRestoresFile 锁定旧审核路径的回归：
// 举报提交已置 status=3，判「不属实」必须恢复上架，否则文件永久不可见。
func TestDatumReportAuditNotGuiltyRestoresFile(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	seedDatumUser(t, db, "bob", "secret5", "1", false)
	aliceID, bobID := db.seedUserID("alice"), db.seedUserID("bob")
	seedAuditFile(db, 9001, aliceID, "被举报.pdf", 3, 1, "alice")
	reportID := seedAuditReport(db, 9001, bobID, "误报", "0")

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.POST("/datum/report/audit/:reportId", store.datumReportAudit)
	recorder := datumJSON(t, engine, http.MethodPost, "/datum/report/audit/"+toDatumString(reportID), "", map[string]interface{}{
		"result": "2", "remark": "举报不实",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("audit status = %d body %s", recorder.Code, recorder.Body.String())
	}
	if toDatumInt64(db.files[0]["file_status"]) != 1 {
		t.Fatalf("not-guilty audit must restore file to 1, got %v", db.files[0]["file_status"])
	}
	if report := auditReportByID(t, db, reportID); toDatumString(report["result"]) != "2" {
		t.Fatalf("report result = %v, want 2", report)
	}
}

func seedAuditEbook(db *fakeDatumDB, ebookID, userID int64, name string, status, ebookType int64, createBy string) {
	db.ebooks = append(db.ebooks, map[string]interface{}{
		"ebook_id": ebookID, "user_id": userID, "ebook_name": name, "author": "作者",
		"publisher": "出版社", "cover_url": "", "ebook_url": "http://files.example.com/ptmj/books/" + name + ".epub",
		"ebook_size": int64(2048), "ebook_format": "epub", "ebook_subject": "编程", "ebook_type": ebookType,
		"reviewer": "", "ebook_status": status, "del_flag": int64(0), "create_by": createBy,
		"create_time": "2026-11-01 10:00:00", "remark": "",
	})
}

func seedEbookAuditReport(db *fakeDatumDB, ebookID, reporterID int64, reason, result string) int64 {
	db.nextEbookReportID++
	id := db.nextEbookReportID
	db.ebookReports = append(db.ebookReports, map[string]interface{}{
		"report_id": id, "ebook_id": ebookID, "user_id": reporterID,
		"reason": reason, "result": result, "remark": "",
		"create_time": "2026-11-02 10:00:00", "update_time": "2026-11-02 10:00:00",
	})
	return id
}

func ebookReportResult(db *fakeDatumDB, reportID int64) string {
	for _, report := range db.ebookReports {
		if toDatumInt64(report["report_id"]) == reportID {
			return toDatumString(report["result"])
		}
	}
	return ""
}

func TestExamEbookAuditQueues(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	seedDatumUser(t, db, "bob", "secret5", "1", false)
	aliceID, bobID := db.seedUserID("alice"), db.seedUserID("bob")
	seedAuditEbook(db, 7101, aliceID, "待审A", 0, 1, "alice")
	seedAuditEbook(db, 7102, aliceID, "待审B", 0, 2, "alice")
	seedAuditEbook(db, 7103, aliceID, "已上架", 1, 1, "alice")
	seedAuditEbook(db, 7104, aliceID, "被举报", 3, 1, "alice")
	reportID := seedEbookAuditReport(db, 7104, bobID, "侵权", "0")
	seedAuditEbook(db, 7105, aliceID, "已结案", 3, 1, "alice")
	seedEbookAuditReport(db, 7105, bobID, "已处理", "1")
	engine := newExamAuditEngine(t, store, 1)

	data := examAuditData(t, datumJSON(t, engine, http.MethodGet, "/exam-file-audit/pending?kind=ebook", "", nil))
	if total := toDatumInt64(data["total"]); total != 2 {
		t.Fatalf("ebook pending total = %d, want 2", total)
	}
	data = examAuditData(t, datumJSON(t, engine, http.MethodGet, "/exam-file-audit/pending?kind=ebook&fileName="+"待审B", "", nil))
	if total := toDatumInt64(data["total"]); total != 1 {
		t.Fatalf("ebook fileName filter total = %d, want 1", total)
	}

	data = examAuditData(t, datumJSON(t, engine, http.MethodGet, "/exam-file-audit/reported?kind=ebook", "", nil))
	if total := toDatumInt64(data["total"]); total != 1 {
		t.Fatalf("ebook reported total = %d, want 1", total)
	}
	item := examAuditItems(t, data)[0].(map[string]interface{})
	if toDatumInt64(item["fileId"]) != 7104 || toDatumInt64(item["reportId"]) != reportID {
		t.Fatalf("ebook reported item = %v", item)
	}
	if toDatumString(item["reportReason"]) != "侵权" || toDatumInt64(item["fileStatus"]) != 3 {
		t.Fatalf("ebook reported item fields = %v", item)
	}
}

func TestExamEbookAuditBatchAndUserApprove(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	seedDatumUser(t, db, "bob", "secret5", "1", false)
	aliceID, bobID := db.seedUserID("alice"), db.seedUserID("bob")
	seedAuditEbook(db, 7201, aliceID, "待审1", 0, 1, "alice")
	seedAuditEbook(db, 7202, aliceID, "待审2", 0, 1, "alice")
	seedAuditEbook(db, 7203, aliceID, "已通过", 1, 1, "alice")
	seedAuditEbook(db, 7211, bobID, "bob待审1", 0, 1, "bob")
	seedAuditEbook(db, 7212, bobID, "bob待审2", 0, 1, "bob")
	engine := newExamAuditEngine(t, store, 1)

	data := examAuditData(t, datumJSON(t, engine, http.MethodPost, "/exam-file-audit/approve", "", map[string]interface{}{
		"kind": "ebook", "fileIds": []int64{7201, 7202, 7203},
	}))
	if approved := toDatumInt64(data["approved"]); approved != 2 {
		t.Fatalf("ebook batch approved = %d, want 2", approved)
	}
	for _, index := range []int{0, 1} {
		if toDatumInt64(db.ebooks[index]["ebook_status"]) != 1 || toDatumString(db.ebooks[index]["reviewer"]) != "admin:1" {
			t.Fatalf("ebook %d after approve = %v", index, db.ebooks[index])
		}
	}

	data = examAuditData(t, datumJSON(t, engine, http.MethodPost, "/exam-file-audit/approve-user", "", map[string]interface{}{
		"kind": "ebook", "userId": bobID,
	}))
	if approved := toDatumInt64(data["approved"]); approved != 2 {
		t.Fatalf("ebook approve-user approved = %d, want 2", approved)
	}
	if toDatumInt64(db.ebooks[3]["ebook_status"]) != 1 || toDatumInt64(db.ebooks[4]["ebook_status"]) != 1 {
		t.Fatalf("bob ebooks not approved: %v %v", db.ebooks[3], db.ebooks[4])
	}
}

func TestExamEbookAuditRejectAndReview(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	seedDatumUser(t, db, "bob", "secret5", "1", false)
	seedDatumUser(t, db, "carol", "secret5", "1", false)
	aliceID, bobID, carolID := db.seedUserID("alice"), db.seedUserID("bob"), db.seedUserID("carol")
	engine := newExamAuditEngine(t, store, 2)

	// 驳回待审电子书：0→2 + type-4 通知。
	seedAuditEbook(db, 7301, aliceID, "待审", 0, 1, "alice")
	data := examAuditData(t, datumJSON(t, engine, http.MethodPost, "/exam-file-audit/reject", "", map[string]interface{}{
		"kind": "ebook", "fileId": 7301, "reason": "格式错误",
	}))
	if toDatumString(data["decision"]) != "reject" {
		t.Fatalf("ebook reject data = %v", data)
	}
	if toDatumInt64(db.ebooks[0]["ebook_status"]) != 2 {
		t.Fatalf("ebook reject status = %v", db.ebooks[0]["ebook_status"])
	}
	if len(db.notifications) != 1 || toDatumString(db.notifications[0]["content"]) != "格式错误" ||
		toDatumInt64(db.notifications[0]["upload_user_id"]) != aliceID {
		t.Fatalf("ebook reject notification = %v", db.notifications)
	}

	// 复审属实：3→2，两条 pending 举报一并结案，发一次通知。
	seedAuditEbook(db, 7302, aliceID, "被举报", 3, 1, "alice")
	first := seedEbookAuditReport(db, 7302, bobID, "违规1", "0")
	second := seedEbookAuditReport(db, 7302, carolID, "违规2", "0")
	db.notifications = nil
	data = examAuditData(t, datumJSON(t, engine, http.MethodPost, "/exam-file-audit/audit", "", map[string]interface{}{
		"kind": "ebook", "fileId": 7302, "decision": "reject", "reason": "属实",
	}))
	if toDatumString(data["decision"]) != "reject" {
		t.Fatalf("ebook review reject data = %v", data)
	}
	if toDatumInt64(db.ebooks[1]["ebook_status"]) != 2 {
		t.Fatalf("ebook review reject status = %v", db.ebooks[1]["ebook_status"])
	}
	if ebookReportResult(db, first) != "1" || ebookReportResult(db, second) != "1" {
		t.Fatalf("ebook pending reports not all settled: %v / %v", db.ebookReports, ebookReportResult(db, first))
	}
	if len(db.notifications) != 1 {
		t.Fatalf("ebook review reject notifications = %d, want 1", len(db.notifications))
	}

	// 复审不实：3→1，举报置 2，无通知。
	seedAuditEbook(db, 7303, aliceID, "误报", 3, 1, "alice")
	reportID := seedEbookAuditReport(db, 7303, bobID, "误报", "0")
	db.notifications = nil
	data = examAuditData(t, datumJSON(t, engine, http.MethodPost, "/exam-file-audit/audit", "", map[string]interface{}{
		"kind": "ebook", "fileId": 7303, "decision": "approve", "reason": "不实",
	}))
	if toDatumString(data["decision"]) != "approve" {
		t.Fatalf("ebook review approve data = %v", data)
	}
	if toDatumInt64(db.ebooks[2]["ebook_status"]) != 1 {
		t.Fatalf("ebook review approve status = %v", db.ebooks[2]["ebook_status"])
	}
	if ebookReportResult(db, reportID) != "2" {
		t.Fatalf("ebook review approve report = %v", db.ebookReports)
	}
	if len(db.notifications) != 0 {
		t.Fatalf("ebook review approve must not notify: %v", db.notifications)
	}
}

func TestExamEbookReportStateMachine(t *testing.T) {
	store, db, datum, _ := seedActivityFixture(t)
	bobToken := profileLogin(t, store, datum, "bob", "secret5", "cap-bob")
	aliceID, bobID := db.seedUserID("alice"), db.seedUserID("bob")
	seedAuditEbook(db, 7401, aliceID, "电子书A", 1, 1, "alice")

	recorder := datumJSON(t, datum, http.MethodPost, "/datum/ebook/report", bobToken, map[string]interface{}{
		"ebookId": int64(7401), "userId": bobID, "reason": "侵权",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("ebook report status = %d body %s", recorder.Code, recorder.Body.String())
	}
	reportID := toDatumInt64(datumBody(t, recorder)["data"].(map[string]interface{})["reportId"])
	if toDatumInt64(db.ebooks[0]["ebook_status"]) != 3 {
		t.Fatalf("ebook report submit must set status 3, got %v", db.ebooks[0]["ebook_status"])
	}
	if ebookReportResult(db, reportID) != "0" {
		t.Fatalf("ebook report must stay pending")
	}

	audit := newExamAuditEngine(t, store, 1)
	data := examAuditData(t, datumJSON(t, audit, http.MethodGet, "/exam-file-audit/reported?kind=ebook", "", nil))
	if total := toDatumInt64(data["total"]); total != 1 {
		t.Fatalf("ebook reported queue total = %d, want 1", total)
	}
	data = examAuditData(t, datumJSON(t, audit, http.MethodPost, "/exam-file-audit/audit", "", map[string]interface{}{
		"kind": "ebook", "fileId": 7401, "decision": "reject", "reason": "属实",
	}))
	if toDatumString(data["decision"]) != "reject" {
		t.Fatalf("ebook review data = %v", data)
	}
	if toDatumInt64(db.ebooks[0]["ebook_status"]) != 2 || ebookReportResult(db, reportID) != "1" {
		t.Fatalf("ebook state machine result: %v / %s", db.ebooks[0], ebookReportResult(db, reportID))
	}
}

func TestExamFileAuditReviewSettlesAllPendingReports(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	seedDatumUser(t, db, "bob", "secret5", "1", false)
	seedDatumUser(t, db, "carol", "secret5", "1", false)
	aliceID, bobID, carolID := db.seedUserID("alice"), db.seedUserID("bob"), db.seedUserID("carol")
	seedAuditFile(db, 7501, aliceID, "被多人举报.pdf", 3, 1, "alice")
	first := seedAuditReport(db, 7501, bobID, "违规1", "0")
	second := seedAuditReport(db, 7501, carolID, "违规2", "0")
	engine := newExamAuditEngine(t, store, 1)

	examAuditData(t, datumJSON(t, engine, http.MethodPost, "/exam-file-audit/audit", "", map[string]interface{}{
		"fileId": 7501, "decision": "reject", "reason": "属实",
	}))
	if auditReportByID(t, db, first)["result"] != "1" || auditReportByID(t, db, second)["result"] != "1" {
		t.Fatalf("all pending file reports must settle: %v", db.reports)
	}
	if len(db.notifications) != 1 {
		t.Fatalf("file review notifications = %d, want 1", len(db.notifications))
	}
}

// TestDatumReportAuditNotGuiltyKeepsStatusWhileOtherPending 确保旧审核路径
// 不会在仍有其他 pending 举报时把文件提前恢复上架。
func TestDatumReportAuditNotGuiltyKeepsStatusWhileOtherPending(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	seedDatumUser(t, db, "bob", "secret5", "1", false)
	seedDatumUser(t, db, "carol", "secret5", "1", false)
	aliceID, bobID, carolID := db.seedUserID("alice"), db.seedUserID("bob"), db.seedUserID("carol")
	seedAuditFile(db, 9101, aliceID, "被举报.pdf", 3, 1, "alice")
	first := seedAuditReport(db, 9101, bobID, "违规1", "0")
	second := seedAuditReport(db, 9101, carolID, "违规2", "0")

	gin.SetMode(gin.TestMode)
	engine := gin.New()
	engine.POST("/datum/report/audit/:reportId", store.datumReportAudit)
	recorder := datumJSON(t, engine, http.MethodPost, "/datum/report/audit/"+toDatumString(first), "", map[string]interface{}{
		"result": "2", "remark": "不属实",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("first audit status = %d body %s", recorder.Code, recorder.Body.String())
	}
	if toDatumInt64(db.files[0]["file_status"]) != 3 {
		t.Fatalf("file must stay 3 while another report is pending, got %v", db.files[0]["file_status"])
	}
	if auditReportByID(t, db, second)["result"] != "0" {
		t.Fatal("second report should remain pending")
	}

	recorder = datumJSON(t, engine, http.MethodPost, "/datum/report/audit/"+toDatumString(second), "", map[string]interface{}{
		"result": "2", "remark": "不属实",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("second audit status = %d body %s", recorder.Code, recorder.Body.String())
	}
	if toDatumInt64(db.files[0]["file_status"]) != 1 {
		t.Fatalf("file must restore to 1 after last pending report closes, got %v", db.files[0]["file_status"])
	}
}

func auditReportByID(t *testing.T, db *fakeDatumDB, reportID int64) map[string]interface{} {
	t.Helper()
	for _, report := range db.reports {
		if toDatumInt64(report["report_id"]) == reportID {
			return report
		}
	}
	t.Fatalf("report %d not found", reportID)
	return nil
}

// TestExamReportStateMachineReachesReportedQueue 覆盖 G-0 报告的假绿根因：
// 举报提交 → 文件置 3 且举报待处理 → 被举报队列可见 → 复审落到 1/2。
func TestExamReportStateMachineReachesReportedQueue(t *testing.T) {
	store, db, datum, bobToken, _, bobID, _ := seedReportFixture(t)

	recorder := datumJSON(t, datum, http.MethodPost, "/datum/report", bobToken, map[string]interface{}{
		"fileId": int64(1001), "userId": bobID, "reason": "内容违规",
	})
	if recorder.Code != http.StatusOK {
		t.Fatalf("create report status = %d body %s", recorder.Code, recorder.Body.String())
	}
	reportID := toDatumInt64(datumBody(t, recorder)["data"].(map[string]interface{})["reportId"])
	if toDatumInt64(db.files[0]["file_status"]) != 3 {
		t.Fatalf("report submit must mark file status 3, got %v", db.files[0]["file_status"])
	}
	if report := auditReportByID(t, db, reportID); toDatumString(report["result"]) != "0" {
		t.Fatalf("report must stay pending, got %v", report)
	}

	audit := newExamAuditEngine(t, store, 1)
	data := examAuditData(t, datumJSON(t, audit, http.MethodGet, "/exam-file-audit/reported", "", nil))
	if total := toDatumInt64(data["total"]); total != 1 {
		t.Fatalf("reported queue total = %d, want 1 after normal submit", total)
	}

	data = examAuditData(t, datumJSON(t, audit, http.MethodPost, "/exam-file-audit/audit", "", map[string]interface{}{
		"fileId": 1001, "decision": "reject", "reason": "举报属实",
	}))
	if toDatumString(data["decision"]) != "reject" {
		t.Fatalf("review data = %v", data)
	}
	if toDatumInt64(db.files[0]["file_status"]) != 2 {
		t.Fatalf("review reject file status = %v", db.files[0]["file_status"])
	}
	if report := auditReportByID(t, db, reportID); toDatumString(report["result"]) != "1" {
		t.Fatalf("review reject report result = %v", report)
	}
	if len(db.notifications) != 1 {
		t.Fatalf("review reject notifications = %d, want 1", len(db.notifications))
	}
}

// TestDatumReportCreateAllowsAdditionalReporterWhileReported 锁定：文件进入
// 被举报态（3）后，其他用户仍可补充举报，同一用户重复仍返回 409。
func TestDatumReportCreateAllowsAdditionalReporterWhileReported(t *testing.T) {
	store, db, engine, bobToken, _, bobID, _ := seedReportFixture(t)
	seedDatumUser(t, db, "carol", "secret5", "1", false)
	carolID := db.seedUserID("carol")
	carolToken := profileLogin(t, store, engine, "carol", "secret5", "cap-carol")

	report := func(token string, userID int64, reason string) *httptest.ResponseRecorder {
		return datumJSON(t, engine, http.MethodPost, "/datum/report", token, map[string]interface{}{
			"fileId": int64(1001), "userId": userID, "reason": reason,
		})
	}
	if recorder := report(bobToken, bobID, "违规1"); recorder.Code != http.StatusOK {
		t.Fatalf("first report status = %d body %s", recorder.Code, recorder.Body.String())
	}
	if toDatumInt64(db.files[0]["file_status"]) != 3 {
		t.Fatalf("first report must set file status 3, got %v", db.files[0]["file_status"])
	}
	if recorder := report(carolToken, carolID, "违规2"); recorder.Code != http.StatusOK {
		t.Fatalf("additional reporter status = %d body %s", recorder.Code, recorder.Body.String())
	}
	if reportIDs, err := store.examFileAuditPendingReportIDs(1001); err != nil || len(reportIDs) != 2 {
		t.Fatalf("pending reports = %v err = %v, want 2", reportIDs, err)
	}
	if recorder := report(bobToken, bobID, "重复"); recorder.Code != http.StatusConflict {
		t.Fatalf("duplicate report status = %d, want 409", recorder.Code)
	}
}

func TestExamFileAuditReviewBanUser(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	seedDatumUser(t, db, "bob", "secret5", "1", false)
	aliceID, bobID := db.seedUserID("alice"), db.seedUserID("bob")
	seedAuditFile(db, 7601, aliceID, "被举报.pdf", 3, 1, "alice")
	reportID := seedAuditReport(db, 7601, bobID, "违规", "0")
	engine := newExamAuditEngine(t, store, 2)

	data := examAuditData(t, datumJSON(t, engine, http.MethodPost, "/exam-file-audit/audit", "", map[string]interface{}{
		"fileId": 7601, "decision": "reject", "reason": "属实", "banUser": true,
	}))
	if toDatumInt64(data["bannedUserId"]) != aliceID {
		t.Fatalf("bannedUserId = %v, want %d", data["bannedUserId"], aliceID)
	}
	if db.users["alice"].Status != "0" {
		t.Fatalf("uploader status = %q, want 0 (banned)", db.users["alice"].Status)
	}
	if toDatumInt64(db.files[0]["file_status"]) != 2 {
		t.Fatalf("file status = %v, want 2", db.files[0]["file_status"])
	}
	if auditReportByID(t, db, reportID)["result"] != "1" {
		t.Fatalf("report result = %v, want 1", auditReportByID(t, db, reportID))
	}
	if len(db.notifications) != 1 {
		t.Fatalf("notifications = %d, want 1", len(db.notifications))
	}
}

func TestExamFileAuditReviewWithoutBanUserKeepsUploader(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	seedDatumUser(t, db, "bob", "secret5", "1", false)
	aliceID, bobID := db.seedUserID("alice"), db.seedUserID("bob")
	seedAuditFile(db, 7602, aliceID, "被举报.pdf", 3, 1, "alice")
	seedAuditReport(db, 7602, bobID, "违规", "0")
	engine := newExamAuditEngine(t, store, 2)

	data := examAuditData(t, datumJSON(t, engine, http.MethodPost, "/exam-file-audit/audit", "", map[string]interface{}{
		"fileId": 7602, "decision": "reject", "reason": "属实",
	}))
	if _, ok := data["bannedUserId"]; ok {
		t.Fatalf("bannedUserId must be absent when not requested: %v", data)
	}
	if db.users["alice"].Status != "1" {
		t.Fatalf("uploader status = %q, want 1 (unchanged)", db.users["alice"].Status)
	}
	if toDatumInt64(db.files[0]["file_status"]) != 2 {
		t.Fatalf("file status = %v, want 2", db.files[0]["file_status"])
	}
}

func TestExamFileAuditReviewRejectsBanOnNotGuilty(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	seedDatumUser(t, db, "bob", "secret5", "1", false)
	aliceID, bobID := db.seedUserID("alice"), db.seedUserID("bob")
	seedAuditFile(db, 7603, aliceID, "被举报.pdf", 3, 1, "alice")
	reportID := seedAuditReport(db, 7603, bobID, "误报", "0")
	engine := newExamAuditEngine(t, store, 2)

	recorder := datumJSON(t, engine, http.MethodPost, "/exam-file-audit/audit", "", map[string]interface{}{
		"fileId": 7603, "decision": "approve", "reason": "不实", "banUser": true,
	})
	if recorder.Code != http.StatusBadRequest {
		t.Fatalf("approve+ban status = %d body %s, want 400", recorder.Code, recorder.Body.String())
	}
	if db.users["alice"].Status != "1" {
		t.Fatalf("uploader must not be banned on not-guilty: %q", db.users["alice"].Status)
	}
	if toDatumInt64(db.files[0]["file_status"]) != 3 {
		t.Fatalf("file status must stay 3, got %v", db.files[0]["file_status"])
	}
	if auditReportByID(t, db, reportID)["result"] != "0" {
		t.Fatal("report must stay pending on rejected request")
	}
}

func TestExamEbookAuditReviewBanUser(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedDatumUser(t, db, "alice", "secret5", "1", false)
	seedDatumUser(t, db, "bob", "secret5", "1", false)
	aliceID, bobID := db.seedUserID("alice"), db.seedUserID("bob")
	seedAuditEbook(db, 7701, aliceID, "被举报电子书", 3, 1, "alice")
	seedEbookAuditReport(db, 7701, bobID, "侵权", "0")
	engine := newExamAuditEngine(t, store, 2)

	data := examAuditData(t, datumJSON(t, engine, http.MethodPost, "/exam-file-audit/audit", "", map[string]interface{}{
		"kind": "ebook", "fileId": 7701, "decision": "reject", "reason": "属实", "banUser": true,
	}))
	if toDatumInt64(data["bannedUserId"]) != aliceID {
		t.Fatalf("ebook bannedUserId = %v, want %d", data["bannedUserId"], aliceID)
	}
	if db.users["alice"].Status != "0" {
		t.Fatalf("ebook uploader status = %q, want 0", db.users["alice"].Status)
	}
	if toDatumInt64(db.ebooks[0]["ebook_status"]) != 2 {
		t.Fatalf("ebook status = %v, want 2", db.ebooks[0]["ebook_status"])
	}
}

func TestExamFileAuditBusinessAuditDescriptors(t *testing.T) {
	registerDatumBusinessAuditResolver()
	for _, testCase := range []struct {
		path   string
		action string
	}{
		{"/api/exam-file-audit/audit", "audit"},
		{"/api/exam-file-audit/approve", "approve"},
		{"/api/exam-file-audit/approve-user", "approve-user"},
		{"/api/exam-file-audit/reject", "reject"},
	} {
		descriptor, ok := describeBusinessMutation(http.MethodPost, testCase.path)
		if !ok {
			t.Fatalf("%s must be audited", testCase.path)
		}
		if descriptor.Resource != "exam-file-audit" || descriptor.Action != testCase.action {
			t.Fatalf("%s descriptor = %+v", testCase.path, descriptor)
		}
	}
	if _, ok := describeBusinessMutation(http.MethodGet, "/api/exam-file-audit/pending"); ok {
		t.Fatal("GET pending must not be audited")
	}
}

func TestExamFileAuditApproveInvalidatesTreeCache(t *testing.T) {
	store, db := newDatumAuthStore(t, nil)
	seedApprovedFile(db, 8000, 7, "已上架.pdf", "高数", 1, 2024, 1)
	seedApprovedFile(db, 8001, 7, "待审.pdf", "高数", 1, 2025, 0)
	datum := datumEngine(t, store)
	audit := newExamAuditEngine(t, store, 1)

	before := treeHashOf(t, datumBody(t, datumJSON(t, datum, http.MethodGet, "/datum/file/tree", "", nil)))
	examAuditData(t, datumJSON(t, audit, http.MethodPost, "/exam-file-audit/approve", "", map[string]interface{}{
		"fileIds": []int64{8001},
	}))
	after := treeHashOf(t, datumBody(t, datumJSON(t, datum, http.MethodGet, "/datum/file/tree", "", nil)))
	if before == after {
		t.Fatal("tree hash must change after approval invalidates the cache")
	}
}

func TestExamFileAuditPermissionEnforced(t *testing.T) {
	gin.SetMode(gin.TestMode)
	ok := func(c *gin.Context) { c.Status(http.StatusNoContent) }

	// 无权限且无菜单授权 → 查看/操作均 403。
	denied := &Store{conn: &fakeMenuPermissionConnection{}}
	denyEngine := gin.New()
	denyResolver := func(*gin.Context) (models.UserModel, bool) {
		return models.UserModel{Roles: []models.RoleModel{{Id: 2}}}, true
	}
	denyEngine.GET("/view", denied.permissionRequired(denyResolver, examFileAuditViewPermission), ok)
	denyEngine.POST("/operate", denied.permissionRequired(denyResolver, examFileAuditPermission), ok)
	for _, testCase := range []struct {
		method string
		path   string
	}{{http.MethodGet, "/view"}, {http.MethodPost, "/operate"}} {
		recorder := httptest.NewRecorder()
		denyEngine.ServeHTTP(recorder, httptest.NewRequest(testCase.method, testCase.path, nil))
		if recorder.Code != http.StatusForbidden {
			t.Fatalf("%s %s status = %d, want 403", testCase.method, testCase.path, recorder.Code)
		}
	}

	// 仅查看权限：查看放行，操作仍 403。
	granted := &Store{conn: &fakeMenuPermissionConnection{}}
	grantEngine := gin.New()
	grantResolver := func(*gin.Context) (models.UserModel, bool) {
		return models.UserModel{Permissions: []models.PermissionModel{{Slug: examFileAuditViewPermission}}}, true
	}
	grantEngine.GET("/view", granted.permissionRequired(grantResolver, examFileAuditViewPermission), ok)
	grantEngine.POST("/operate", granted.permissionRequired(grantResolver, examFileAuditPermission), ok)
	recorder := httptest.NewRecorder()
	grantEngine.ServeHTTP(recorder, httptest.NewRequest(http.MethodGet, "/view", nil))
	if recorder.Code != http.StatusNoContent {
		t.Fatalf("view with permission status = %d, want 204", recorder.Code)
	}
	recorder = httptest.NewRecorder()
	grantEngine.ServeHTTP(recorder, httptest.NewRequest(http.MethodPost, "/operate", nil))
	if recorder.Code != http.StatusForbidden {
		t.Fatalf("operate with view-only permission status = %d, want 403", recorder.Code)
	}
}

func TestExamFileAuditPermissionSeedsPresent(t *testing.T) {
	wanted := map[string]bool{examFileAuditViewPermission: false, examFileAuditPermission: false}
	for _, seed := range defaultPermissionSeeds {
		if _, ok := wanted[seed.Slug]; ok {
			wanted[seed.Slug] = true
		}
	}
	for code, found := range wanted {
		if !found {
			t.Fatalf("permission seed %q missing", code)
		}
	}
}

func TestExamFileAuditRoutesRequireAuth(t *testing.T) {
	store, _ := newDatumAuthStore(t, nil)
	engine := gin.New()
	store.registerExamFileAuditRoutes(engine.Group("/api"))

	for _, testCase := range []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/api/exam-file-audit/pending"},
		{http.MethodGet, "/api/exam-file-audit/reported"},
		{http.MethodPost, "/api/exam-file-audit/approve"},
		{http.MethodPost, "/api/exam-file-audit/approve-user"},
		{http.MethodPost, "/api/exam-file-audit/reject"},
		{http.MethodPost, "/api/exam-file-audit/audit"},
	} {
		recorder := datumJSON(t, engine, testCase.method, testCase.path, "", nil)
		if recorder.Code != http.StatusUnauthorized {
			t.Fatalf("%s %s without token status = %d, want 401", testCase.method, testCase.path, recorder.Code)
		}
	}
}
