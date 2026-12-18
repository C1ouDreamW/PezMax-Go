package kadmin

import (
	"errors"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/modules/datum"
	"github.com/gin-gonic/gin"
)

// Report module (A6) for both materials and bookmarks: users file reports
// against approved content, track their own reports and the per-report
// timeline; an admin-authenticated audit endpoint records the verdict and
// applies the linkage rules — result 属实 (1) demotes the target to
// status 3 (被举报/下架) and, for materials, auto-generates the type-4
// takedown notification for the uploader.

func (s *Store) registerDatumReportRoutes(datumGroup *gin.RouterGroup) {
	// GET 通配分发器按查询口径分流鉴权：普通列表/详情走 datum 会话，result/fileId
	// 审核队列走管理端 JWT + 审核权限，因此不能在组上统一挂 datum 中间件。
	reports := datumGroup.Group("/report")
	reports.GET("/*rest", s.datumReportGet)
	reports.POST("", s.requireDatumAuth(), s.datumReportCreate)
	reports.PUT("", s.requireDatumAuth(), s.datumReportUpdate)
	reports.DELETE("/:ids", s.requireDatumAuth(), s.datumReportDelete)

	// 审核走管理端 JWT + datum 举报审核权限（requirePermission），不能挂在 datum 认证组下
	datumGroup.Group("/report").POST("/audit/:reportId", s.requireAuth(), s.requirePermission(datumReportAuditPermission), s.datumReportAudit)

	bookmarkReports := datumGroup.Group("/bookmarkReport")
	bookmarkReports.GET("/*rest", s.datumBookmarkReportGet)
	bookmarkReports.POST("", s.requireDatumAuth(), s.datumBookmarkReportCreate)
	bookmarkReports.PUT("", s.requireDatumAuth(), s.datumBookmarkReportUpdate)
	bookmarkReports.DELETE("/:ids", s.requireDatumAuth(), s.datumBookmarkReportDelete)

	datumGroup.Group("/bookmarkReport").POST("/audit/:reportId", s.requireAuth(), s.requirePermission(datumBookmarkReportAuditPermission), s.datumBookmarkReportAudit)
}

// requireDatumSession runs the desktop session gate inside a wildcard dispatcher.
func (s *Store) requireDatumSession(c *gin.Context) bool {
	s.requireDatumAuth()(c)
	return !c.IsAborted()
}

// requireAdminPermission chains the admin JWT and RBAC permission gates inside
// a wildcard dispatcher; any non-admin token (including a datum session) is
// rejected by requireAuth before the handler runs.
func (s *Store) requireAdminPermission(c *gin.Context, codes ...string) bool {
	s.requireAuth()(c)
	if c.IsAborted() {
		return false
	}
	s.requirePermission(codes...)(c)
	return !c.IsAborted()
}

// hasAdminAccessToken distinguishes an admin JWT from a datum session token so
// read endpoints can offer an explicit admin view without loosening the
// ordinary-session path.
func (s *Store) hasAdminAccessToken(c *gin.Context) bool {
	if s.auth == nil {
		return false
	}
	token := tokenFromRequest(c)
	if token == "" {
		return false
	}
	_, err := s.auth.parseAccessToken(token)
	return err == nil
}

// ---------------------------------------------------------------------------
// file reports
// ---------------------------------------------------------------------------

// datumReportGet dispatches GET /datum/report/{list|timeline/:id|:id}.
func (s *Store) datumReportGet(c *gin.Context) {
	rest := strings.Trim(c.Param("rest"), "/")
	switch {
	case rest == "list":
		s.datumReportList(c)
	case strings.HasPrefix(rest, "timeline/"):
		if !s.requireDatumSession(c) {
			return
		}
		s.datumReportTimeline(c, rest)
	default:
		if reportID, err := strconv.ParseInt(rest, 10, 64); err == nil && reportID > 0 {
			if !s.requireDatumSession(c) {
				return
			}
			c.Params = append(c.Params, gin.Param{Key: "reportId", Value: rest})
			s.datumReportDetail(c)
			return
		}
		if !s.requireDatumSession(c) {
			return
		}
		fail(c, http.StatusNotFound, "接口不存在")
	}
}

func (s *Store) datumReportList(c *gin.Context) {
	page, size := datumPageParams(c)
	repo := datum.NewReportRepo(s.conn)
	result := strings.TrimSpace(c.Query("result"))
	fileID := datumQueryInt(c, "fileId")
	// 查询口径：fileId → 该文件的时间线集合；result → 审核队列；默认 → 本人举报列表。
	// 审核队列与跨文件时间线暴露全站举报/举报人身份，必须走管理端 JWT + 审核权限；
	// 普通 datum 会话只保留按 session user 过滤的「我的举报」。
	if fileID > 0 || result != "" {
		if !s.requireAdminPermission(c, datumReportAuditPermission) {
			return
		}
		if result != "" && result != "0" && result != "1" && result != "2" {
			fail(c, http.StatusBadRequest, "审核结果不正确：0-待审核 1-属实 2-不属实")
			return
		}
		if fileID > 0 {
			reports, err := repo.ListByFile(fileID)
			if err != nil {
				fail(c, http.StatusInternalServerError, "举报列表查询失败")
				return
			}
			respondDatumReportRows(c, reports, int64(len(reports)))
			return
		}
		resultPage, err := repo.ListByResult(result, page, size)
		if err != nil {
			if errors.Is(err, datum.ErrInvalidReportResult) {
				fail(c, http.StatusBadRequest, "审核结果不正确：0-待审核 1-属实 2-不属实")
				return
			}
			fail(c, http.StatusInternalServerError, "举报列表查询失败")
			return
		}
		rows, _ := resultPage.Items.([]datum.Report)
		respondDatumReportRows(c, rows, resultPage.Total)
		return
	}
	if !s.requireDatumSession(c) {
		return
	}
	userID, _ := datumUserIDFrom(c)
	if claimed := datumQueryInt(c, "userId"); claimed != 0 && claimed != userID {
		fail(c, http.StatusForbidden, "没有权限")
		return
	}
	resultPage, err := repo.ListByReporter(userID, page, size)
	if err != nil {
		fail(c, http.StatusInternalServerError, "举报列表查询失败")
		return
	}
	items, _ := resultPage.Items.([]datum.ReportedFile)
	rows := make([]gin.H, 0, len(items))
	for _, item := range items {
		rows = append(rows, gin.H{
			"reportId": item.ReportID, "fileId": item.FileID, "userId": item.UserID,
			"reason": item.Reason, "result": item.Result, "remark": item.Remark,
			"createTime": item.CreateTime, "updateTime": item.UpdateTime,
			"fileName": item.FileName, "fileSubject": item.FileSubject, "fileSchool": item.FileSchool,
		})
	}
	c.JSON(http.StatusOK, gin.H{"code": 0, "message": "ok", "msg": "ok", "rows": rows, "total": resultPage.Total})
}

func respondDatumReportRows(c *gin.Context, reports []datum.Report, total int64) {
	rows := make([]gin.H, 0, len(reports))
	for _, report := range reports {
		rows = append(rows, gin.H{
			"reportId": report.ReportID, "fileId": report.FileID, "userId": report.UserID,
			"reason": report.Reason, "result": report.Result, "remark": report.Remark,
			"createTime": report.CreateTime, "updateTime": report.UpdateTime,
		})
	}
	c.JSON(http.StatusOK, gin.H{"code": 0, "message": "ok", "msg": "ok", "rows": rows, "total": total})
}

type datumReportCreateRequest struct {
	FileID int64  `json:"fileId"`
	UserID int64  `json:"userId"`
	Reason string `json:"reason"`
	Remark string `json:"remark"`
}

func (s *Store) datumReportCreate(c *gin.Context) {
	var req datumReportCreateRequest
	_ = c.ShouldBind(&req)
	userID, ok := datumSessionUser(c, req.UserID)
	if !ok {
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" || len([]rune(reason)) > 500 {
		fail(c, http.StatusBadRequest, "举报原因不能为空且不超过 500 字")
		return
	}
	repo := datum.NewReportRepo(s.conn)
	fileRepo := datum.NewFileRepo(s.conn)
	file, found, err := fileRepo.FindByID(req.FileID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "文件查询失败")
		return
	}
	if !found {
		fail(c, http.StatusNotFound, "文件不存在或已删除")
		return
	}
	if file.UserID == userID {
		fail(c, http.StatusBadRequest, "不能举报自己的文件")
		return
	}
	// 同一举报人对同一文件的待处理举报只允许一条；该判断放在状态校验之前，
	// 使文件已进入「被举报待复审」（status 3）时重复举报仍返回 409 而非 404。
	if pending, found, _ := repo.FindByFileAndReporter(req.FileID, userID); found && pending.Result == "0" {
		fail(c, http.StatusConflict, "举报已受理，请勿重复举报，若遇到问题请联系管理人员")
		return
	}
	// 已上架 1 或已进入被举报待复审 3 都允许补充举报；同一举报人的重复
	// 举报已在上面拦为 409。复审会对该文件全部待处理举报一次性结案。
	if file.FileStatus != 1 && file.FileStatus != 3 {
		fail(c, http.StatusNotFound, "文件不存在或已删除")
		return
	}
	reportID, err := repo.Create(req.FileID, userID, reason, strings.TrimSpace(req.Remark))
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") {
			fail(c, http.StatusConflict, "举报已受理，请勿重复举报，若遇到问题请联系管理人员")
			return
		}
		fail(c, http.StatusInternalServerError, "举报提交失败")
		return
	}
	// 举报提交即把文件置为「被举报待复审」（status 3），保留待处理举报单，
	// 使审核工作台的被举报队列与复审端点进入正常可达流程；复审再落到 1/2。
	if err := fileRepo.SetStatus(req.FileID, 3, file.Reviewer); err != nil {
		fail(c, http.StatusInternalServerError, "举报提交失败")
		return
	}
	s.invalidateDatumFiles()
	success(c, gin.H{"reportId": reportID})
}

func (s *Store) datumReportDetail(c *gin.Context) {
	userID, _ := datumUserIDFrom(c)
	reportID, err := strconv.ParseInt(c.Param("reportId"), 10, 64)
	if err != nil || reportID <= 0 {
		fail(c, http.StatusBadRequest, "举报 ID 不正确")
		return
	}
	report, found, err := datum.NewReportRepo(s.conn).FindByID(reportID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "举报查询失败")
		return
	}
	if !found || report.UserID != userID {
		fail(c, http.StatusNotFound, "举报不存在")
		return
	}
	success(c, gin.H{
		"reportId": report.ReportID, "fileId": report.FileID, "userId": report.UserID,
		"reason": report.Reason, "result": report.Result, "remark": report.Remark,
		"createTime": report.CreateTime, "updateTime": report.UpdateTime,
	})
}

type datumReportUpdateRequest struct {
	ReportID int64  `json:"reportId"`
	Reason   string `json:"reason"`
	Remark   string `json:"remark"`
}

func (s *Store) datumReportUpdate(c *gin.Context) {
	userID, _ := datumUserIDFrom(c)
	var req datumReportUpdateRequest
	_ = c.ShouldBind(&req)
	reason := strings.TrimSpace(req.Reason)
	if reason == "" || len([]rune(reason)) > 500 {
		fail(c, http.StatusBadRequest, "举报原因不能为空且不超过 500 字")
		return
	}
	if err := datum.NewReportRepo(s.conn).UpdateOwn(req.ReportID, userID, reason, strings.TrimSpace(req.Remark)); err != nil {
		if errors.Is(err, datum.ErrNotFound) {
			fail(c, http.StatusNotFound, "举报不存在或已进入审核，无法修改")
			return
		}
		fail(c, http.StatusInternalServerError, "举报更新失败")
		return
	}
	success(c, true)
}

func (s *Store) datumReportDelete(c *gin.Context) {
	userID, _ := datumUserIDFrom(c)
	repo := datum.NewReportRepo(s.conn)
	deleted := 0
	for _, raw := range strings.Split(c.Param("ids"), ",") {
		id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		// Fetch first so a successful delete can restore the target file; only
		// the owner's pending report is eligible (DeleteOwn enforces result='0').
		report, found, findErr := repo.FindByID(id)
		if findErr != nil || !found || report.UserID != userID || report.Result != "0" {
			continue
		}
		if err := repo.DeleteOwn(id, userID); err == nil {
			deleted++
			restoreDatumFileIfNoPending(s, report.FileID, report.UpdateBy)
		}
	}
	if deleted == 0 {
		fail(c, http.StatusNotFound, "举报不存在或无权删除")
		return
	}
	success(c, gin.H{"deleted": deleted})
}

// restoreDatumFileIfNoPending brings a reported file back to status 1 only
// when it is still status 3 and no pending report remains for it.
func restoreDatumFileIfNoPending(s *Store, fileID int64, fallbackReviewer string) {
	fileRepo := datum.NewFileRepo(s.conn)
	file, found, err := fileRepo.FindByID(fileID)
	if err != nil || !found || file.FileStatus != 3 {
		return
	}
	remaining, err := s.examFileAuditPendingReportIDs(fileID)
	if err != nil || len(remaining) > 0 {
		return
	}
	reviewer := file.Reviewer
	if strings.TrimSpace(reviewer) == "" {
		reviewer = fallbackReviewer
	}
	if fileRepo.SetStatus(fileID, 1, reviewer) == nil {
		s.invalidateDatumFiles()
	}
}

// datumReportTimeline renders the lifecycle events of one report (提交 → 审核结论).
func (s *Store) datumReportTimeline(c *gin.Context, rest string) {
	reportID, err := strconv.ParseInt(strings.TrimPrefix(rest, "timeline/"), 10, 64)
	if err != nil || reportID <= 0 {
		fail(c, http.StatusBadRequest, "举报 ID 不正确")
		return
	}
	userID, _ := datumUserIDFrom(c)
	repo := datum.NewReportRepo(s.conn)
	report, found, err := repo.FindByID(reportID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "举报查询失败")
		return
	}
	if !found || report.UserID != userID {
		fail(c, http.StatusNotFound, "举报不存在")
		return
	}
	events := []gin.H{{
		"step":   "提交举报",
		"time":   report.CreateTime,
		"result": "0",
		"reason": report.Reason,
	}}
	if report.Result != "0" {
		conclusion := "举报不属实，资料维持原状"
		if report.Result == "1" {
			conclusion = "举报属实，资料已下架"
		}
		events = append(events, gin.H{
			"step":       "审核完成",
			"time":       report.UpdateTime,
			"result":     report.Result,
			"remark":     report.Remark,
			"conclusion": conclusion,
		})
	}
	success(c, events)
}

type datumReportAuditRequest struct {
	Result string `json:"result"`
	Remark string `json:"remark"`
}

// datumReportAudit (admin) records the verdict and applies the linkage:
// result=1 demotes the file to status 3 and creates the type-4 takedown
// notification for the uploader.
func (s *Store) datumReportAudit(c *gin.Context) {
	reportID, err := strconv.ParseInt(c.Param("reportId"), 10, 64)
	if err != nil || reportID <= 0 {
		fail(c, http.StatusBadRequest, "举报 ID 不正确")
		return
	}
	var req datumReportAuditRequest
	_ = c.ShouldBind(&req)
	result := strings.TrimSpace(req.Result)
	if result != "1" && result != "2" {
		fail(c, http.StatusBadRequest, "审核结果不正确：1-属实 2-不属实")
		return
	}
	reviewer := "admin"
	if vbenUserID := c.GetString("vben_user_id"); vbenUserID != "" {
		reviewer = "admin:" + vbenUserID
	}
	repo := datum.NewReportRepo(s.conn)
	report, found, err := repo.FindByID(reportID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "举报查询失败")
		return
	}
	if !found {
		fail(c, http.StatusNotFound, "举报不存在")
		return
	}
	if report.Result != "0" {
		fail(c, http.StatusConflict, "举报已审核，不能重复审核")
		return
	}
	if err := repo.SetResult(reportID, result, reviewer, strings.TrimSpace(req.Remark)); err != nil {
		if errors.Is(err, datum.ErrNotFound) {
			fail(c, http.StatusConflict, "举报已审核，不能重复审核")
			return
		}
		fail(c, http.StatusInternalServerError, "审核失败")
		return
	}
	if result == "1" {
		_ = datum.NewFileRepo(s.conn).SetStatus(report.FileID, 3, reviewer)
		if file, found, fileErr := datum.NewFileRepo(s.conn).FindByID(report.FileID); fileErr == nil && found {
			if notifyErr := datum.NewNotificationRepo(s.conn).CreateTakedownNotification(file.FileID, file.UserID, file.FileName); notifyErr != nil {
				log.Printf("datum takedown notification failed: %v", notifyErr)
			}
		}
	} else if file, found, fileErr := datum.NewFileRepo(s.conn).FindByID(report.FileID); fileErr == nil && found && file.FileStatus == 3 {
		// 举报不属实：仅当该文件已无其他待处理举报时才恢复上架，避免把仍有
		// pending 举报的文件提前放出、令其余举报失管。
		remaining, pendErr := s.examFileAuditPendingReportIDs(report.FileID)
		if pendErr == nil && len(remaining) == 0 {
			_ = datum.NewFileRepo(s.conn).SetStatus(report.FileID, 1, reviewer)
		}
	}
	s.invalidateDatumFiles()
	success(c, gin.H{"reportId": reportID, "result": result})
}

// ---------------------------------------------------------------------------
// bookmark reports
// ---------------------------------------------------------------------------

// datumBookmarkReportGet dispatches GET /datum/bookmarkReport/{list|timeline/:id|:id}.
func (s *Store) datumBookmarkReportGet(c *gin.Context) {
	rest := strings.Trim(c.Param("rest"), "/")
	switch {
	case rest == "list":
		s.datumBookmarkReportList(c)
	case strings.HasPrefix(rest, "timeline/"):
		if !s.requireDatumSession(c) {
			return
		}
		s.datumBookmarkReportTimeline(c, strings.TrimPrefix(rest, "timeline/"))
	default:
		if reportID, err := strconv.ParseInt(rest, 10, 64); err == nil && reportID > 0 {
			if !s.requireDatumSession(c) {
				return
			}
			c.Params = append(c.Params, gin.Param{Key: "reportId", Value: rest})
			s.datumBookmarkReportDetail(c)
			return
		}
		if !s.requireDatumSession(c) {
			return
		}
		fail(c, http.StatusNotFound, "接口不存在")
	}
}

func (s *Store) datumBookmarkReportList(c *gin.Context) {
	page, size := datumPageParams(c)
	repo := datum.NewBookmarkReportRepo(s.conn)
	result := strings.TrimSpace(c.Query("result"))
	bookmarkID := datumQueryInt(c, "bookmarkId")
	if bookmarkID > 0 || result != "" {
		if !s.requireAdminPermission(c, datumBookmarkReportAuditPermission) {
			return
		}
		if result != "" && result != "0" && result != "1" && result != "2" {
			fail(c, http.StatusBadRequest, "审核结果不正确：0-待审核 1-属实 2-不属实")
			return
		}
		if bookmarkID > 0 {
			reports, err := repo.ListByBookmark(bookmarkID)
			if err != nil {
				fail(c, http.StatusInternalServerError, "举报列表查询失败")
				return
			}
			respondDatumBookmarkReportRows(c, reports, int64(len(reports)))
			return
		}
		resultPage, err := repo.ListByResult(result, page, size)
		if err != nil {
			if errors.Is(err, datum.ErrInvalidReportResult) {
				fail(c, http.StatusBadRequest, "审核结果不正确：0-待审核 1-属实 2-不属实")
				return
			}
			fail(c, http.StatusInternalServerError, "举报列表查询失败")
			return
		}
		rows, _ := resultPage.Items.([]datum.BookmarkReport)
		respondDatumBookmarkReportRows(c, rows, resultPage.Total)
		return
	}
	if !s.requireDatumSession(c) {
		return
	}
	userID, _ := datumUserIDFrom(c)
	if claimed := datumQueryInt(c, "userId"); claimed != 0 && claimed != userID {
		fail(c, http.StatusForbidden, "没有权限")
		return
	}
	resultPage, err := repo.ListByReporter(userID, page, size)
	if err != nil {
		fail(c, http.StatusInternalServerError, "举报列表查询失败")
		return
	}
	items, _ := resultPage.Items.([]datum.ReportedBookmark)
	rows := make([]gin.H, 0, len(items))
	for _, item := range items {
		rows = append(rows, gin.H{
			"reportId": item.ReportID, "bookmarkId": item.BookmarkID, "userId": item.UserID,
			"reason": item.Reason, "result": item.Result, "remark": item.Remark,
			"createTime": item.CreateTime, "updateTime": item.UpdateTime,
			"bookmarkTitle": item.BookmarkTitle, "bookmarkUrl": item.BookmarkURL,
		})
	}
	c.JSON(http.StatusOK, gin.H{"code": 0, "message": "ok", "msg": "ok", "rows": rows, "total": resultPage.Total})
}

func respondDatumBookmarkReportRows(c *gin.Context, reports []datum.BookmarkReport, total int64) {
	rows := make([]gin.H, 0, len(reports))
	for _, report := range reports {
		rows = append(rows, gin.H{
			"reportId": report.ReportID, "bookmarkId": report.BookmarkID, "userId": report.UserID,
			"reason": report.Reason, "result": report.Result, "remark": report.Remark,
			"createTime": report.CreateTime, "updateTime": report.UpdateTime,
		})
	}
	c.JSON(http.StatusOK, gin.H{"code": 0, "message": "ok", "msg": "ok", "rows": rows, "total": total})
}

type datumBookmarkReportCreateRequest struct {
	BookmarkID int64  `json:"bookmarkId"`
	UserID     int64  `json:"userId"`
	Reason     string `json:"reason"`
	Remark     string `json:"remark"`
}

func (s *Store) datumBookmarkReportCreate(c *gin.Context) {
	var req datumBookmarkReportCreateRequest
	_ = c.ShouldBind(&req)
	userID, ok := datumSessionUser(c, req.UserID)
	if !ok {
		return
	}
	reason := strings.TrimSpace(req.Reason)
	if reason == "" || len([]rune(reason)) > 500 {
		fail(c, http.StatusBadRequest, "举报原因不能为空且不超过 500 字")
		return
	}
	bookmarkRepo := datum.NewBookmarkRepo(s.conn)
	bookmark, found, err := bookmarkRepo.FindByID(req.BookmarkID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "书签查询失败")
		return
	}
	if !found {
		fail(c, http.StatusNotFound, "书签不存在或已删除")
		return
	}
	if bookmark.UserID == userID {
		fail(c, http.StatusBadRequest, "不能举报自己的书签")
		return
	}
	repo := datum.NewBookmarkReportRepo(s.conn)
	// 同一举报人同一书签只限制 pending（result='0'）；历史已结案不阻止再次举报。
	if pending, found, _ := repo.FindByReporterAndBookmark(req.BookmarkID, userID); found && pending.Result == "0" {
		fail(c, http.StatusConflict, "举报已受理，请勿重复举报，若遇到问题请联系管理人员")
		return
	}
	// 与文件举报一致：已上架 1 或已进入被举报待复审 3 都允许补充举报。
	if bookmark.Status != 1 && bookmark.Status != 3 {
		fail(c, http.StatusNotFound, "书签不存在或已删除")
		return
	}
	reportID, err := repo.Create(req.BookmarkID, userID, reason, strings.TrimSpace(req.Remark))
	if err != nil {
		if strings.Contains(err.Error(), "duplicate key") {
			fail(c, http.StatusConflict, "举报已受理，请勿重复举报，若遇到问题请联系管理人员")
			return
		}
		fail(c, http.StatusInternalServerError, "举报提交失败")
		return
	}
	// 举报提交即置书签为 status=3（被举报待复审），匿名目录/详情随之下架。
	if err := bookmarkRepo.SetStatus(req.BookmarkID, 3); err != nil {
		fail(c, http.StatusInternalServerError, "举报提交失败")
		return
	}
	success(c, gin.H{"reportId": reportID})
}

func (s *Store) datumBookmarkReportDetail(c *gin.Context) {
	userID, _ := datumUserIDFrom(c)
	reportID, err := strconv.ParseInt(c.Param("reportId"), 10, 64)
	if err != nil || reportID <= 0 {
		fail(c, http.StatusBadRequest, "举报 ID 不正确")
		return
	}
	report, found, err := datum.NewBookmarkReportRepo(s.conn).FindByID(reportID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "举报查询失败")
		return
	}
	if !found || report.UserID != userID {
		fail(c, http.StatusNotFound, "举报不存在")
		return
	}
	success(c, gin.H{
		"reportId": report.ReportID, "bookmarkId": report.BookmarkID, "userId": report.UserID,
		"reason": report.Reason, "result": report.Result, "remark": report.Remark,
		"createTime": report.CreateTime, "updateTime": report.UpdateTime,
	})
}

type datumBookmarkReportUpdateRequest struct {
	ReportID int64  `json:"reportId"`
	Reason   string `json:"reason"`
	Remark   string `json:"remark"`
}

func (s *Store) datumBookmarkReportUpdate(c *gin.Context) {
	userID, _ := datumUserIDFrom(c)
	var req datumBookmarkReportUpdateRequest
	_ = c.ShouldBind(&req)
	reason := strings.TrimSpace(req.Reason)
	if reason == "" || len([]rune(reason)) > 500 {
		fail(c, http.StatusBadRequest, "举报原因不能为空且不超过 500 字")
		return
	}
	if err := datum.NewBookmarkReportRepo(s.conn).UpdateOwn(req.ReportID, userID, reason, strings.TrimSpace(req.Remark)); err != nil {
		if errors.Is(err, datum.ErrNotFound) {
			fail(c, http.StatusNotFound, "举报不存在或已进入审核，无法修改")
			return
		}
		fail(c, http.StatusInternalServerError, "举报更新失败")
		return
	}
	success(c, true)
}

func (s *Store) datumBookmarkReportDelete(c *gin.Context) {
	userID, _ := datumUserIDFrom(c)
	repo := datum.NewBookmarkReportRepo(s.conn)
	deleted := 0
	for _, raw := range strings.Split(c.Param("ids"), ",") {
		id, err := strconv.ParseInt(strings.TrimSpace(raw), 10, 64)
		if err != nil || id <= 0 {
			continue
		}
		report, found, findErr := repo.FindByID(id)
		if findErr != nil || !found || report.UserID != userID || report.Result != "0" {
			continue
		}
		if err := repo.DeleteOwn(id, userID); err == nil {
			deleted++
			restoreDatumBookmarkIfNoPending(s, report.BookmarkID)
		}
	}
	if deleted == 0 {
		fail(c, http.StatusNotFound, "举报不存在或无权删除")
		return
	}
	success(c, gin.H{"deleted": deleted})
}

// restoreDatumBookmarkIfNoPending brings a reported bookmark back to status 1
// only when it is still status 3 and no pending report remains for it.
func restoreDatumBookmarkIfNoPending(s *Store, bookmarkID int64) {
	bookmarkRepo := datum.NewBookmarkRepo(s.conn)
	bookmark, found, err := bookmarkRepo.FindByID(bookmarkID)
	if err != nil || !found || bookmark.Status != 3 {
		return
	}
	pending, err := datum.NewBookmarkReportRepo(s.conn).PendingCountByBookmark(bookmarkID)
	if err != nil || pending > 0 {
		return
	}
	_ = bookmarkRepo.SetStatus(bookmarkID, 1)
}

func (s *Store) datumBookmarkReportTimeline(c *gin.Context, rest string) {
	reportID, err := strconv.ParseInt(strings.TrimPrefix(rest, "timeline/"), 10, 64)
	if err != nil || reportID <= 0 {
		fail(c, http.StatusBadRequest, "举报 ID 不正确")
		return
	}
	userID, _ := datumUserIDFrom(c)
	repo := datum.NewBookmarkReportRepo(s.conn)
	report, found, err := repo.FindByID(reportID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "举报查询失败")
		return
	}
	if !found || report.UserID != userID {
		fail(c, http.StatusNotFound, "举报不存在")
		return
	}
	events := []gin.H{{
		"step":   "提交举报",
		"time":   report.CreateTime,
		"result": "0",
		"reason": report.Reason,
	}}
	if report.Result != "0" {
		conclusion := "举报不属实，书签维持原状"
		if report.Result == "1" {
			conclusion = "举报属实，书签已下架"
		}
		events = append(events, gin.H{
			"step":       "审核完成",
			"time":       report.UpdateTime,
			"result":     report.Result,
			"remark":     report.Remark,
			"conclusion": conclusion,
		})
	}
	success(c, events)
}

func (s *Store) datumBookmarkReportAudit(c *gin.Context) {
	reportID, err := strconv.ParseInt(c.Param("reportId"), 10, 64)
	if err != nil || reportID <= 0 {
		fail(c, http.StatusBadRequest, "举报 ID 不正确")
		return
	}
	var req datumReportAuditRequest
	_ = c.ShouldBind(&req)
	result := strings.TrimSpace(req.Result)
	if result != "1" && result != "2" {
		fail(c, http.StatusBadRequest, "审核结果不正确：1-属实 2-不属实")
		return
	}
	reviewer := "admin"
	if vbenUserID := c.GetString("vben_user_id"); vbenUserID != "" {
		reviewer = "admin:" + vbenUserID
	}
	repo := datum.NewBookmarkReportRepo(s.conn)
	report, found, err := repo.FindByID(reportID)
	if err != nil {
		fail(c, http.StatusInternalServerError, "举报查询失败")
		return
	}
	if !found {
		fail(c, http.StatusNotFound, "举报不存在")
		return
	}
	if report.Result != "0" {
		fail(c, http.StatusConflict, "举报已审核，不能重复审核")
		return
	}
	if err := repo.SetResult(reportID, result, reviewer, strings.TrimSpace(req.Remark)); err != nil {
		if errors.Is(err, datum.ErrNotFound) {
			fail(c, http.StatusConflict, "举报已审核，不能重复审核")
			return
		}
		fail(c, http.StatusInternalServerError, "审核失败")
		return
	}
	if result == "1" {
		_ = datum.NewBookmarkRepo(s.conn).SetStatus(report.BookmarkID, 3)
	} else {
		restoreDatumBookmarkIfNoPending(s, report.BookmarkID)
	}
	success(c, gin.H{"reportId": reportID, "result": result})
}
