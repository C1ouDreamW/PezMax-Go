package kadmin

import (
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/GoAdminGroup/go-admin/internal/kadmin/bootstrap"
	"github.com/GoAdminGroup/go-admin/modules/db"
	"github.com/GoAdminGroup/go-admin/modules/db/dialect"
	"github.com/GoAdminGroup/go-admin/plugins/admin/models"
	"github.com/gin-gonic/gin"
)

type dictionaryType struct {
	ID          int64  `json:"id"`
	Name        string `json:"name"`
	Code        string `json:"code"`
	Description string `json:"description"`
	Sort        int64  `json:"sort"`
	Status      int64  `json:"status"`
	CreatedAt   string `json:"createdAt"`
	UpdatedAt   string `json:"updatedAt"`
}

type dictionaryData struct {
	ID        int64  `json:"id"`
	DictType  string `json:"dictType"`
	Label     string `json:"label"`
	Value     string `json:"value"`
	Color     string `json:"color"`
	CSSClass  string `json:"cssClass"`
	IsDefault bool   `json:"isDefault"`
	Sort      int64  `json:"sort"`
	Status    int64  `json:"status"`
	Remark    string `json:"remark"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

type dictionaryOverview struct {
	Types []dictionaryType `json:"types"`
	Data  []dictionaryData `json:"data"`
}

type dictionaryTypePayload struct {
	Name        string `json:"name"`
	Code        string `json:"code"`
	Description string `json:"description"`
	Sort        int64  `json:"sort"`
	Status      int64  `json:"status"`
}

type dictionaryDataPayload struct {
	DictType  string `json:"dictType"`
	Label     string `json:"label"`
	Value     string `json:"value"`
	Color     string `json:"color"`
	CSSClass  string `json:"cssClass"`
	IsDefault bool   `json:"isDefault"`
	Sort      int64  `json:"sort"`
	Status    int64  `json:"status"`
	Remark    string `json:"remark"`
}

const platformUserStatusDictCode = "ptmj_user_status"

func registerDictionaryRoutes(api *gin.RouterGroup, s *Store) {
	if s != nil && s.conn != nil {
		if err := ensurePlatformStatusDictionary(s.conn); err != nil {
			log.Printf("ensure platform status dictionary failed: %v", err)
		}
	}
	dictGroup := api.Group("/dictionaries", s.requireAuth())
	dictGroup.GET("/overview", s.requirePermission(dictionaryManagePermission), s.dictionaryOverview)
	dictGroup.GET("/types", s.requirePermission(dictionaryManagePermission), s.listDictionaryTypes)
	dictGroup.POST("/types", s.requirePermission(bootstrap.DictionaryTypeCreatePermission), s.createDictionaryType)
	dictGroup.PUT("/types/:id", s.requirePermission(bootstrap.DictionaryTypeUpdatePermission), s.updateDictionaryType)
	dictGroup.DELETE("/types/:id", s.requirePermission(bootstrap.DictionaryTypeDeletePermission), s.deleteDictionaryType)
	dictGroup.GET("/data", s.requirePermission(
		dictionaryManagePermission,
		userManagePermission,
		bootstrap.DatumUserManagePermission,
		"system:platform_user:list",
	), s.listDictionaryData)
	dictGroup.POST("/data", s.requirePermission(bootstrap.DictionaryDataCreatePermission), s.createDictionaryData)
	dictGroup.PUT("/data/:id", s.requirePermission(bootstrap.DictionaryDataUpdatePermission), s.updateDictionaryData)
	dictGroup.DELETE("/data/:id", s.requirePermission(bootstrap.DictionaryDataDeletePermission), s.deleteDictionaryData)
}

// ensurePlatformStatusDictionary 幂等初始化平台用户专用状态字典 ptmj_user_status（1=正常，0=封禁），
// 并将未改动的历史默认英文种子原地补齐中文名称与说明，防止管理员误把后台账号使用的 sys_status 套用到 ptmj_user。
func ensurePlatformStatusDictionary(conn db.Connection) error {
	if conn == nil {
		return nil
	}
	// 仅分别替换仍处原始默认英文或空说明的字段，绝不覆盖管理员已自定义的 description / remark。
	_, _ = conn.Exec(`UPDATE goadmin_dict_type SET name = ? WHERE code = ? AND name = ?`,
		"后台管理员状态", "sys_status", "Status")
	_, _ = conn.Exec(`UPDATE goadmin_dict_type SET description = ? WHERE code = ? AND (description IS NULL OR description = '' OR description = 'System status')`,
		"后台管理账号（goadmin_users）启用/停用状态，勿用于平台用户", "sys_status")
	_, _ = conn.Exec(`UPDATE goadmin_dict_data SET label = ? WHERE dict_type = ? AND value = ? AND label = ?`,
		"启用", "sys_status", "enable", "Enable")
	_, _ = conn.Exec(`UPDATE goadmin_dict_data SET remark = ? WHERE dict_type = ? AND value = ? AND (remark IS NULL OR remark = '')`,
		"允许登录管理后台", "sys_status", "enable")
	_, _ = conn.Exec(`UPDATE goadmin_dict_data SET label = ? WHERE dict_type = ? AND value = ? AND label = ?`,
		"停用", "sys_status", "disable", "Disable")
	_, _ = conn.Exec(`UPDATE goadmin_dict_data SET remark = ? WHERE dict_type = ? AND value = ? AND (remark IS NULL OR remark = '')`,
		"禁止登录管理后台", "sys_status", "disable")
	_, _ = conn.Exec(`UPDATE goadmin_dict_type SET name = ? WHERE code = ? AND name = ?`,
		"通用性别", "sys_gender", "Gender")
	_, _ = conn.Exec(`UPDATE goadmin_dict_type SET description = ? WHERE code = ? AND (description IS NULL OR description = '' OR description = 'User gender')`,
		"系统通用性别展示字典", "sys_gender")
	_, _ = conn.Exec(`UPDATE goadmin_dict_data SET label = ? WHERE dict_type = ? AND value = ? AND label = ?`,
		"男", "sys_gender", "male", "Male")
	_, _ = conn.Exec(`UPDATE goadmin_dict_data SET label = ? WHERE dict_type = ? AND value = ? AND label = ?`,
		"女", "sys_gender", "female", "Female")

	typeRows, err := conn.Query(`SELECT id FROM goadmin_dict_type WHERE code = ?`, platformUserStatusDictCode)
	if err != nil {
		return err
	}
	if len(typeRows) == 0 {
		if _, err := conn.Exec(`INSERT INTO goadmin_dict_type (name, code, description, sort, status, created_at, updated_at)
			VALUES (?, ?, ?, 1, 1, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`,
			"平台用户状态",
			platformUserStatusDictCode,
			"驱动平台用户正常（1）与封禁（0）状态展示；封号唯一真源仍为 ptmj_user.status",
		); err != nil {
			return err
		}
	}

	seeds := []struct {
		label     string
		value     string
		color     string
		isDefault int
		sort      int
		remark    string
	}{
		{"正常", "1", "green", 1, 1, "账号正常可用（默认状态）"},
		{"封禁", "0", "red", 0, 2, "封禁账号并即时使存量桌面端会话失效"},
	}
	for _, item := range seeds {
		dataRows, err := conn.Query(`SELECT id FROM goadmin_dict_data WHERE dict_type = ? AND value = ?`, platformUserStatusDictCode, item.value)
		if err != nil {
			return err
		}
		if len(dataRows) > 0 {
			continue
		}
		if _, err := conn.Exec(`INSERT INTO goadmin_dict_data (dict_type, label, value, color, css_class, is_default, sort, status, remark, created_at, updated_at)
			VALUES (?, ?, ?, ?, '', ?, ?, 1, ?, CURRENT_TIMESTAMP, CURRENT_TIMESTAMP)`,
			platformUserStatusDictCode, item.label, item.value, item.color, item.isDefault, item.sort, item.remark,
		); err != nil {
			return err
		}
	}
	return nil
}

func (s *Store) dictionaryOverview(c *gin.Context) {
	types, err := s.loadDictionaryTypes(dictionaryTypeFilter{})
	if err != nil {
		fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	data, err := s.loadDictionaryData(dictionaryDataFilter{})
	if err != nil {
		fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	success(c, dictionaryOverview{Types: types, Data: data})
}

func (s *Store) listDictionaryTypes(c *gin.Context) {
	types, err := s.loadDictionaryTypes(dictionaryTypeFilter{
		Keyword: strings.TrimSpace(c.Query("keyword")),
		Status:  strings.TrimSpace(c.Query("status")),
	})
	if err != nil {
		fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	success(c, gin.H{
		"items": types,
		"total": len(types),
	})
}

func (s *Store) createDictionaryType(c *gin.Context) {
	var req dictionaryTypePayload
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid dictionary type payload")
		return
	}
	normalizeDictionaryTypePayload(&req)
	if req.Name == "" || req.Code == "" {
		fail(c, http.StatusBadRequest, "dictionary type name and code are required")
		return
	}
	if req.Status == 0 {
		req.Status = 1
	}

	id, err := db.WithDriver(s.conn).Table("goadmin_dict_type").Insert(dialect.H{
		"name":        req.Name,
		"code":        req.Code,
		"description": req.Description,
		"sort":        req.Sort,
		"status":      req.Status,
	})
	if err != nil {
		fail(c, http.StatusInternalServerError, err.Error())
		return
	}

	dictType, err := s.loadDictionaryType(id)
	if err != nil {
		fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	success(c, dictType)
}

func (s *Store) updateDictionaryType(c *gin.Context) {
	typeID, ok := pathID(c)
	if !ok {
		return
	}
	oldType, err := s.loadDictionaryType(typeID)
	if err != nil {
		fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	if oldType.ID == 0 {
		fail(c, http.StatusNotFound, "dictionary type not found")
		return
	}

	var req dictionaryTypePayload
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid dictionary type payload")
		return
	}
	normalizeDictionaryTypePayload(&req)
	if req.Name == "" || req.Code == "" {
		fail(c, http.StatusBadRequest, "dictionary type name and code are required")
		return
	}
	if req.Status == 0 {
		req.Status = 1
	}

	_, err = db.WithDriver(s.conn).Table("goadmin_dict_type").Where("id", "=", typeID).Update(dialect.H{
		"name":        req.Name,
		"code":        req.Code,
		"description": req.Description,
		"sort":        req.Sort,
		"status":      req.Status,
		"updated_at":  nowString(),
	})
	if err != nil {
		fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	if oldType.Code != req.Code {
		_, err = db.WithDriver(s.conn).Table("goadmin_dict_data").Where("dict_type", "=", oldType.Code).Update(dialect.H{
			"dict_type":  req.Code,
			"updated_at": nowString(),
		})
		if err != nil {
			fail(c, http.StatusInternalServerError, err.Error())
			return
		}
	}

	dictType, err := s.loadDictionaryType(typeID)
	if err != nil {
		fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	success(c, dictType)
}

func (s *Store) deleteDictionaryType(c *gin.Context) {
	typeID, ok := pathID(c)
	if !ok {
		return
	}
	dictType, err := s.loadDictionaryType(typeID)
	if err != nil {
		fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	if dictType.ID == 0 {
		fail(c, http.StatusNotFound, "dictionary type not found")
		return
	}

	_ = db.WithDriver(s.conn).Table("goadmin_dict_data").Where("dict_type", "=", dictType.Code).Delete()
	if err := db.WithDriver(s.conn).Table("goadmin_dict_type").Where("id", "=", typeID).Delete(); err != nil {
		fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	success(c, true)
}

func (s *Store) listDictionaryData(c *gin.Context) {
	dictType := strings.TrimSpace(c.Query("dictType"))
	if !s.canReadDictionaryType(c, dictType) {
		fail(c, http.StatusForbidden, "permission denied")
		return
	}
	items, err := s.loadDictionaryData(dictionaryDataFilter{
		DictType: dictType,
		Keyword:  strings.TrimSpace(c.Query("keyword")),
		Status:   strings.TrimSpace(c.Query("status")),
	})
	if err != nil {
		fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	success(c, gin.H{
		"items": items,
		"total": len(items),
	})
}

// canReadDictionaryType 按调用者所持权限收敛字典项读取范围：
// 拥有字典管理权限者可查询全量类型；仅拥有平台用户或后台用户权限者只允许读取其业务绑定的指定字典类型。
func (s *Store) canReadDictionaryType(c *gin.Context, dictType string) bool {
	val, exists := c.Get("vben_user")
	if !exists {
		return false
	}
	user, ok := val.(models.UserModel)
	if !ok {
		return false
	}
	if userModelIsSuperAdmin(user) || userHasPermission(user, dictionaryManagePermission) {
		return true
	}
	if s != nil && s.conn != nil {
		if okMenu, err := s.userHasMenuPermission(user, dictionaryManagePermission); err == nil && okMenu {
			return true
		}
	}
	switch dictType {
	case platformUserStatusDictCode:
		if userHasPermission(user, "system:platform_user:list", bootstrap.DatumUserManagePermission) {
			return true
		}
		if s != nil && s.conn != nil {
			okMenu, err := s.userHasMenuPermission(user, "system:platform_user:list", bootstrap.DatumUserManagePermission)
			return err == nil && okMenu
		}
	case "sys_status", "sys_gender":
		if userHasPermission(user, userManagePermission) {
			return true
		}
		if s != nil && s.conn != nil {
			okMenu, err := s.userHasMenuPermission(user, userManagePermission)
			return err == nil && okMenu
		}
	}
	return false
}

func (s *Store) createDictionaryData(c *gin.Context) {
	var req dictionaryDataPayload
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid dictionary data payload")
		return
	}
	normalizeDictionaryDataPayload(&req)
	if req.DictType == "" || req.Label == "" || req.Value == "" {
		fail(c, http.StatusBadRequest, "dictionary type, label and value are required")
		return
	}
	existingType, err := s.loadDictionaryTypeByCode(req.DictType)
	if err != nil {
		fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	if existingType.ID == 0 {
		fail(c, http.StatusBadRequest, "dictionary type does not exist")
		return
	}
	if req.Status == 0 {
		req.Status = 1
	}

	id, err := db.WithDriver(s.conn).Table("goadmin_dict_data").Insert(dialect.H{
		"dict_type":  req.DictType,
		"label":      req.Label,
		"value":      req.Value,
		"color":      req.Color,
		"css_class":  req.CSSClass,
		"is_default": boolToInt(req.IsDefault),
		"sort":       req.Sort,
		"status":     req.Status,
		"remark":     req.Remark,
	})
	if err != nil {
		fail(c, http.StatusInternalServerError, err.Error())
		return
	}

	item, err := s.loadDictionaryDataItem(id)
	if err != nil {
		fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	success(c, item)
}

func (s *Store) updateDictionaryData(c *gin.Context) {
	itemID, ok := pathID(c)
	if !ok {
		return
	}
	var req dictionaryDataPayload
	if err := c.ShouldBindJSON(&req); err != nil {
		fail(c, http.StatusBadRequest, "invalid dictionary data payload")
		return
	}
	normalizeDictionaryDataPayload(&req)
	if req.DictType == "" || req.Label == "" || req.Value == "" {
		fail(c, http.StatusBadRequest, "dictionary type, label and value are required")
		return
	}
	existingType, err := s.loadDictionaryTypeByCode(req.DictType)
	if err != nil {
		fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	if existingType.ID == 0 {
		fail(c, http.StatusBadRequest, "dictionary type does not exist")
		return
	}
	if req.Status == 0 {
		req.Status = 1
	}

	_, err = db.WithDriver(s.conn).Table("goadmin_dict_data").Where("id", "=", itemID).Update(dialect.H{
		"dict_type":  req.DictType,
		"label":      req.Label,
		"value":      req.Value,
		"color":      req.Color,
		"css_class":  req.CSSClass,
		"is_default": boolToInt(req.IsDefault),
		"sort":       req.Sort,
		"status":     req.Status,
		"remark":     req.Remark,
		"updated_at": nowString(),
	})
	if err != nil {
		fail(c, http.StatusInternalServerError, err.Error())
		return
	}

	item, err := s.loadDictionaryDataItem(itemID)
	if err != nil {
		fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	success(c, item)
}

func (s *Store) deleteDictionaryData(c *gin.Context) {
	itemID, ok := pathID(c)
	if !ok {
		return
	}
	if err := db.WithDriver(s.conn).Table("goadmin_dict_data").Where("id", "=", itemID).Delete(); err != nil {
		fail(c, http.StatusInternalServerError, err.Error())
		return
	}
	success(c, true)
}

type dictionaryTypeFilter struct {
	Keyword string
	Status  string
}

type dictionaryDataFilter struct {
	DictType string
	Keyword  string
	Status   string
}

func (s *Store) loadDictionaryType(id int64) (dictionaryType, error) {
	rows, err := db.WithDriver(s.conn).Table("goadmin_dict_type").Where("id", "=", id).All()
	if err != nil {
		return dictionaryType{}, err
	}
	if len(rows) == 0 {
		return dictionaryType{}, nil
	}
	return dictionaryTypeFromRow(rows[0]), nil
}

func (s *Store) loadDictionaryTypeByCode(code string) (dictionaryType, error) {
	rows, err := db.WithDriver(s.conn).Table("goadmin_dict_type").Where("code", "=", code).All()
	if err != nil {
		return dictionaryType{}, err
	}
	if len(rows) == 0 {
		return dictionaryType{}, nil
	}
	return dictionaryTypeFromRow(rows[0]), nil
}

func (s *Store) loadDictionaryDataItem(id int64) (dictionaryData, error) {
	rows, err := db.WithDriver(s.conn).Table("goadmin_dict_data").Where("id", "=", id).All()
	if err != nil {
		return dictionaryData{}, err
	}
	if len(rows) == 0 {
		return dictionaryData{}, nil
	}
	return dictionaryDataFromRow(rows[0]), nil
}

func (s *Store) loadDictionaryTypes(filter dictionaryTypeFilter) ([]dictionaryType, error) {
	rows, err := db.WithDriver(s.conn).Table("goadmin_dict_type").OrderBy("sort", "asc").All()
	if err != nil {
		return nil, err
	}
	keyword := strings.ToLower(strings.TrimSpace(filter.Keyword))
	status := strings.TrimSpace(filter.Status)
	items := make([]dictionaryType, 0, len(rows))
	for _, row := range rows {
		item := dictionaryTypeFromRow(row)
		if status != "" && status != toStringStatus(item.Status) {
			continue
		}
		if keyword != "" && !strings.Contains(strings.ToLower(item.Name+" "+item.Code+" "+item.Description), keyword) {
			continue
		}
		items = append(items, item)
	}
	return items, nil
}

func (s *Store) loadDictionaryData(filter dictionaryDataFilter) ([]dictionaryData, error) {
	rows, err := db.WithDriver(s.conn).Table("goadmin_dict_data").OrderBy("sort", "asc").All()
	if err != nil {
		return nil, err
	}
	dictType := strings.TrimSpace(filter.DictType)
	keyword := strings.ToLower(strings.TrimSpace(filter.Keyword))
	status := strings.TrimSpace(filter.Status)
	items := make([]dictionaryData, 0, len(rows))
	for _, row := range rows {
		item := dictionaryDataFromRow(row)
		if dictType != "" && item.DictType != dictType {
			continue
		}
		if status != "" && status != toStringStatus(item.Status) {
			continue
		}
		if keyword != "" && !strings.Contains(strings.ToLower(item.Label+" "+item.Value+" "+item.Remark), keyword) {
			continue
		}
		items = append(items, item)
	}
	return items, nil
}

func dictionaryTypeFromRow(row map[string]interface{}) dictionaryType {
	return dictionaryType{
		ID:          toInt64(row["id"]),
		Name:        toString(row["name"]),
		Code:        toString(row["code"]),
		Description: toString(row["description"]),
		Sort:        toInt64(row["sort"]),
		Status:      toInt64(row["status"]),
		CreatedAt:   toDateTimeString(row["created_at"]),
		UpdatedAt:   toDateTimeString(row["updated_at"]),
	}
}

func dictionaryDataFromRow(row map[string]interface{}) dictionaryData {
	return dictionaryData{
		ID:        toInt64(row["id"]),
		DictType:  toString(row["dict_type"]),
		Label:     toString(row["label"]),
		Value:     toString(row["value"]),
		Color:     toString(row["color"]),
		CSSClass:  toString(row["css_class"]),
		IsDefault: toInt64(row["is_default"]) == 1,
		Sort:      toInt64(row["sort"]),
		Status:    toInt64(row["status"]),
		Remark:    toString(row["remark"]),
		CreatedAt: toDateTimeString(row["created_at"]),
		UpdatedAt: toDateTimeString(row["updated_at"]),
	}
}

func normalizeDictionaryTypePayload(req *dictionaryTypePayload) {
	req.Name = strings.TrimSpace(req.Name)
	req.Code = strings.TrimSpace(req.Code)
	req.Description = strings.TrimSpace(req.Description)
	if req.Sort < 0 {
		req.Sort = 0
	}
}

func normalizeDictionaryDataPayload(req *dictionaryDataPayload) {
	req.DictType = strings.TrimSpace(req.DictType)
	req.Label = strings.TrimSpace(req.Label)
	req.Value = strings.TrimSpace(req.Value)
	req.Color = strings.TrimSpace(req.Color)
	req.CSSClass = strings.TrimSpace(req.CSSClass)
	req.Remark = strings.TrimSpace(req.Remark)
	if req.Sort < 0 {
		req.Sort = 0
	}
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

func toStringStatus(status int64) string {
	return strconv.FormatInt(status, 10)
}
