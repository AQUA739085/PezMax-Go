package kadmin

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/bootstrap"
	"github.com/GoAdminGroup/go-admin/internal/kadmin/modules/datum"
	"github.com/GoAdminGroup/go-admin/internal/kadmin/transport/httpx"
	"github.com/gin-gonic/gin"
)

// 文件审核工作台：待审核 / 被举报试卷文件（ptmj_file + ptmj_report）的集中审核。
//
// 队列：GET /pending（file_status=0）、GET /reported（file_status=3 且存在待处理举报）；
// 操作：POST /approve（多选通过）、/approve-user（单用户全部通过）、/reject（待审核拒绝）、
// /audit（被举报复审，approve=举报不属实恢复上架，reject=举报属实下架并通知）。
// 审核原因随结果落库：复审写 ptmj_report.remark，下架/驳回另以 type-4 定向通知
// （content=原因）返回给上传用户；文件变更后失效 datum 树/排行缓存。
// 复审「属实」时可选择同时封禁上传者（ptmj_user.status='0'），复用平台用户
// 管理的封禁语义与审计，不新增权限码。

const (
	examFileAuditViewPermission = bootstrap.FileAuditViewPermission
	examFileAuditPermission     = bootstrap.FileAuditPermission
)

func (s *Store) registerExamFileAuditRoutes(api *gin.RouterGroup) {
	if err := s.ensureExamFileAuditMenu(); err != nil {
		// 菜单缺失只影响导航入口，不阻塞接口注册；启动日志保留线索。
		fmt.Printf("kadmin: sync exam-file-audit menu: %v\n", err)
	}
	group := api.Group("/exam-file-audit", s.requireAuth())
	group.GET("/pending", s.requirePermission(examFileAuditViewPermission), s.examFileAuditPending)
	group.GET("/reported", s.requirePermission(examFileAuditViewPermission), s.examFileAuditReported)
	group.POST("/approve", s.requirePermission(examFileAuditPermission), s.examFileAuditApprove)
	group.POST("/approve-user", s.requirePermission(examFileAuditPermission), s.examFileAuditApproveUser)
	group.POST("/reject", s.requirePermission(examFileAuditPermission), s.examFileAuditReject)
	group.POST("/audit", s.requirePermission(examFileAuditPermission), s.examFileAuditReview)
}

// ---------------------------------------------------------------------------
// responses
// ---------------------------------------------------------------------------

// examFileAuditItem 是审核队列里的文件行；createBy 返回上传人展示名
// （ptmj_user.user_name 优先，缺失时回退 ptmj_file.create_by），
// fileUrl 返回可读 HTTP 直链，前端 pdfjs 直接按需拉取渲染。
type examFileAuditItem struct {
	Kind        string `json:"kind"`
	FileID      int64  `json:"fileId"`
	UserID      int64  `json:"userId"`
	UserName    string `json:"userName"`
	FileName    string `json:"fileName"`
	FileURL     string `json:"fileUrl"`
	FileSize    int64  `json:"fileSize"`
	FileFormat  string `json:"fileFormat"`
	FileYear    int64  `json:"fileYear"`
	FileType    int64  `json:"fileType"`
	FileSchool  string `json:"fileSchool"`
	FileSubject string `json:"fileSubject"`
	Reviewer    string `json:"reviewer"`
	FileStatus  int64  `json:"fileStatus"`
	CreateBy    string `json:"createBy"`
	CreateTime  string `json:"createTime"`
	Remark      string `json:"remark"`
}

type examFileAuditReportedItem struct {
	examFileAuditItem
	ReportID     int64  `json:"reportId"`
	ReportReason string `json:"reportReason"`
	ReportResult string `json:"reportResult"`
	ReporterName string `json:"reporterName"`
	ReportTime   string `json:"reportTime"`
}

type examFileAuditPage struct {
	Items    interface{} `json:"items"`
	Total    int64       `json:"total"`
	Page     int         `json:"page"`
	PageSize int         `json:"pageSize"`
}

// ---------------------------------------------------------------------------
// queues
// ---------------------------------------------------------------------------

// swaggerExamFileAuditPending documents GET /exam-file-audit/pending.
// @Summary 待审核文件队列
// @Tags 文件审核
// @Security BearerAuth
// @Param page query int false "页码"
// @Param pageSize query int false "每页数量"
// @Param fileName query string false "文件名关键词"
// @Param user query string false "上传用户（ID 或用户名）"
// @Param fileType query int false "文件类型"
// @Success 200 {object} object
// @Failure 401 {object} object
// @Failure 403 {object} object
// @Router /exam-file-audit/pending [get]
func (s *Store) examFileAuditPending(c *gin.Context) {
	if auditKindOf(c) == "ebook" {
		s.ebookAuditPending(c)
		return
	}
	page, pageSize := examFileAuditPageParams(c)
	where := ` WHERE f.file_status = 0 AND f.del_flag = 0`
	args := []interface{}{}
	if keyword := strings.TrimSpace(c.Query("fileName")); keyword != "" {
		where += ` AND f.file_name ILIKE ?`
		args = append(args, "%"+keyword+"%")
	}
	if fileType := examFileAuditInt64(c.Query("fileType")); fileType > 0 {
		where += ` AND f.file_type = ?`
		args = append(args, fileType)
	}
	if user := strings.TrimSpace(c.Query("user")); user != "" {
		where += ` AND (CAST(f.user_id AS TEXT) = ? OR f.create_by ILIKE ? OR u.user_name ILIKE ?)`
		args = append(args, user, "%"+user+"%", "%"+user+"%")
	}

	pageResult, err := s.examFileAuditList(where, args, page, pageSize)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.Success(c, pageResult)
}

// swaggerExamFileAuditReported documents GET /exam-file-audit/reported.
// @Summary 被举报文件复审队列（联查最新待处理举报）
// @Tags 文件审核
// @Security BearerAuth
// @Param page query int false "页码"
// @Param pageSize query int false "每页数量"
// @Param fileName query string false "文件名或举报原因关键词"
// @Success 200 {object} object
// @Failure 401 {object} object
// @Failure 403 {object} object
// @Router /exam-file-audit/reported [get]
func (s *Store) examFileAuditReported(c *gin.Context) {
	if auditKindOf(c) == "ebook" {
		s.ebookAuditReported(c)
		return
	}
	page, pageSize := examFileAuditPageParams(c)
	join := ` JOIN LATERAL (
		SELECT rp.report_id, rp.reason AS report_reason, rp.result AS report_result,
			rp.user_id AS reporter_id, rp.create_time AS report_time
		FROM ptmj_report rp
		WHERE rp.file_id = f.file_id AND rp.result = '0'
		ORDER BY rp.report_id DESC
		LIMIT 1
	) rp ON true
	LEFT JOIN ptmj_user ru ON ru.user_id = rp.reporter_id`
	where := ` WHERE f.file_status = 3 AND f.del_flag = 0`
	args := []interface{}{}
	if keyword := strings.TrimSpace(c.Query("fileName")); keyword != "" {
		where += ` AND (f.file_name ILIKE ? OR rp.report_reason ILIKE ?)`
		args = append(args, "%"+keyword+"%", "%"+keyword+"%")
	}

	countRows, err := s.conn.Query(`SELECT count(*) AS count FROM ptmj_file f`+join+where, args...)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	total := int64(0)
	if len(countRows) > 0 {
		total = datum.ScanInt64(countRows[0]["count"])
	}
	queryArgs := append(append([]interface{}{}, args...), pageSize, (page-1)*pageSize)
	rows, err := s.conn.Query(`SELECT f.file_id, f.user_id, f.file_name, f.file_url, f.file_size, f.file_format,
			f.file_year, f.file_type, f.file_school, f.file_subject, f.reviewer, f.file_status, f.create_by, f.create_time, f.remark,
			COALESCE(NULLIF(u.user_name, ''), f.create_by) AS display_name,
			rp.report_id, rp.report_reason, rp.report_result, rp.reporter_id, rp.report_time,
			COALESCE(NULLIF(ru.user_name, ''), CAST(rp.reporter_id AS TEXT)) AS reporter_name
		FROM ptmj_file f
		LEFT JOIN ptmj_user u ON u.user_id = f.user_id`+join+where+`
		ORDER BY rp.report_time DESC, f.file_id DESC
		LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	items := make([]examFileAuditReportedItem, 0, len(rows))
	for _, row := range rows {
		item := examFileAuditReportedItem{
			examFileAuditItem: examFileAuditItemFromRow(row),
			ReportID:          datum.ScanInt64(row["report_id"]),
			ReportReason:      datum.ScanString(row["report_reason"]),
			ReportResult:      datum.ScanString(row["report_result"]),
			ReporterName:      datum.ScanString(row["reporter_name"]),
			ReportTime:        examFileAuditTimeText(row["report_time"]),
		}
		items = append(items, item)
	}
	httpx.Success(c, examFileAuditPage{Items: items, Total: total, Page: page, PageSize: pageSize})
}

// examFileAuditList 组装待审核队列的分页应答（reported 队列因需联查举报单单独实现）。
func (s *Store) examFileAuditList(where string, args []interface{}, page, pageSize int) (examFileAuditPage, error) {
	countRows, err := s.conn.Query(`SELECT count(*) AS count FROM ptmj_file f
		LEFT JOIN ptmj_user u ON u.user_id = f.user_id`+where, args...)
	if err != nil {
		return examFileAuditPage{}, err
	}
	total := int64(0)
	if len(countRows) > 0 {
		total = datum.ScanInt64(countRows[0]["count"])
	}
	queryArgs := append(append([]interface{}{}, args...), pageSize, (page-1)*pageSize)
	rows, err := s.conn.Query(`SELECT f.file_id, f.user_id, f.file_name, f.file_url, f.file_size, f.file_format,
			f.file_year, f.file_type, f.file_school, f.file_subject, f.reviewer, f.file_status, f.create_by, f.create_time, f.remark,
			COALESCE(NULLIF(u.user_name, ''), f.create_by) AS display_name
		FROM ptmj_file f
		LEFT JOIN ptmj_user u ON u.user_id = f.user_id`+where+`
		ORDER BY f.create_time DESC, f.file_id DESC
		LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return examFileAuditPage{}, err
	}
	items := make([]examFileAuditItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, examFileAuditItemFromRow(row))
	}
	return examFileAuditPage{Items: items, Total: total, Page: page, PageSize: pageSize}, nil
}

func examFileAuditItemFromRow(row map[string]interface{}) examFileAuditItem {
	return examFileAuditItem{
		Kind:        "exam",
		FileID:      datum.ScanInt64(row["file_id"]),
		UserID:      datum.ScanInt64(row["user_id"]),
		UserName:    datum.ScanString(row["display_name"]),
		FileName:    datum.ScanString(row["file_name"]),
		FileURL:     datumReadableFileURL(datum.ScanString(row["file_url"])),
		FileSize:    datum.ScanInt64(row["file_size"]),
		FileFormat:  datum.ScanString(row["file_format"]),
		FileYear:    datum.ScanInt64(row["file_year"]),
		FileType:    datum.ScanInt64(row["file_type"]),
		FileSchool:  datum.ScanString(row["file_school"]),
		FileSubject: datum.ScanString(row["file_subject"]),
		Reviewer:    datum.ScanString(row["reviewer"]),
		FileStatus:  datum.ScanInt64(row["file_status"]),
		CreateBy:    datum.ScanString(row["display_name"]),
		CreateTime:  examFileAuditTimeText(row["create_time"]),
		Remark:      datum.ScanString(row["remark"]),
	}
}

// examFileAuditTimeText 统一时间为 "2006-01-02 15:04:05"：PG 驱动可能返回
// time.Time、RFC3339 或无时区的 "2026-09-26T14:42:20.124345" 原文。
func examFileAuditTimeText(value interface{}) string {
	text := strings.TrimSpace(datum.ScanString(value))
	if text == "" {
		return ""
	}
	if t, err := time.Parse(time.RFC3339Nano, text); err == nil {
		return t.In(time.Local).Format("2006-01-02 15:04:05")
	}
	for _, layout := range []string{
		"2006-01-02T15:04:05.999999999",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05.999999999",
	} {
		if t, err := time.Parse(layout, text); err == nil {
			return t.Format("2006-01-02 15:04:05")
		}
	}
	return text
}

// ---------------------------------------------------------------------------
// actions
// ---------------------------------------------------------------------------

func (s *Store) examFileAuditReviewer(c *gin.Context) string {
	// requireAuth 以 int64 写入 vben_user_id（gin.GetString 对非 string 会取空）。
	if raw, ok := c.Get("vben_user_id"); ok {
		if id, ok := raw.(int64); ok && id > 0 {
			return "admin:" + strconv.FormatInt(id, 10)
		}
	}
	return "admin"
}

// swaggerExamFileAuditApprove documents POST /exam-file-audit/approve.
// @Summary 多选批量通过（仅待审核行，0→1）
// @Tags 文件审核
// @Security BearerAuth
// @Param payload body object true "{\"fileIds\": [1007]}"
// @Success 200 {object} object
// @Failure 400 {object} object
// @Failure 401 {object} object
// @Failure 403 {object} object
// @Router /exam-file-audit/approve [post]
func (s *Store) examFileAuditApprove(c *gin.Context) {
	var req struct {
		FileIds []int64 `json:"fileIds"`
		Kind    string  `json:"kind"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || len(req.FileIds) == 0 {
		httpx.Fail(c, http.StatusBadRequest, "请选择要通过的文件")
		return
	}
	if len(req.FileIds) > 200 {
		httpx.Fail(c, http.StatusBadRequest, "单次最多通过 200 个文件")
		return
	}
	ids := make([]int64, 0, len(req.FileIds))
	seen := make(map[int64]bool, len(req.FileIds))
	placeholders := make([]string, 0, len(req.FileIds))
	for _, id := range req.FileIds {
		if id <= 0 || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
		placeholders = append(placeholders, "?")
	}
	if len(ids) == 0 {
		httpx.Fail(c, http.StatusBadRequest, "请选择要通过的文件")
		return
	}
	if strings.EqualFold(req.Kind, "ebook") {
		s.ebookAuditApprove(c, ids)
		return
	}
	reviewer := s.examFileAuditReviewer(c)
	queryArgs := append([]interface{}{reviewer, reviewer}, idsToInterfaces(ids)...)
	result, err := s.conn.Exec(`UPDATE ptmj_file SET file_status = 1, reviewer = ?, update_by = ?, update_time = CURRENT_TIMESTAMP
		WHERE file_id IN (`+strings.Join(placeholders, ",")+`) AND file_status = 0 AND del_flag = 0`, queryArgs...)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	approved, _ := result.RowsAffected()
	s.invalidateDatumFiles()
	httpx.Success(c, gin.H{"approved": approved})
}

// swaggerExamFileAuditApproveUser documents POST /exam-file-audit/approve-user.
// @Summary 单个用户的全部待审核文件一键通过
// @Tags 文件审核
// @Security BearerAuth
// @Param payload body object true "{\"userId\": 455}"
// @Success 200 {object} object
// @Failure 400 {object} object
// @Failure 401 {object} object
// @Failure 403 {object} object
// @Router /exam-file-audit/approve-user [post]
func (s *Store) examFileAuditApproveUser(c *gin.Context) {
	var req struct {
		UserId int64  `json:"userId"`
		Kind   string `json:"kind"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.UserId <= 0 {
		httpx.Fail(c, http.StatusBadRequest, "用户 ID 不正确")
		return
	}
	if strings.EqualFold(req.Kind, "ebook") {
		reviewer := s.examFileAuditReviewer(c)
		approved, err := datum.NewEbookRepo(s.conn).ApproveAllByUser(req.UserId, reviewer)
		if err != nil {
			httpx.Fail(c, http.StatusInternalServerError, err.Error())
			return
		}
		httpx.Success(c, gin.H{"approved": approved})
		return
	}
	reviewer := s.examFileAuditReviewer(c)
	approved, err := datum.NewFileRepo(s.conn).ApproveAllByUser(req.UserId, reviewer)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	s.invalidateDatumFiles()
	httpx.Success(c, gin.H{"approved": approved})
}

// swaggerExamFileAuditReject documents POST /exam-file-audit/reject.
// @Summary 拒绝待审核文件（0→2，原因必填并通知用户）
// @Tags 文件审核
// @Security BearerAuth
// @Param payload body object true "{\"fileId\": 1007, \"reason\": \"清晰度不足\"}"
// @Success 200 {object} object
// @Failure 400 {object} object
// @Failure 401 {object} object
// @Failure 403 {object} object
// @Failure 404 {object} object
// @Router /exam-file-audit/reject [post]
func (s *Store) examFileAuditReject(c *gin.Context) {
	var req struct {
		FileId int64  `json:"fileId"`
		Reason string `json:"reason"`
		Kind   string `json:"kind"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.FileId <= 0 {
		httpx.Fail(c, http.StatusBadRequest, "文件 ID 不正确")
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		httpx.Fail(c, http.StatusBadRequest, "请填写拒绝原因")
		return
	}
	if strings.EqualFold(req.Kind, "ebook") {
		s.ebookAuditReject(c, req.FileId, reason)
		return
	}
	file, found, err := datum.NewFileRepo(s.conn).FindByID(req.FileId)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	if !found || file.FileStatus != 0 {
		httpx.Fail(c, http.StatusNotFound, "文件不存在或状态已变化")
		return
	}
	reviewer := s.examFileAuditReviewer(c)
	if err := datum.NewFileRepo(s.conn).SetStatus(req.FileId, 2, reviewer); err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	if notifyErr := datum.NewNotificationRepo(s.conn).CreateFileAuditNotification(
		file.FileID, file.UserID,
		fmt.Sprintf("您的资料《%s》未通过审核", file.FileName),
		reason,
	); notifyErr != nil {
		fmt.Printf("kadmin: file audit reject notification failed: %v\n", notifyErr)
	}
	s.invalidateDatumFiles()
	httpx.Success(c, gin.H{"fileId": req.FileId, "decision": "reject"})
}

// swaggerExamFileAuditReview documents POST /exam-file-audit/audit.
// @Summary 被举报文件复审（approve=举报不属实恢复上架，reject=举报属实下架）
// @Tags 文件审核
// @Security BearerAuth
// @Param payload body object true "{\"fileId\": 1007, \"decision\": \"approve|reject\", \"reason\": \"复审原因\", \"banUser\": false}"
// @Success 200 {object} object
// @Failure 400 {object} object
// @Failure 401 {object} object
// @Failure 403 {object} object
// @Failure 404 {object} object
// @Router /exam-file-audit/audit [post]
func (s *Store) examFileAuditReview(c *gin.Context) {
	var req struct {
		FileId   int64  `json:"fileId"`
		Decision string `json:"decision"`
		Reason   string `json:"reason"`
		Kind     string `json:"kind"`
		BanUser  bool   `json:"banUser"`
	}
	if err := c.ShouldBindJSON(&req); err != nil || req.FileId <= 0 {
		httpx.Fail(c, http.StatusBadRequest, "文件 ID 不正确")
		return
	}
	if req.Decision != "approve" && req.Decision != "reject" {
		httpx.Fail(c, http.StatusBadRequest, "审核结论不正确：approve-通过 reject-拒绝")
		return
	}
	if req.BanUser && req.Decision != "reject" {
		httpx.Fail(c, http.StatusBadRequest, "仅举报属实时可封禁上传者")
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" {
		httpx.Fail(c, http.StatusBadRequest, "请填写审核原因")
		return
	}
	if strings.EqualFold(req.Kind, "ebook") {
		s.ebookAuditReview(c, req.FileId, req.Decision, reason, req.BanUser)
		return
	}
	fileRepo := datum.NewFileRepo(s.conn)
	file, found, err := fileRepo.FindByID(req.FileId)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	if !found || file.FileStatus != 3 {
		httpx.Fail(c, http.StatusNotFound, "文件不存在或不在被举报状态")
		return
	}
	reportIDs, err := s.examFileAuditPendingReportIDs(req.FileId)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	if len(reportIDs) == 0 {
		httpx.Fail(c, http.StatusBadRequest, "该文件没有待处理的举报")
		return
	}

	reviewer := s.examFileAuditReviewer(c)
	notificationRepo := datum.NewNotificationRepo(s.conn)
	// 复审是对文件本身的判定：该文件所有待处理举报一并结案，避免历史/并发
	// 举报残留为永久 pending。approve=不属实（恢复 1），reject=属实（下架 2）。
	reportResult, fileStatus := "1", int64(2)
	if req.Decision == "approve" {
		reportResult, fileStatus = "2", 1
	}
	if err := fileRepo.SetStatus(req.FileId, fileStatus, reviewer); err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	reportRepo := datum.NewReportRepo(s.conn)
	for _, reportID := range reportIDs {
		if err := reportRepo.SetResult(reportID, reportResult, reviewer, reason); err != nil {
			httpx.Fail(c, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if req.Decision == "reject" {
		// 举报属实：原因随下架通知返回用户。
		if notifyErr := notificationRepo.CreateFileAuditNotification(
			file.FileID, file.UserID,
			fmt.Sprintf("您的资料《%s》因举报属实已下架", file.FileName),
			reason,
		); notifyErr != nil {
			fmt.Printf("kadmin: file audit review notification failed: %v\n", notifyErr)
		}
	}
	bannedUserID := int64(0)
	if req.BanUser && req.Decision == "reject" {
		if err := s.examFileAuditBanUploader(c, file.UserID); err != nil {
			httpx.Fail(c, http.StatusInternalServerError, "封禁上传者失败："+err.Error())
			return
		}
		bannedUserID = file.UserID
	}
	s.invalidateDatumFiles()
	response := gin.H{"fileId": req.FileId, "decision": req.Decision}
	if bannedUserID > 0 {
		response["bannedUserId"] = bannedUserID
	}
	httpx.Success(c, response)
}

// examFileAuditBanUploader 复用平台用户管理语义封禁上传者：把 ptmj_user.status
// 置为 '0'。存量会话由 resolveDatumSession 每请求回查状态即时失效，无需清
// Redis 会话键；解封仍以管理端 PUT /datum/user 的 status '1' 为唯一真源。
func (s *Store) examFileAuditBanUploader(c *gin.Context, userID int64) error {
	if userID <= 0 {
		return fmt.Errorf("上传者不存在")
	}
	repo := &datumUserRepo{conn: s.conn}
	status := "0"
	updated, err := repo.updateAdmin(userID, datumUserAdminUpdate{
		Status:   &status,
		UpdateBy: datumActorName(c, repo),
	})
	if err != nil {
		return err
	}
	if !updated {
		return fmt.Errorf("上传者不存在")
	}
	s.invalidateDatumRank()
	return nil
}

// examFileAuditPendingReportIDs 返回该文件全部待处理举报 id（新→旧），
// 供复审一次性结案；调用方据 len 判断是否仍有可复审举报。
func (s *Store) examFileAuditPendingReportIDs(fileID int64) ([]int64, error) {
	rows, err := s.conn.Query(`SELECT report_id, result FROM ptmj_report WHERE file_id = ? AND result = '0'
		ORDER BY report_id DESC`, fileID)
	if err != nil {
		return nil, err
	}
	ids := make([]int64, 0, len(rows))
	for _, row := range rows {
		if datum.ScanString(row["result"]) == "0" {
			ids = append(ids, datum.ScanInt64(row["report_id"]))
		}
	}
	return ids, nil
}

// ensureExamFileAuditMenu inserts the audit workbench menu under /business
// when missing (same heal-on-startup contract as the generated modules).
func (s *Store) ensureExamFileAuditMenu() error {
	parentRows, err := s.conn.Query(`SELECT id FROM goadmin_menu WHERE uri = ?`, "/business")
	if err != nil {
		return err
	}
	if len(parentRows) == 0 {
		return fmt.Errorf("parent menu /business is missing")
	}
	parentID := datum.ScanInt64(parentRows[0]["id"])
	rows, err := s.conn.Query(`SELECT id FROM goadmin_menu WHERE uri = ?`, "/exam-file-audit")
	if err != nil {
		return err
	}
	if len(rows) > 0 {
		return nil
	}
	_, err = s.conn.Exec(`INSERT INTO goadmin_menu
		(parent_id, type, "order", title, icon, uri, plugin_name, component, created_at, updated_at)
		VALUES (?, 1, 98, ?, 'lucide:file-check', ?, '', ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`,
		parentID, "文件审核", "/exam-file-audit", "/kadmin/components/FileAuditView")
	return err
}

// ---------------------------------------------------------------------------
// helpers
// ---------------------------------------------------------------------------

func examFileAuditPageParams(c *gin.Context) (int, int) {
	page := examFileAuditPositiveInt(c.Query("page"), 1)
	pageSize := examFileAuditPositiveInt(c.Query("pageSize"), 20)
	if pageSize > 100 {
		pageSize = 100
	}
	return page, pageSize
}

func examFileAuditPositiveInt(value string, fallback int) int {
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || parsed <= 0 {
		return fallback
	}
	return parsed
}

func examFileAuditInt64(value string) int64 {
	parsed, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64)
	if err != nil {
		return 0
	}
	return parsed
}

func idsToInterfaces(ids []int64) []interface{} {
	args := make([]interface{}, 0, len(ids))
	for _, id := range ids {
		args = append(args, id)
	}
	return args
}

// ---------------------------------------------------------------------------
// 电子书审核（kind=ebook）：与试卷共用同一工作台/权限/前端，
// 队列与操作落 ptmj_ebook / ptmj_ebook_report，行结构映射为同一 item 形状。
// ---------------------------------------------------------------------------

// ebookAuditMaterialIDOffset 将电子书 id 映射到通知表 material_id 命名空间：
// ptmj_notification.material_id 全局唯一（uk_material_notify），试卷与电子书
// id 序列独立，加固定偏移避免互相吞掉审核通知；桌面端不按 material_id 跳转。
const ebookAuditMaterialIDOffset = int64(1_000_000_000)

func auditKindOf(c *gin.Context) string {
	if strings.EqualFold(strings.TrimSpace(c.Query("kind")), "ebook") {
		return "ebook"
	}
	return "exam"
}

func (s *Store) ebookAuditItemFromRow(row map[string]interface{}) examFileAuditItem {
	return examFileAuditItem{
		Kind:        "ebook",
		FileID:      datum.ScanInt64(row["ebook_id"]),
		UserID:      datum.ScanInt64(row["user_id"]),
		UserName:    datum.ScanString(row["display_name"]),
		FileName:    datum.ScanString(row["ebook_name"]),
		FileURL:     datumReadableFileURL(datum.ScanString(row["ebook_url"])),
		FileSize:    datum.ScanInt64(row["ebook_size"]),
		FileFormat:  datum.ScanString(row["ebook_format"]),
		FileType:    datum.ScanInt64(row["ebook_type"]),
		FileSubject: datum.ScanString(row["ebook_subject"]),
		Reviewer:    datum.ScanString(row["reviewer"]),
		FileStatus:  datum.ScanInt64(row["ebook_status"]),
		CreateBy:    datum.ScanString(row["display_name"]),
		CreateTime:  examFileAuditTimeText(row["create_time"]),
		Remark:      datum.ScanString(row["remark"]),
	}
}

func (s *Store) ebookAuditList(where string, args []interface{}, page, pageSize int) (examFileAuditPage, error) {
	countRows, err := s.conn.Query(`SELECT count(*) AS count FROM ptmj_ebook e
		LEFT JOIN ptmj_user u ON u.user_id = e.user_id`+where, args...)
	if err != nil {
		return examFileAuditPage{}, err
	}
	total := int64(0)
	if len(countRows) > 0 {
		total = datum.ScanInt64(countRows[0]["count"])
	}
	queryArgs := append(append([]interface{}{}, args...), pageSize, (page-1)*pageSize)
	rows, err := s.conn.Query(`SELECT e.ebook_id, e.user_id, e.ebook_name, e.ebook_url, e.ebook_size, e.ebook_format,
			e.ebook_type, e.ebook_subject, e.reviewer, e.ebook_status, e.create_by, e.create_time, e.remark,
			COALESCE(NULLIF(u.user_name, ''), e.create_by) AS display_name
		FROM ptmj_ebook e
		LEFT JOIN ptmj_user u ON u.user_id = e.user_id`+where+`
		ORDER BY e.create_time DESC, e.ebook_id DESC
		LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		return examFileAuditPage{}, err
	}
	items := make([]examFileAuditItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, s.ebookAuditItemFromRow(row))
	}
	return examFileAuditPage{Items: items, Total: total, Page: page, PageSize: pageSize}, nil
}

func (s *Store) ebookAuditPending(c *gin.Context) {
	page, pageSize := examFileAuditPageParams(c)
	where := ` WHERE e.ebook_status = 0 AND e.del_flag = 0`
	args := []interface{}{}
	if keyword := strings.TrimSpace(c.Query("fileName")); keyword != "" {
		where += ` AND e.ebook_name ILIKE ?`
		args = append(args, "%"+keyword+"%")
	}
	if ebookType := examFileAuditInt64(c.Query("fileType")); ebookType > 0 {
		where += ` AND e.ebook_type = ?`
		args = append(args, ebookType)
	}
	if user := strings.TrimSpace(c.Query("user")); user != "" {
		where += ` AND (CAST(e.user_id AS TEXT) = ? OR e.create_by ILIKE ? OR u.user_name ILIKE ?)`
		args = append(args, user, "%"+user+"%", "%"+user+"%")
	}
	pageResult, err := s.ebookAuditList(where, args, page, pageSize)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	httpx.Success(c, pageResult)
}

func (s *Store) ebookAuditReported(c *gin.Context) {
	page, pageSize := examFileAuditPageParams(c)
	join := ` JOIN LATERAL (
		SELECT rp.report_id, rp.reason AS report_reason, rp.result AS report_result,
			rp.user_id AS reporter_id, rp.create_time AS report_time
		FROM ptmj_ebook_report rp
		WHERE rp.ebook_id = e.ebook_id AND rp.result = '0'
		ORDER BY rp.report_id DESC
		LIMIT 1
	) rp ON true
	LEFT JOIN ptmj_user ru ON ru.user_id = rp.reporter_id`
	where := ` WHERE e.ebook_status = 3 AND e.del_flag = 0`
	args := []interface{}{}
	if keyword := strings.TrimSpace(c.Query("fileName")); keyword != "" {
		where += ` AND (e.ebook_name ILIKE ? OR rp.report_reason ILIKE ?)`
		args = append(args, "%"+keyword+"%", "%"+keyword+"%")
	}

	countRows, err := s.conn.Query(`SELECT count(*) AS count FROM ptmj_ebook e`+join+where, args...)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	total := int64(0)
	if len(countRows) > 0 {
		total = datum.ScanInt64(countRows[0]["count"])
	}
	queryArgs := append(append([]interface{}{}, args...), pageSize, (page-1)*pageSize)
	rows, err := s.conn.Query(`SELECT e.ebook_id, e.user_id, e.ebook_name, e.ebook_url, e.ebook_size, e.ebook_format,
			e.ebook_type, e.ebook_subject, e.reviewer, e.ebook_status, e.create_by, e.create_time, e.remark,
			COALESCE(NULLIF(u.user_name, ''), e.create_by) AS display_name,
			rp.report_id, rp.report_reason, rp.report_result, rp.reporter_id, rp.report_time,
			COALESCE(NULLIF(ru.user_name, ''), CAST(rp.reporter_id AS TEXT)) AS reporter_name
		FROM ptmj_ebook e
		LEFT JOIN ptmj_user u ON u.user_id = e.user_id`+join+where+`
		ORDER BY rp.report_time DESC, e.ebook_id DESC
		LIMIT ? OFFSET ?`, queryArgs...)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	items := make([]examFileAuditReportedItem, 0, len(rows))
	for _, row := range rows {
		items = append(items, examFileAuditReportedItem{
			examFileAuditItem: s.ebookAuditItemFromRow(row),
			ReportID:          datum.ScanInt64(row["report_id"]),
			ReportReason:      datum.ScanString(row["report_reason"]),
			ReportResult:      datum.ScanString(row["report_result"]),
			ReporterName:      datum.ScanString(row["reporter_name"]),
			ReportTime:        examFileAuditTimeText(row["report_time"]),
		})
	}
	httpx.Success(c, examFileAuditPage{Items: items, Total: total, Page: page, PageSize: pageSize})
}

func (s *Store) ebookAuditApprove(c *gin.Context, fileIds []int64) {
	placeholders := make([]string, 0, len(fileIds))
	for range fileIds {
		placeholders = append(placeholders, "?")
	}
	reviewer := s.examFileAuditReviewer(c)
	queryArgs := append([]interface{}{reviewer, reviewer}, idsToInterfaces(fileIds)...)
	result, err := s.conn.Exec(`UPDATE ptmj_ebook SET ebook_status = 1, reviewer = ?, update_by = ?, update_time = CURRENT_TIMESTAMP
		WHERE ebook_id IN (`+strings.Join(placeholders, ",")+`) AND ebook_status = 0 AND del_flag = 0`, queryArgs...)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	approved, _ := result.RowsAffected()
	httpx.Success(c, gin.H{"approved": approved})
}

func (s *Store) ebookAuditReject(c *gin.Context, ebookID int64, reason string) {
	ebook, found, err := datum.NewEbookRepo(s.conn).FindByID(ebookID)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	if !found || ebook.EbookStatus != 0 {
		httpx.Fail(c, http.StatusNotFound, "电子书不存在或状态已变化")
		return
	}
	reviewer := s.examFileAuditReviewer(c)
	if err := datum.NewEbookRepo(s.conn).SetStatus(ebookID, 2, reviewer); err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	if notifyErr := datum.NewNotificationRepo(s.conn).CreateFileAuditNotification(
		ebookID+ebookAuditMaterialIDOffset, ebook.UserID,
		fmt.Sprintf("您的电子书《%s》未通过审核", ebook.EbookName),
		reason,
	); notifyErr != nil {
		fmt.Printf("kadmin: ebook audit reject notification failed: %v\n", notifyErr)
	}
	httpx.Success(c, gin.H{"fileId": ebookID, "decision": "reject"})
}

func (s *Store) ebookAuditReview(c *gin.Context, ebookID int64, decision, reason string, banUser bool) {
	ebookRepo := datum.NewEbookRepo(s.conn)
	ebook, found, err := ebookRepo.FindByID(ebookID)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	if !found || ebook.EbookStatus != 3 {
		httpx.Fail(c, http.StatusNotFound, "电子书不存在或不在被举报状态")
		return
	}
	reportIDs, err := datum.NewEbookReportRepo(s.conn).PendingIDs(ebookID)
	if err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	if len(reportIDs) == 0 {
		httpx.Fail(c, http.StatusBadRequest, "该电子书没有待处理的举报")
		return
	}

	reviewer := s.examFileAuditReviewer(c)
	notificationRepo := datum.NewNotificationRepo(s.conn)
	reportResult, ebookStatus := "1", int64(2)
	if decision == "approve" {
		reportResult, ebookStatus = "2", 1
	}
	if err := ebookRepo.SetStatus(ebookID, ebookStatus, reviewer); err != nil {
		httpx.Fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	reportRepo := datum.NewEbookReportRepo(s.conn)
	for _, reportID := range reportIDs {
		if err := reportRepo.SetResult(reportID, reportResult, reviewer, reason); err != nil {
			httpx.Fail(c, http.StatusInternalServerError, err.Error())
			return
		}
	}
	if decision == "reject" {
		if notifyErr := notificationRepo.CreateFileAuditNotification(
			ebookID+ebookAuditMaterialIDOffset, ebook.UserID,
			fmt.Sprintf("您的电子书《%s》因举报属实已下架", ebook.EbookName),
			reason,
		); notifyErr != nil {
			fmt.Printf("kadmin: ebook audit review notification failed: %v\n", notifyErr)
		}
	}
	bannedUserID := int64(0)
	if banUser && decision == "reject" {
		if err := s.examFileAuditBanUploader(c, ebook.UserID); err != nil {
			httpx.Fail(c, http.StatusInternalServerError, "封禁上传者失败："+err.Error())
			return
		}
		bannedUserID = ebook.UserID
	}
	response := gin.H{"fileId": ebookID, "decision": decision}
	if bannedUserID > 0 {
		response["bannedUserId"] = bannedUserID
	}
	httpx.Success(c, response)
}
